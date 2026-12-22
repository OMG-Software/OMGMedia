// Package dlna finds and controls DLNA renderers, such as TVs and speakers.
//
// Nothing that a device sends is trusted. It's only ever contacted at its own
// address, and its answers are limited in size and time.
package dlna

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	transportType   = "urn:schemas-upnp-org:service:AVTransport:1"
	renderingType   = "urn:schemas-upnp-org:service:RenderingControl:1"
	connectionsType = "urn:schemas-upnp-org:service:ConnectionManager:1"

	// Some TVs only answer once they've opened what they were given.
	loadTimeout    = 30 * time.Second
	commandTimeout = 10 * time.Second
	pollTimeout    = 5 * time.Second

	// Some TVs need a moment between being given something and playing it.
	// Until then they refuse, saying they're in the wrong state.
	playPatience   = 10 * time.Second
	playAgainAfter = 500 * time.Millisecond

	pollInterval = time.Second
	soonest      = 200 * time.Millisecond // however many events there are
	volumeEvery  = 5                      // polls; it rarely changes without an event
	// lostAfter is how long a device can say nothing before it counts as
	// gone. Wi-Fi can drop out for a few seconds.
	lostAfter = 20 * time.Second
)

// wrongState is UPnP's error for something that can't be done just now.
const wrongState = 701

// Config is what renderers need to work.
type Config struct {
	Client *upnp.Client
	Events *gena.Subscriber
	// Here returns the address of ours that a device can reach, for its
	// events.
	Here func(device netip.Addr) (netip.AddrPort, error)
	Log  *slog.Logger
	// Profile returns how to treat a device now, which can change at any time.
	// Nil means that all are the same.
	Profile func(renderer.Info) *device.Profile
}

// Renderer controls one device.
type Renderer struct {
	Config
	info renderer.Info

	transport              *upnp.RemoteService
	rendering, connections *upnp.RemoteService // nil if the device lacks them

	turn chan struct{} // held while talking to the device, as some can't do two things at once
	wake chan struct{} // holds one signal to look at the state again

	// Whoever holds the turn may use these.
	loaded    renderer.Playable
	path      string // of its address
	confirmed bool   // the device has said that this is what it has
	status    renderer.Status
	position  time.Duration
	at        time.Time // when it was there
	volume    int       // percent
	muted     bool
	maximum   int // of the device's volume; 0 if it isn't known yet
	noVolume  bool
}

func newRenderer(c Config, info renderer.Info, d upnp.Description) *Renderer {
	return &Renderer{
		Config: c, info: info,
		transport: d.Service(transportType), rendering: d.Service(renderingType), connections: d.Service(connectionsType),
		turn: make(chan struct{}, 1), wake: make(chan struct{}, 1), status: renderer.Loading,
		volume: -1, noVolume: d.Service(renderingType) == nil,
	}
}

// Info says which device it is.
func (r *Renderer) Info() renderer.Info { return r.info }

func (r *Renderer) profile() *device.Profile {
	if r.Profile == nil {
		return device.Unknown()
	}
	return r.Profile(r.info)
}

// take waits until nobody else is talking to the device.
func (r *Renderer) take(ctx context.Context) error {
	select {
	case r.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Renderer) release() { <-r.turn }

// call asks the device to do something. The caller must hold the turn.
func (r *Renderer) call(ctx context.Context, timeout time.Duration, s *upnp.RemoteService, action string, args ...string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if s != r.connections {
		args = append([]string{"InstanceID", "0"}, args...)
	}
	return r.Client.Call(ctx, s, action, args...)
}

// command does one thing that changes the device's state, and then looks at
// what that did.
func (r *Renderer) command(ctx context.Context, s *upnp.RemoteService, action string, args ...string) error {
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	defer r.look()
	_, err := r.call(ctx, commandTimeout, s, action, args...)
	return explain(err)
}

// look has Watch ask for the state soon.
func (r *Renderer) look() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// explain turns UPnP's errors into ones that mean something to others.
func explain(err error) error {
	fault, ok := errors.AsType[*upnp.Error](err)
	if !ok {
		return err
	}
	reason := fault.Description
	// If it repeats what it was given, that includes a secret.
	if reason == "" || strings.Contains(reason, "/") {
		reason = "error " + strconv.Itoa(fault.Code)
	}
	return &renderer.RefusedError{Reason: reason}
}

// Capabilities asks what the device can play.
func (r *Renderer) Capabilities(ctx context.Context) (playback.Capabilities, error) {
	profile := r.profile()
	if r.connections == nil {
		return profile.Correct(anything(profile.AssumedSound)), nil
	}
	if err := r.take(ctx); err != nil {
		return playback.Capabilities{}, err
	}
	defer r.release()
	answer, err := r.call(ctx, commandTimeout, r.connections, "GetProtocolInfo")
	if _, refused := errors.AsType[*upnp.Error](err); err != nil && !refused {
		return playback.Capabilities{}, err
	}
	return profile.Correct(capabilities(upnp.ParseFormats(answer["Sink"]), profile.AssumedSound)), nil
}

// Load gives the device something to play.
func (r *Renderer) Load(ctx context.Context, item renderer.Playable) error {
	u, err := url.Parse(item.URL)
	if err != nil {
		return errors.New("bad address to play from") // which may be secret
	}
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	defer r.look()
	if r.status != renderer.Stopped {
		// Many devices won't change what they're playing. If this one isn't
		// playing, it may refuse to stop, which doesn't matter.
		_, err := r.call(ctx, commandTimeout, r.transport, "Stop")
		if _, refused := errors.AsType[*upnp.Error](err); err != nil && !refused {
			return err
		}
	}
	r.loaded, r.path, r.confirmed = item, u.Path, false
	r.status, r.position, r.at = renderer.Loading, 0, time.Now()
	_, err = r.call(ctx, loadTimeout, r.transport, "SetAVTransportURI", "CurrentURI", item.URL, "CurrentURIMetaData", metadata(item, r.profile()))
	return explain(err)
}

// metadata describes an item. Many TVs refuse an address without this.
func metadata(item renderer.Playable, profile *device.Profile) string {
	resource := upnp.OriginalResource(item.URL, item.Name, item.Size, item.Info)
	if item.Prepared {
		resource = upnp.PreparedResource(item.URL, item.Name, item.Size, item.Info)
	}
	if item.Duration > 0 {
		resource.Duration = item.Duration
	}
	if item.Plan != nil {
		resource = upnp.ConvertedResource(item.URL, *item.Plan, max(0, item.Duration-item.Start))
	}
	resource.MIMEType = profile.MIMEType(resource.MIMEType)
	o := upnp.Object{
		ID: "1", ParentID: "0", Title: item.Title, Class: upnp.Class(item.Kind),
		Artist: item.Artist, AlbumArtist: item.AlbumArtist, Album: item.Album, Track: item.Track,
		Resources: []upnp.Resource{resource},
	}
	if item.Subtitles != "" {
		// Nobody knows which way this device understands. The dot is the only
		// one that shows, so it's only for devices that need it.
		o.Captions, o.CaptionForms = []upnp.Caption{{URL: item.Subtitles}}, upnp.AnyCaption
		o.CaptionForms.Dot = profile.TitleDot
	}
	if item.Picture != "" {
		o.Art = []upnp.Art{{URL: item.Picture, Profile: "JPEG_SM"}}
	}
	return upnp.DIDL([]upnp.Object{o}, upnp.ParseFilter("*"))
}

// Play starts or resumes.
func (r *Renderer) Play(ctx context.Context) error {
	deadline := time.Now().Add(playPatience)
	for {
		err := r.play(ctx)
		if fault, ok := errors.AsType[*upnp.Error](err); !ok || fault.Code != wrongState || time.Now().After(deadline) {
			return explain(err)
		}
		again := time.NewTimer(playAgainAfter)
		select {
		case <-again.C:
		case <-ctx.Done():
			again.Stop()
			return ctx.Err()
		}
	}
}

func (r *Renderer) play(ctx context.Context) error {
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	defer r.look()
	_, err := r.call(ctx, loadTimeout, r.transport, "Play", "Speed", "1")
	return err
}

// Pause pauses.
func (r *Renderer) Pause(ctx context.Context) error { return r.command(ctx, r.transport, "Pause") }

// Stop stops.
func (r *Renderer) Stop(ctx context.Context) error { return r.command(ctx, r.transport, "Stop") }

// Seek moves to another part of what's playing.
func (r *Renderer) Seek(ctx context.Context, to time.Duration) error {
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	defer r.look()
	_, err := r.call(ctx, commandTimeout, r.transport, "Seek", "Unit", "REL_TIME", "Target", upnp.Time(to))
	if err == nil {
		r.position, r.at = to, time.Now() // for a device that won't say
	}
	return explain(err)
}

var errNoVolume = &renderer.RefusedError{Reason: "it has no volume control"}

// SetVolume changes the volume.
func (r *Renderer) SetVolume(ctx context.Context, percent int) error {
	if r.rendering == nil {
		return errNoVolume
	}
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	defer r.look()
	r.findMaximum(ctx)
	level := int(math.Round(float64(min(max(percent, 0), 100)) * float64(r.maximum) / 100))
	_, err := r.call(ctx, commandTimeout, r.rendering, "SetVolume", "Channel", "Master", "DesiredVolume", strconv.Itoa(level))
	if err == nil {
		// Keep what was asked for, since the device's steps may be coarser.
		r.volume = percent
	}
	return explain(err)
}

// SetMute turns the sound off, or on again.
func (r *Renderer) SetMute(ctx context.Context, muted bool) error {
	if r.rendering == nil {
		return errNoVolume
	}
	value := "0"
	if muted {
		value = "1"
	}
	return r.command(ctx, r.rendering, "SetMute", "Channel", "Master", "DesiredMute", value)
}

// findMaximum finds out what the device's volume goes up to. The caller must
// hold the turn.
func (r *Renderer) findMaximum(ctx context.Context) {
	if r.maximum > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	n, err := r.Client.Maximum(ctx, r.rendering, "Volume")
	if err != nil {
		r.Log.Debug("a device doesn't describe its volume", "device", r.info.Name, "error", err)
	}
	if n <= 0 {
		n = 100 // as nearly all are
	}
	r.maximum = n
}

// Watch reports the device's state.
//
// The state is always asked for. Events only say when to ask at once.
func (r *Renderer) Watch(ctx context.Context) (<-chan renderer.State, error) {
	out := make(chan renderer.State, 1)
	go func() {
		defer close(out)
		ctx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		defer wg.Wait()
		defer cancel()
		if here, err := r.Here(r.info.Addr); err != nil {
			r.Log.Debug("can't ask a device for events", "device", r.info.Name, "error", err)
		} else {
			for _, s := range []*upnp.RemoteService{r.transport, r.rendering} {
				if s != nil && s.Events != nil {
					wg.Go(func() { r.Events.Listen(ctx, s.Events, here, r.look) })
				}
			}
		}
		r.watch(ctx, out)
	}()
	return out, nil
}

func (r *Renderer) watch(ctx context.Context, out chan renderer.State) {
	var failing time.Time // since when; zero if all is well
	withVolume := true
	for n := 1; ; n++ {
		state, err := r.poll(ctx, withVolume)
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			failing = time.Time{}
			offer(out, state)
		case failing.IsZero():
			failing = time.Now()
			r.Log.Debug("a device didn't say how it is", "device", r.info.Name, "error", err)
		case time.Since(failing) > lostAfter:
			r.Log.Info("lost touch with a device", "device", r.info.Name, "error", err)
			return
		}
		withVolume = n%volumeEvery == 0
		if !pause(ctx, soonest, nil) {
			return
		}
		start := time.Now()
		if !pause(ctx, pollInterval-soonest, r.wake) {
			return
		}
		if time.Since(start) < pollInterval-soonest {
			withVolume = true // something has changed, and it could be that
		}
	}
}

// pause waits, or until there's a signal. It returns false if ctx has ended.
func pause(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-wake:
	case <-ctx.Done():
		return false
	}
	return true
}

// offer leaves only the latest state in a channel with room for one. Only one
// goroutine may do so.
func offer(out chan renderer.State, s renderer.State) {
	select {
	case <-out:
	default:
	}
	out <- s
}

// poll asks the device how it is.
func (r *Renderer) poll(ctx context.Context, withVolume bool) (renderer.State, error) {
	if err := r.take(ctx); err != nil {
		return renderer.State{}, err
	}
	defer r.release()
	info, err := r.call(ctx, pollTimeout, r.transport, "GetTransportInfo")
	if err != nil {
		return renderer.State{}, err
	}
	place, err := r.call(ctx, pollTimeout, r.transport, "GetPositionInfo")
	if _, refused := errors.AsType[*upnp.Error](err); err != nil && !refused {
		return renderer.State{}, err
	}
	if withVolume && !r.noVolume {
		r.askVolume(ctx)
	}
	now := time.Now()
	position, ok := upnp.ParseTime(place["RelTime"])
	if !ok {
		// It doesn't say, so work it out.
		position = r.position
		if r.status == renderer.Playing {
			position += now.Sub(r.at)
		}
	}
	r.status, r.position, r.at = statusOf(info["CurrentTransportState"]), position, now
	s := renderer.State{ID: r.loaded.ID, Status: r.status, Position: position, Volume: r.volume, Muted: r.muted}
	s.Duration, _ = upnp.ParseTime(place["TrackDuration"])

	// Some devices never say what they're playing, and others for a while name
	// what they had before. So it only counts once it has been right.
	if uri := place["TrackURI"]; r.loaded.ID != "" && strings.Contains(uri, r.path) {
		r.confirmed = true
	} else if r.confirmed && uri != "" && uri != "NOT_IMPLEMENTED" {
		s.Foreign = true
	}
	return s, nil
}

func statusOf(state string) renderer.Status {
	switch strings.TrimSpace(state) {
	case "PLAYING":
		return renderer.Playing
	case "PAUSED_PLAYBACK", "PAUSED_RECORDING":
		return renderer.Paused
	case "STOPPED", "NO_MEDIA_PRESENT":
		return renderer.Stopped
	}
	return renderer.Loading // TRANSITIONING, or something of the maker's own
}

// askVolume updates the volume, or gives up on it if the device refuses.
func (r *Renderer) askVolume(ctx context.Context) {
	r.findMaximum(ctx)
	if answer, err := r.call(ctx, pollTimeout, r.rendering, "GetMute", "Channel", "Master"); err == nil {
		muted := strings.ToLower(strings.TrimSpace(answer["CurrentMute"]))
		r.muted = muted == "1" || muted == "true" || muted == "yes"
	}
	answer, err := r.call(ctx, pollTimeout, r.rendering, "GetVolume", "Channel", "Master")
	if _, refused := errors.AsType[*upnp.Error](err); refused {
		r.noVolume, r.volume = true, -1
		return
	}
	level, err2 := strconv.Atoi(strings.TrimSpace(answer["CurrentVolume"]))
	if err != nil || err2 != nil || (r.muted && level == 0 && r.volume >= 0) {
		return // some say 0 while they're muted, but it comes back afterwards
	}
	// Don't move the slider that someone just set to the nearest step.
	if step := 100 / float64(r.maximum); r.volume < 0 || math.Abs(float64(level)*step-float64(r.volume)) > step/2+0.5 {
		r.volume = min(max(int(math.Round(float64(level)*step)), 0), 100)
	}
}

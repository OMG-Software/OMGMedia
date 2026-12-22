// Package cast finds and controls Chromecasts, and other devices with one built
// in, over the protocol that's known as Cast v2.
//
// Nothing that a device sends is trusted. It's only ever contacted at its own
// address, and what it says is limited in size and time.
package cast

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/castv2"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

const (
	connectTimeout = 8 * time.Second
	launchTimeout  = 20 * time.Second // it may have to fetch the player from Google
	loadTimeout    = 30 * time.Second // it only answers once it has opened what it was given
	commandTimeout = 10 * time.Second

	tellEvery = time.Second
	soonest   = 200 * time.Millisecond // however much the device says
	// askEvery is how often to ask how things are, unless it's waiting for
	// something to start. Devices say so themselves when anything changes, but
	// for the position, which is easy to work out.
	askEvery = 5 // times tellEvery
	// lostAfter is how long to try to get a connection back. Wi-Fi can drop out
	// for a few seconds.
	lostAfter = 20 * time.Second

	maxTitle = 500 // characters, as a message can't be too long
	maxEarly = 32
)

// Config is what renderers need to work.
type Config struct {
	Log *slog.Logger
	// Profile returns how to treat a device now, which can change at any time.
	// Nil means that all are the same.
	Profile func(renderer.Info) *device.Profile
	// Dial connects to a device. It's nil for the real network.
	Dial castv2.Dialer
}

// Renderer controls one device.
type Renderer struct {
	Config
	info renderer.Info
	at   netip.AddrPort

	turn chan struct{} // held while changing something, or connecting
	wake chan struct{} // holds one signal to tell the state again

	mu   sync.Mutex
	conn *castv2.Conn // nil unless someone needs it
	// users is how many need the connection. It ends with the last.
	users int

	// What the device is doing, by its own account.
	app     application // that's running
	volume  int         // percent, or -1 if it can't be changed
	fixed   bool        // the volume
	muted   bool
	playing mediaStatus // of what we gave it
	when    time.Time   // it said that
	closed  bool        // the app has hung up; it may have ended

	loaded  renderer.Playable
	in      string        // the session of the app that we gave it to
	pending bool          // it hasn't answered yet
	early   []mediaStatus // what it has said meanwhile
	foreign bool          // something else has been given to the same app
	ours    bool          // it has said that what it has is what we gave it
	length  time.Duration
}

func newRenderer(c Config, info renderer.Info, at netip.AddrPort) *Renderer {
	return &Renderer{Config: c, info: info, at: at, turn: make(chan struct{}, 1), wake: make(chan struct{}, 1), volume: -1}
}

// Info says which device it is.
func (r *Renderer) Info() renderer.Info { return r.info }

func (r *Renderer) profile() *device.Profile {
	if r.Profile == nil {
		return device.Unknown()
	}
	return r.Profile(r.info)
}

// Capabilities says what the device can play. It has no way to say so itself,
// but for whether it has a screen.
func (r *Renderer) Capabilities(context.Context) (playback.Capabilities, error) {
	caps := r.profile().Correct(everyDevice)
	if r.info.SoundOnly {
		caps = withoutScreen(caps)
	}
	return caps, nil
}

// use returns a connection, and a function to call when it's no longer needed.
// The caller must hold the turn.
func (r *Renderer) use(ctx context.Context) (*castv2.Conn, func(), error) {
	r.mu.Lock()
	r.users++
	c := r.conn
	r.mu.Unlock()
	if c == nil || c.Err() != nil {
		var err error
		if c, err = r.connect(ctx, c); err != nil {
			r.leave()
			return nil, nil, err
		}
	}
	return c, r.leave, nil
}

func (r *Renderer) leave() {
	r.mu.Lock()
	r.users--
	var c *castv2.Conn
	if r.users == 0 {
		c, r.conn = r.conn, nil
	}
	r.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

// connect opens a connection in place of an old one, and finds out how things
// are.
func (r *Renderer) connect(ctx context.Context, old *castv2.Conn) (*castv2.Conn, error) {
	if old != nil {
		old.Close()
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	c, err := castv2.Dial(ctx, r.Dial, r.at, r.heard)
	if err != nil {
		return nil, err
	}
	if err := r.greet(ctx, c); err != nil {
		c.Close()
		return nil, err
	}
	r.mu.Lock()
	r.conn = c
	r.mu.Unlock()
	return c, nil
}

func (r *Renderer) greet(ctx context.Context, c *castv2.Conn) error {
	if err := c.Connect(castv2.Platform); err != nil {
		return err
	}
	if _, err := r.ask(ctx, c, castv2.Platform, castv2.Receiver, map[string]any{"type": "GET_STATUS"}); err != nil {
		return err
	}
	if app, ok := r.mine(); ok {
		if err := c.Connect(app.TransportID); err != nil {
			return err
		}
	}
	return r.askMedia(ctx, c)
}

// mine returns the app that we've given something, if it's still running.
func (r *Renderer) mine() (application, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.app, r.in != "" && r.app.SessionID == r.in
}

func (r *Renderer) askMedia(ctx context.Context, c *castv2.Conn) error {
	app, ok := r.mine()
	if !ok {
		return nil
	}
	_, err := r.ask(ctx, c, app.TransportID, castv2.Media, map[string]any{"type": "GET_STATUS"})
	if renderer.Refused(err) {
		return nil // there's nothing to tell
	}
	return err
}

// ask sends something and waits for the answer. The error says if that's no.
func (r *Renderer) ask(ctx context.Context, c *castv2.Conn, to, namespace string, body map[string]any) (castv2.Event, error) {
	e, err := c.Ask(ctx, to, namespace, body)
	if err == nil {
		err = refused(e)
	}
	return e, err
}

// heard takes what the device says, on the connection's own goroutine.
func (r *Renderer) heard(e castv2.Event) {
	switch {
	case e.Namespace == castv2.Receiver && e.Type == "RECEIVER_STATUS":
		var s receiverStatus
		if decode(e, &s) {
			r.heardReceiver(s)
		}
	case e.Namespace == castv2.Media && e.Type == "MEDIA_STATUS":
		var s mediaStatuses
		if decode(e, &s) {
			r.heardMedia(e.Source, s.Status)
		}
	case e.Namespace == castv2.Connection && e.Type == "CLOSE":
		r.mu.Lock()
		r.closed = r.closed || e.Source == r.app.TransportID
		r.mu.Unlock()
	default:
		return
	}
	r.look()
}

func (r *Renderer) heardReceiver(s receiverStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.app = application{}
	if all := s.Status.Applications; len(all) > 0 {
		r.app = all[0]
	}
	v := s.Status.Volume
	if v == nil {
		return
	}
	r.fixed = v.ControlType == "fixed"
	if v.Muted != nil {
		r.muted = *v.Muted
	}
	if v.Level != nil && !math.IsNaN(*v.Level) {
		r.volume = percent(*v.Level)
	}
	if r.fixed {
		r.volume = -1
	}
}

func (r *Renderer) heardMedia(from string, all []mediaStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.in == "" || r.app.SessionID != r.in || from != r.app.TransportID {
		return
	}
	if r.pending {
		// It could be about what was there before.
		r.early = append(r.early, all...)
		r.early = r.early[max(0, len(r.early)-maxEarly):]
		return
	}
	for _, s := range all {
		if r.playing.Session == 0 {
			r.playing.Session = s.Session // it didn't say when it was given ours
		}
		if s.Session == r.playing.Session {
			r.follow(s)
			// Its reason is that it was given something else, and not by us.
			r.foreign = r.foreign || (s.PlayerState == "IDLE" && s.IdleReason == "INTERRUPTED")
		} else if s.PlayerState != "IDLE" {
			r.foreign = true
		}
	}
}

// follow takes news of what we gave the device. Call it with mu held.
func (r *Renderer) follow(s mediaStatus) {
	if s.CurrentTime == nil || (s.PlayerState == "IDLE" && *s.CurrentTime == 0) {
		at := r.position().Seconds() // where it was
		s.CurrentTime = &at
	}
	if m := s.Media; m != nil {
		if m.Duration != nil {
			r.length = seconds(*m.Duration)
		}
		switch m.ContentID {
		case "":
		case r.loaded.URL:
			r.ours = true
		default:
			// Some may put it in another way, so it only counts once it has
			// been right.
			r.foreign = r.foreign || r.ours
		}
	}
	r.playing, r.when = s, time.Now()
}

// position works out how far the device has got. Call it with mu held.
func (r *Renderer) position() time.Duration {
	if r.playing.CurrentTime == nil {
		return 0
	}
	at := seconds(*r.playing.CurrentTime)
	if r.playing.status() == renderer.Playing {
		rate := 1.0
		if v := r.playing.Rate; v != nil && *v >= 0 && *v <= 4 {
			rate = *v
		}
		at += time.Duration(float64(time.Since(r.when)) * rate)
	}
	if r.length > 0 {
		at = min(at, r.length)
	}
	return at
}

// state puts it all together.
func (r *Renderer) state() renderer.State {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := renderer.State{ID: r.loaded.ID, Status: renderer.Stopped, Volume: r.volume, Muted: r.muted}
	if s.ID == "" {
		return s
	}
	s.Position, s.Duration = r.position(), r.length
	switch {
	case r.pending:
		s.Status = renderer.Loading
	case r.app.SessionID == r.in:
		s.Status, s.Foreign = r.playing.status(), r.foreign
	default:
		s.Foreign = !r.app.idle()
	}
	return s
}

// take waits until nobody else is changing anything.
func (r *Renderer) take(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case r.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Renderer) release() { <-r.turn }

// look has Watch tell the state soon.
func (r *Renderer) look() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// with does something that changes the device's state.
func (r *Renderer) with(ctx context.Context, do func(context.Context, *castv2.Conn) error) error {
	if err := r.take(ctx); err != nil {
		return err
	}
	defer r.release()
	c, leave, err := r.use(ctx)
	if err != nil {
		return err
	}
	defer leave()
	defer r.look()
	return do(ctx, c)
}

// Load gives the device something to play, which it starts at once. Waiting for
// Play instead would make it show the first picture with a sign that it's
// paused.
func (r *Renderer) Load(ctx context.Context, item renderer.Playable) error {
	return r.with(ctx, func(ctx context.Context, c *castv2.Conn) error {
		app, err := r.launch(ctx, c)
		if err != nil {
			return err
		}
		if err := c.Connect(app.TransportID); err != nil {
			return err
		}
		r.mu.Lock()
		r.loaded, r.in, r.pending = item, app.SessionID, true
		r.foreign, r.ours, r.length, r.early = false, false, 0, nil
		r.playing, r.when = mediaStatus{}, time.Now()
		r.mu.Unlock()
		r.look()

		ctx, cancel := context.WithTimeout(ctx, loadTimeout)
		defer cancel()
		answer, err := r.ask(ctx, c, app.TransportID, castv2.Media, load(item, app.SessionID, r.profile()))
		r.loadedAs(answer, err)
		return err
	})
}

// loadedAs takes the answer to being given something.
func (r *Renderer) loadedAs(answer castv2.Event, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	early := r.early
	r.pending, r.early = false, nil
	if err != nil {
		r.playing = mediaStatus{PlayerState: "IDLE", IdleReason: "ERROR"}
		return
	}
	var s mediaStatuses
	if decode(answer, &s) && len(s.Status) > 0 {
		r.playing.Session = s.Status[0].Session
	}
	// That includes the answer.
	for _, s := range early {
		if s.Session == r.playing.Session {
			r.follow(s)
		}
	}
}

// launch returns the player, which it starts unless it's there already.
func (r *Renderer) launch(ctx context.Context, c *castv2.Conn) (application, error) {
	current := func() (application, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.app, r.app.AppID == player && r.app.SessionID != "" && r.app.TransportID != ""
	}
	if app, ok := current(); ok {
		return app, nil
	}
	ctx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	if _, err := r.ask(ctx, c, castv2.Platform, castv2.Receiver, map[string]any{"type": "LAUNCH", "appId": player}); err != nil {
		return application{}, err
	}
	// Some answer before it's ready.
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if app, ok := current(); ok {
			return app, nil
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return application{}, ctx.Err()
		}
		if _, err := r.ask(ctx, c, castv2.Platform, castv2.Receiver, map[string]any{"type": "GET_STATUS"}); err != nil {
			return application{}, err
		}
	}
}

// load describes an item to the player.
func load(item renderer.Playable, session string, profile *device.Profile) map[string]any {
	info := map[string]any{"title": short(item.Title)}
	if item.Picture != "" {
		info["images"] = []any{map[string]any{"url": item.Picture}}
	}
	if item.Kind == media.Audio {
		info["metadataType"] = 3 // a song
		for name, text := range map[string]string{"artist": item.Artist, "albumArtist": item.AlbumArtist, "albumName": item.Album} {
			if text != "" {
				info[name] = short(text)
			}
		}
		if item.Track > 0 {
			info["trackNumber"] = item.Track
		}
	} else {
		info["metadataType"] = 1 // a film
	}
	what := map[string]any{
		"contentId": item.URL, "contentType": profile.MIMEType(mimeType(item)), "streamType": "BUFFERED", "metadata": info,
	}
	length := item.Duration
	if item.Plan != nil {
		length = max(0, item.Duration-item.Start)
		what["contentType"] = "application/x-mpegurl"
		// It expects MPEG-TS unless it's told otherwise.
		what["hlsSegmentFormat"], what["hlsVideoSegmentFormat"] = "fmp4", "fmp4"
	}
	if length > 0 {
		what["duration"] = length.Seconds()
	}
	body := map[string]any{
		"type": "LOAD", "sessionId": session, "media": what, "autoplay": true,
		// Without a time, it would start a list that's still growing near its
		// end, as if it were live television.
		"currentTime": 0,
	}
	if item.WebVTT != "" {
		language := item.Language
		if language == "" {
			language = "und" // it has to have one
		}
		what["tracks"] = []any{map[string]any{
			"trackId": 1, "type": "TEXT", "subtype": "SUBTITLES", "trackContentId": item.WebVTT, "trackContentType": "text/vtt", "language": language, "name": language,
		}}
		body["activeTrackIds"] = []int{1}
	}
	return body
}

// mimeType returns what the player goes by. It knows MP4 by that name only, and
// not as QuickTime's kind or a phone's.
func mimeType(item renderer.Playable) string {
	if item.Info == nil || media.Container(item.Name, item.Info) != media.MP4 {
		return media.MIMEType(item.Name)
	}
	if item.Kind == media.Audio {
		return "audio/mp4"
	}
	return "video/mp4"
}

func short(text string) string {
	if r := []rune(text); len(r) > maxTitle {
		return string(r[:maxTitle])
	}
	return text
}

var (
	errNothing  = &renderer.RefusedError{Reason: "it has nothing to play"}
	errNoVolume = &renderer.RefusedError{Reason: "its volume can't be changed"}
)

// control sends something about what's playing to the player.
func (r *Renderer) control(ctx context.Context, kind string, more map[string]any) error {
	return r.with(ctx, func(ctx context.Context, c *castv2.Conn) error {
		app, ok := r.mine()
		r.mu.Lock()
		session, status, foreign := r.playing.Session, r.playing.status(), r.foreign
		r.mu.Unlock()
		if !ok || foreign || session == 0 || status == renderer.Stopped {
			return errNothing
		}
		if kind == "PLAY" && status != renderer.Paused {
			return nil // it starts by itself
		}
		body := map[string]any{"type": kind, "mediaSessionId": session}
		for name, value := range more {
			body[name] = value
		}
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		_, err := r.ask(ctx, c, app.TransportID, castv2.Media, body)
		return err
	})
}

// Play resumes. What's new starts by itself.
func (r *Renderer) Play(ctx context.Context) error { return r.control(ctx, "PLAY", nil) }

// Pause pauses.
func (r *Renderer) Pause(ctx context.Context) error { return r.control(ctx, "PAUSE", nil) }

// Seek moves to another part of what's playing.
func (r *Renderer) Seek(ctx context.Context, to time.Duration) error {
	return r.control(ctx, "SEEK", map[string]any{"currentTime": max(0, to).Seconds()})
}

// Stop closes the player, so that the device goes back to what it shows when
// nobody uses it. It leaves other apps alone.
func (r *Renderer) Stop(ctx context.Context) error {
	return r.with(ctx, func(ctx context.Context, c *castv2.Conn) error {
		app, ok := r.mine()
		r.mu.Lock()
		foreign := r.foreign
		r.mu.Unlock()
		if !ok || foreign {
			return nil
		}
		return r.tell(ctx, c, map[string]any{"type": "STOP", "sessionId": app.SessionID})
	})
}

// tell asks something of the device itself.
func (r *Renderer) tell(ctx context.Context, c *castv2.Conn, body map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	_, err := r.ask(ctx, c, castv2.Platform, castv2.Receiver, body)
	return err
}

func (r *Renderer) setVolume(ctx context.Context, volume map[string]any) error {
	return r.with(ctx, func(ctx context.Context, c *castv2.Conn) error {
		r.mu.Lock()
		fixed := r.fixed
		r.mu.Unlock()
		if fixed {
			return errNoVolume
		}
		return r.tell(ctx, c, map[string]any{"type": "SET_VOLUME", "volume": volume})
	})
}

// SetVolume changes the volume.
func (r *Renderer) SetVolume(ctx context.Context, level int) error {
	return r.setVolume(ctx, map[string]any{"level": float64(min(max(level, 0), 100)) / 100})
}

// SetMute turns the sound off, or on again.
func (r *Renderer) SetMute(ctx context.Context, muted bool) error {
	return r.setVolume(ctx, map[string]any{"muted": muted})
}

// Watch reports the device's state. The connection stays open until it ends.
func (r *Renderer) Watch(ctx context.Context) (<-chan renderer.State, error) {
	out := make(chan renderer.State, 1)
	go func() {
		defer close(out)
		r.watch(ctx, out)
	}()
	return out, nil
}

func (r *Renderer) watch(ctx context.Context, out chan renderer.State) {
	leave := func() {}
	defer func() { leave() }()
	var failing time.Time // since when; zero if all is well
	for n := 0; ; n++ {
		c, done, err := r.again(ctx)
		if err == nil {
			leave()
			leave = done
			r.mu.Lock()
			unsure := r.closed || r.playing.status() == renderer.Loading
			r.mu.Unlock()
			if unsure || n%askEvery == 0 {
				err = r.refresh(ctx, c)
			}
		}
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			failing = time.Time{}
			offer(out, r.state())
		case failing.IsZero():
			failing = time.Now()
			r.Log.Debug("a device didn't say how it is", "device", r.info.Name, "error", err)
		case time.Since(failing) > lostAfter:
			r.Log.Info("lost touch with a device", "device", r.info.Name, "error", err)
			return
		}
		if err != nil {
			n = -1 // ask at once when it's back
		}
		if !pause(ctx, soonest, nil) || !pause(ctx, tellEvery-soonest, r.wake) {
			return
		}
	}
}

// again returns the connection, or another if it has been lost.
func (r *Renderer) again(ctx context.Context) (*castv2.Conn, func(), error) {
	r.mu.Lock()
	if c := r.conn; c != nil && c.Err() == nil {
		r.users++
		r.mu.Unlock()
		return c, r.leave, nil // without waiting for a turn, as something can take long to load
	}
	r.mu.Unlock()
	if err := r.take(ctx); err != nil {
		return nil, nil, err
	}
	defer r.release()
	return r.use(ctx)
}

// refresh asks how things are, in case some news was lost.
func (r *Renderer) refresh(ctx context.Context, c *castv2.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if _, err := r.ask(ctx, c, castv2.Platform, castv2.Receiver, map[string]any{"type": "GET_STATUS"}); err != nil {
		return err
	}
	r.mu.Lock()
	closed := r.closed
	r.closed = false
	r.mu.Unlock()
	if app, ok := r.mine(); ok && closed {
		if err := c.Connect(app.TransportID); err != nil {
			return err
		}
	}
	return r.askMedia(ctx, c)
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

var errNotDevice = errors.New("it isn't a Chromecast")

// check finds out whether there's a device at an address.
func check(ctx context.Context, dial castv2.Dialer, at netip.AddrPort) error {
	c, err := castv2.Dial(ctx, dial, at, func(castv2.Event) {})
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Connect(castv2.Platform); err != nil {
		return err
	}
	e, err := c.Ask(ctx, castv2.Platform, castv2.Receiver, map[string]any{"type": "GET_STATUS"})
	if err == nil && e.Type != "RECEIVER_STATUS" {
		err = errNotDevice
	}
	return err
}

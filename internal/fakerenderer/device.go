// Package fakerenderer is a pretend TV for tests: a DLNA renderer that really
// fetches what it's given, and then only acts as if it's playing. It can also
// be as slow, silent and awkward as real ones.
package fakerenderer

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// Behaviour is how a device differs from a perfect one.
type Behaviour struct {
	Delay  time.Duration // before each answer
	Silent bool          // it accepts connections, but never answers
	// Refuse gives the UPnP error to answer each of these actions with.
	Refuse map[string]int
	// NoEvents means it refuses subscriptions.
	NoEvents bool

	StartDelay time.Duration // before it's PLAYING
	CantPlay   bool          // it gives up on whatever it's given
	OnlyPlays  string        // it gives up on addresses that don't end with this
	Locked     bool          // it can't be given anything else until it's stopped
	NotReady   time.Duration // after being given something, it refuses to play for this long

	SeekAfter  time.Duration // playing for less than this, it refuses to seek
	IgnoreSeek time.Duration // playing for less than this, it only says that it has

	NoPosition bool // it doesn't say how far it has got
	NoAddress  bool // it doesn't say what it's playing
	MutedZero  bool // it says that the volume is 0 while it's muted, as Rygel does
}

// Formats is what a new device says it can play.
const Formats = "http-get:*:video/mp4:*,http-get:*:video/x-matroska:*,http-get:*:audio/mpeg:DLNA.ORG_PN=MP3,http-get:*:audio/mpeg:*,http-get:*:image/jpeg:*"

const (
	stopped = "STOPPED"
	loading = "TRANSITIONING"
	playing = "PLAYING"
	paused  = "PAUSED_PLAYBACK"
	noMedia = "NO_MEDIA_PRESENT"
)

// Config is what a Device needs.
type Config struct {
	Name, UUID string
	HTTP       *http.Client // fetches what it plays, and sends its events
	Log        *slog.Logger
	MaxVolume  int // 100 if it's 0
}

// Device is a pretend TV.
type Device struct {
	Config
	device     *upnp.Device
	av, volume *gena.Publisher
	wg         sync.WaitGroup

	mu         sync.Mutex
	ctx        context.Context // nil unless running
	behaviour  Behaviour
	formats    string
	state      string
	uri        string
	metadata   string
	captions   string // where the subtitles are, or ""
	text       string // what was there
	loaded     time.Time
	generation int // goes up when what's playing changes, so that old timers can tell
	duration   time.Duration
	position   time.Duration // at since
	since      time.Time
	started    time.Time // when it last began to play something
	level      int
	muted      bool
	calls      []string
	fetches    []int
}

// New makes a device.
func New(c Config) *Device {
	if c.MaxVolume == 0 {
		c.MaxVolume = 100
	}
	d := &Device{Config: c, state: noMedia, formats: Formats, level: c.MaxVolume / 5}
	d.av = &gena.Publisher{Log: c.Log, HTTP: c.HTTP, State: d.changes("urn:schemas-upnp-org:metadata-1-0/AVT/", d.transportXML)}
	d.volume = &gena.Publisher{Log: c.Log, HTTP: c.HTTP, State: d.changes("urn:schemas-upnp-org:metadata-1-0/RCS/", d.volumeXML)}
	d.device = &upnp.Device{
		Type: "urn:schemas-upnp-org:device:MediaRenderer:1", UUID: c.UUID, Name: c.Name, Manufacturer: "Pretend", Model: "TV",
		Services: []*upnp.Service{d.transportService(), d.renderingService(), d.connectionService()}, Log: c.Log,
	}
	return d
}

// Types returns the types of the device and its services, for announcing.
func (d *Device) Types() []string { return d.device.Types() }

// Run lets the device play and send events until ctx is cancelled.
func (d *Device) Run(ctx context.Context) error {
	d.mu.Lock()
	d.ctx = ctx
	d.mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() { _ = d.av.Run(ctx) }) // neither ever fails
	wg.Go(func() { _ = d.volume.Run(ctx) })
	<-ctx.Done()
	d.mu.Lock()
	d.ctx = nil
	d.mu.Unlock()
	d.wg.Wait()
	wg.Wait()
	return nil
}

// Handler answers control points.
func (d *Device) Handler() http.Handler {
	mux := http.NewServeMux()
	d.device.Register(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := d.current()
		// The server only notices that someone has gone once it has read the
		// whole request.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if b.Silent {
			<-r.Context().Done()
			return
		}
		if b.Delay > 0 {
			select {
			case <-time.After(b.Delay):
			case <-r.Context().Done():
				return
			}
		}
		if r.Method == "SUBSCRIBE" && b.NoEvents {
			http.Error(w, "no events here", http.StatusNotImplemented)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (d *Device) current() Behaviour {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.behaviour
}

// Behave changes how the device behaves.
func (d *Device) Behave(b Behaviour) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.behaviour = b
}

// SetFormats changes what the device says it can play.
func (d *Device) SetFormats(list string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.formats = list
}

// Status is what the device is really doing, whatever it says.
type Status struct {
	State    string        `json:"state"`
	URI      string        `json:"uri"`
	Metadata string        `json:"metadata"`
	Position time.Duration `json:"position"`
	Volume   int           `json:"volume"`
	Muted    bool          `json:"muted"`
	Calls    []string      `json:"calls"`   // the actions that would change something
	Fetches  []int         `json:"fetches"` // the status of each request for something to play
	// Subtitles is the file that it was given to show with it, or "".
	Subtitles string `json:"subtitles"`
}

// Status returns what the device is doing.
func (d *Device) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Status{
		State: d.state, URI: d.uri, Metadata: d.metadata, Position: d.now(), Volume: d.level, Muted: d.muted,
		Calls: slices.Clone(d.calls), Fetches: slices.Clone(d.fetches), Subtitles: d.text,
	}
}

// now returns the position. Call it with mu held.
func (d *Device) now() time.Duration {
	if d.state != playing {
		return d.position
	}
	return d.position + time.Since(d.since)
}

// enter changes the state, and tells whoever has subscribed. Call it with mu
// held.
func (d *Device) enter(state string, position time.Duration) {
	d.generation++
	d.state, d.position, d.since = state, position, time.Now()
	d.publish(d.av, "urn:schemas-upnp-org:metadata-1-0/AVT/", d.transportXML())
	if state != playing || d.duration == 0 {
		return
	}
	d.later(max(0, d.duration-position), func() { d.enter(stopped, 0) })
}

// later does something after a while, with mu held, unless the state has
// changed since. Call it with mu held.
func (d *Device) later(wait time.Duration, do func()) {
	if d.ctx == nil {
		return
	}
	ctx, generation := d.ctx, d.generation
	d.wg.Go(func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.generation == generation {
			do()
		}
	})
}

// PressPlay, PressPause and PressStop are the buttons on the TV's own remote
// control.
func (d *Device) PressPlay() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == paused {
		d.enter(playing, d.position)
	}
}

// PressPause pauses.
func (d *Device) PressPause() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == playing {
		d.enter(paused, d.now())
	}
}

// PressStop stops.
func (d *Device) PressStop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enter(stopped, 0)
}

// PressVolume sets the volume, by the device's own numbers.
func (d *Device) PressVolume(level int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setVolume(level, d.muted)
}

// Skip moves on by itself, as nobody wants to wait for the end of a film.
func (d *Device) Skip(to time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enter(d.state, to)
}

// TakeOver has another app play something else.
func (d *Device) TakeOver() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.uri, d.metadata, d.duration = "http://192.0.2.1/another.mp4", "", 0
	d.enter(playing, 0)
}

// Fetch asks for what's loaded again, as a TV does after a long pause. It
// returns the status.
func (d *Device) Fetch(ctx context.Context) int {
	d.mu.Lock()
	uri := d.uri
	d.mu.Unlock()
	status := d.fetch(ctx, uri)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fetches = append(d.fetches, status)
	return status
}

func (d *Device) fetch(ctx context.Context, uri string) int {
	status, _ := d.get(ctx, uri)
	return status
}

// get returns the status, and the start of what's there.
func (d *Device) get(ctx context.Context, uri string) (int, string) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return 0, ""
	}
	r.Header.Set("Range", "bytes=0-65535")
	resp, err := d.HTTP.Do(r)
	if err != nil {
		return 0, ""
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return 0, ""
	}
	return resp.StatusCode, string(data)
}

// do starts to handle an action. It returns the error to answer with if the
// device is meant to refuse. Call it with mu held.
func (d *Device) do(action string, detail ...any) error {
	d.calls = append(d.calls, fmt.Sprint(append([]any{action}, detail...)...))
	if code := d.behaviour.Refuse[action]; code != 0 {
		return &upnp.Error{Code: code, Description: "Refused"}
	}
	return nil
}

var (
	errState  = &upnp.Error{Code: 701, Description: "Transition not available"}
	errLocked = &upnp.Error{Code: 705, Description: "Transport is locked"}
	errTarget = &upnp.Error{Code: 711, Description: "Illegal seek target"}
)

func (d *Device) load(uri, metadata string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.do("SetAVTransportURI"); err != nil {
		return err
	}
	if d.behaviour.Locked && d.state != stopped && d.state != noMedia {
		return errLocked
	}
	var didl struct {
		Resources []struct {
			Duration string `xml:"duration,attr"`
			Type     string `xml:"protocolInfo,attr"`
			URI      string `xml:",chardata"`
		} `xml:"item>res"`
	}
	if err := xml.Unmarshal([]byte(metadata), &didl); err != nil {
		return &upnp.Error{Code: 714, Description: "Illegal MIME-Type"} // as TVs do if it's missing
	}
	d.duration, d.captions, d.text = 0, "", ""
	for i, r := range didl.Resources {
		switch {
		case i == 0:
			d.duration, _ = upnp.ParseTime(r.Duration)
		case strings.Contains(r.Type, ":text/srt:") && d.captions == "":
			d.captions = strings.TrimSpace(r.URI)
		}
	}
	d.uri, d.metadata, d.loaded, d.started = uri, metadata, time.Now(), time.Time{}
	if d.state == playing {
		d.start()
	} else {
		d.enter(stopped, 0)
	}
	return nil
}

func (d *Device) play() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.do("Play"); err != nil {
		return err
	}
	switch {
	case d.state == noMedia || time.Since(d.loaded) < d.behaviour.NotReady:
		return errState
	case d.state == paused:
		d.enter(playing, d.position)
	case d.state == stopped:
		d.start()
	}
	return nil
}

// start fetches what was loaded, and plays it if that works. Call it with mu
// held.
func (d *Device) start() {
	d.enter(loading, 0)
	uri, captions, ctx, generation := d.uri, d.captions, d.ctx, d.generation
	if ctx == nil {
		return
	}
	d.wg.Go(func() {
		status := d.fetch(ctx, uri)
		found, text := 0, ""
		if captions != "" {
			found, text = d.get(ctx, captions)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.fetches = append(d.fetches, status)
		if d.generation != generation {
			return
		}
		if d.text = ""; found == http.StatusOK || found == http.StatusPartialContent {
			d.text = text
		}
		d.later(d.behaviour.StartDelay, func() {
			if d.behaviour.CantPlay || !strings.HasSuffix(uri, d.behaviour.OnlyPlays) || (status != http.StatusOK && status != http.StatusPartialContent) {
				d.enter(stopped, 0)
				return
			}
			d.started = time.Now()
			d.enter(playing, 0)
		})
	})
}

func (d *Device) pause() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.do("Pause"); err != nil {
		return err
	}
	if d.state != playing {
		return errState
	}
	d.enter(paused, d.now())
	return nil
}

func (d *Device) stop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.do("Stop"); err != nil {
		return err
	}
	if d.state == noMedia {
		return errState
	}
	d.enter(stopped, 0)
	return nil
}

func (d *Device) seek(target string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.do("Seek", " ", target); err != nil {
		return err
	}
	to, ok := upnp.ParseTime(target)
	switch {
	case !ok || (d.duration > 0 && to > d.duration):
		return errTarget
	case d.state != playing && d.state != paused, time.Since(d.started) < d.behaviour.SeekAfter:
		return errState
	case time.Since(d.started) < d.behaviour.IgnoreSeek:
		return nil
	}
	d.enter(d.state, to)
	return nil
}

// setVolume changes the sound and tells whoever has subscribed. Call it with
// mu held.
func (d *Device) setVolume(level int, muted bool) {
	d.level, d.muted = level, muted
	d.publish(d.volume, "urn:schemas-upnp-org:metadata-1-0/RCS/", d.volumeXML())
}

func (d *Device) publish(p *gena.Publisher, namespace, inside string) {
	p.Publish(gena.Variable{Name: "LastChange", Value: lastChange(namespace, inside)})
}

// changes returns what new subscribers are sent.
func (d *Device) changes(namespace string, inside func() string) func(context.Context) ([]gena.Variable, error) {
	return func(context.Context) ([]gena.Variable, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return []gena.Variable{{Name: "LastChange", Value: lastChange(namespace, inside())}}, nil
	}
}

func lastChange(namespace, inside string) string {
	return `<Event xmlns="` + namespace + `"><InstanceID val="0">` + inside + `</InstanceID></Event>`
}

func (d *Device) transportXML() string { return `<TransportState val="` + d.state + `"/>` }

func (d *Device) volumeXML() string {
	return fmt.Sprintf(`<Volume channel="Master" val="%d"/><Mute channel="Master" val="%d"/>`, d.level, number(d.muted))
}

func number(b bool) int {
	if b {
		return 1
	}
	return 0
}

// arg is an argument whose variable has the same name, but for a prefix.
func args(names ...string) []upnp.Argument {
	var all []upnp.Argument
	for _, n := range names {
		all = append(all, upnp.Argument{Name: n, Variable: "A_ARG_TYPE_" + n})
	}
	return all
}

func variables(kinds ...string) []upnp.Variable {
	all := []upnp.Variable{{Name: "LastChange", Type: "string", Events: true}}
	for i := 0; i < len(kinds); i += 2 {
		all = append(all, upnp.Variable{Name: "A_ARG_TYPE_" + kinds[i], Type: kinds[i+1]})
	}
	return all
}

// simple is an action that answers nothing.
func simple(name string, do func(in map[string]string) error, in ...string) upnp.Action {
	return upnp.Action{Name: name, In: args(append([]string{"InstanceID"}, in...)...), Do: func(_ *http.Request, in map[string]string) ([]string, error) {
		if in["InstanceID"] != "0" {
			return nil, &upnp.Error{Code: 718, Description: "Invalid InstanceID"}
		}
		return nil, do(in)
	}}
}

func (d *Device) transportService() *upnp.Service {
	return &upnp.Service{
		Name: "AVTransport", Type: "urn:schemas-upnp-org:service:AVTransport:1", ID: "urn:upnp-org:serviceId:AVTransport", Events: d.av,
		Variables: variables("InstanceID", "ui4", "CurrentURI", "string", "CurrentURIMetaData", "string", "Speed", "string", "Unit", "string",
			"Target", "string", "Text", "string", "Number", "i4"),
		Actions: []upnp.Action{
			simple("SetAVTransportURI", func(in map[string]string) error { return d.load(in["CurrentURI"], in["CurrentURIMetaData"]) },
				"CurrentURI", "CurrentURIMetaData"),
			simple("Play", func(map[string]string) error { return d.play() }, "Speed"),
			simple("Pause", func(map[string]string) error { return d.pause() }),
			simple("Stop", func(map[string]string) error { return d.stop() }),
			simple("Seek", func(in map[string]string) error {
				if in["Unit"] != "REL_TIME" {
					return &upnp.Error{Code: 710, Description: "Seek mode not supported"}
				}
				return d.seek(in["Target"])
			}, "Unit", "Target"),
			{
				Name: "GetTransportInfo", In: args("InstanceID"),
				Out: []upnp.Argument{{Name: "CurrentTransportState", Variable: "A_ARG_TYPE_Text"},
					{Name: "CurrentTransportStatus", Variable: "A_ARG_TYPE_Text"}, {Name: "CurrentSpeed", Variable: "A_ARG_TYPE_Text"}},
				Do: func(*http.Request, map[string]string) ([]string, error) {
					return []string{d.Status().State, "OK", "1"}, nil
				},
			},
			{
				Name: "GetPositionInfo", In: args("InstanceID"),
				Out: []upnp.Argument{
					{Name: "Track", Variable: "A_ARG_TYPE_Number"}, {Name: "TrackDuration", Variable: "A_ARG_TYPE_Text"},
					{Name: "TrackMetaData", Variable: "A_ARG_TYPE_Text"}, {Name: "TrackURI", Variable: "A_ARG_TYPE_Text"},
					{Name: "RelTime", Variable: "A_ARG_TYPE_Text"}, {Name: "AbsTime", Variable: "A_ARG_TYPE_Text"},
					{Name: "RelCount", Variable: "A_ARG_TYPE_Number"}, {Name: "AbsCount", Variable: "A_ARG_TYPE_Number"},
				},
				Do: func(*http.Request, map[string]string) ([]string, error) { return d.positionInfo(), nil },
			},
		},
	}
}

func (d *Device) positionInfo() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	uri, at := d.uri, upnp.Time(d.now())
	if d.behaviour.NoAddress {
		uri = ""
	}
	if d.behaviour.NoPosition {
		at = "NOT_IMPLEMENTED"
	}
	return []string{"1", upnp.Time(d.duration), d.metadata, uri, at, "NOT_IMPLEMENTED", "2147483647", "2147483647"}
}

func (d *Device) renderingService() *upnp.Service {
	all := variables("InstanceID", "ui4", "Channel", "string", "DesiredVolume", "ui4", "DesiredMute", "string")
	s := &upnp.Service{
		Name: "RenderingControl", Type: "urn:schemas-upnp-org:service:RenderingControl:1", ID: "urn:upnp-org:serviceId:RenderingControl", Events: d.volume,
		Variables: append(all, upnp.Variable{Name: "Volume", Type: "ui4", Maximum: d.MaxVolume}, upnp.Variable{Name: "Mute", Type: "boolean"}),
	}
	s.Actions = []upnp.Action{
		simple("SetVolume", func(in map[string]string) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			if err := d.do("SetVolume", " ", in["DesiredVolume"]); err != nil {
				return err
			}
			level, err := strconv.Atoi(in["DesiredVolume"])
			if err != nil || level > d.MaxVolume {
				return upnp.ErrInvalidArgs
			}
			d.setVolume(level, d.muted)
			return nil
		}, "Channel", "DesiredVolume"),
		simple("SetMute", func(in map[string]string) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			if err := d.do("SetMute", " ", in["DesiredMute"]); err != nil {
				return err
			}
			d.setVolume(d.level, in["DesiredMute"] == "1")
			return nil
		}, "Channel", "DesiredMute"),
		{
			Name: "GetVolume", In: args("InstanceID", "Channel"), Out: []upnp.Argument{{Name: "CurrentVolume", Variable: "Volume"}},
			Do: func(*http.Request, map[string]string) ([]string, error) {
				d.mu.Lock()
				defer d.mu.Unlock()
				if code := d.behaviour.Refuse["GetVolume"]; code != 0 {
					return nil, &upnp.Error{Code: code}
				}
				if d.muted && d.behaviour.MutedZero {
					return []string{"0"}, nil
				}
				return []string{strconv.Itoa(d.level)}, nil
			},
		},
		{
			Name: "GetMute", In: args("InstanceID", "Channel"), Out: []upnp.Argument{{Name: "CurrentMute", Variable: "Mute"}},
			Do: func(*http.Request, map[string]string) ([]string, error) {
				return []string{strconv.Itoa(number(d.Status().Muted))}, nil
			},
		},
	}
	return s
}

func (d *Device) connectionService() *upnp.Service {
	return &upnp.Service{
		Name: "ConnectionManager", Type: "urn:schemas-upnp-org:service:ConnectionManager:1", ID: "urn:upnp-org:serviceId:ConnectionManager",
		Variables: []upnp.Variable{{Name: "SourceProtocolInfo", Type: "string"}, {Name: "SinkProtocolInfo", Type: "string"}},
		Actions: []upnp.Action{{
			Name: "GetProtocolInfo", Out: []upnp.Argument{{Name: "Source", Variable: "SourceProtocolInfo"}, {Name: "Sink", Variable: "SinkProtocolInfo"}},
			Do: func(*http.Request, map[string]string) ([]string, error) {
				d.mu.Lock()
				defer d.mu.Unlock()
				if code := d.behaviour.Refuse["GetProtocolInfo"]; code != 0 {
					return nil, &upnp.Error{Code: code}
				}
				return []string{"", d.formats}, nil
			},
		}},
	}
}

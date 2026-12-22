// Package fakecast is a pretend Chromecast for tests. It speaks the same
// protocol, and fetches what it's given as the page inside a real one would,
// but then only acts as if it's playing. It can also be slow, silent and
// awkward.
//
// It's modelled on Google's documents and on what other people's programs
// expect, not on a real device.
package fakecast

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/castv2"
)

// Behaviour is how a device differs from a perfect one.
type Behaviour struct {
	Delay  time.Duration // before each answer
	Silent bool          // it accepts connections, but never answers
	// Refuse gives the answer to these requests, such as LAUNCH_ERROR to LAUNCH.
	Refuse map[string]string

	LaunchDelay time.Duration // before the player is there, though it answers at once
	StartDelay  time.Duration // before it plays what it was given
	CantPlay    bool          // it fails to load whatever it's given
	OnlyPlays   string        // it fails to load addresses that don't end with this
	GivesUp     bool          // it accepts everything, and then fails to play it

	Taciturn    bool // it says nothing unless it's asked
	Other       bool // it calls what it was given something else
	FixedVolume bool // it's set on the TV
}

const (
	player   = "CC1AD845" // Google's Default Media Receiver
	backdrop = "E8C28D3C"

	idle      = "IDLE"
	buffering = "BUFFERING"
	playing   = "PLAYING"
	paused    = "PAUSED"

	// origin is where the page of the Default Media Receiver comes from.
	origin = "https://www.gstatic.com"
)

// Config is what a Device needs.
type Config struct {
	HTTP *http.Client // fetches what it plays
	Log  *slog.Logger
}

// Device is a pretend Chromecast.
type Device struct {
	Config
	wg sync.WaitGroup

	mu        sync.Mutex
	ctx       context.Context // nil unless running
	behaviour Behaviour
	clients   map[*client]bool
	started   int // apps so far

	app       string // its ID, or "" for none
	session   string
	transport string
	ready     bool // the app answers

	media      int // the media session; 0 if there's none
	loaded     request
	state      string
	reason     string
	position   time.Duration // at since
	since      time.Time
	duration   time.Duration
	generation int // goes up with each change, so that old timers can tell
	level      float64
	muted      bool

	calls   []string
	fetches []int
	text    string
}

// request is anything that a client may ask, with the parts that matter here.
type request struct {
	Type      string  `json:"type"`
	RequestID int     `json:"requestId"`
	AppID     string  `json:"appId"`
	SessionID string  `json:"sessionId"`
	Session   int     `json:"mediaSessionId"`
	Time      float64 `json:"currentTime"`
	Autoplay  *bool   `json:"autoplay"`
	Volume    struct {
		Level *float64 `json:"level"`
		Muted *bool    `json:"muted"`
	} `json:"volume"`
	Media struct {
		ContentID    string         `json:"contentId"`
		ContentType  string         `json:"contentType"`
		StreamType   string         `json:"streamType"`
		Duration     float64        `json:"duration"`
		Metadata     map[string]any `json:"metadata"`
		Segments     string         `json:"hlsSegmentFormat"`
		VideoSegment string         `json:"hlsVideoSegmentFormat"`
		Tracks       []struct {
			ID   int    `json:"trackId"`
			URL  string `json:"trackContentId"`
			Type string `json:"trackContentType"`
		} `json:"tracks"`
	} `json:"media"`
	Active []int `json:"activeTrackIds"`

	raw string
}

// New makes a device.
func New(c Config) *Device {
	return &Device{Config: c, clients: map[*client]bool{}, app: backdrop, session: "session-0", transport: "transport-0", ready: true, state: idle, level: 0.2}
}

// Serve answers whoever connects to a listener, until ctx is cancelled.
func (d *Device) Serve(ctx context.Context, l net.Listener) error {
	certificate, err := selfSigned()
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.ctx = ctx
	d.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		c, err := l.Accept()
		if err != nil {
			d.mu.Lock()
			d.ctx = nil
			clients := d.clients
			d.clients = map[*client]bool{}
			d.mu.Unlock()
			for c := range clients {
				c.close()
			}
			d.wg.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		conn := &client{d: d, c: tls.Server(c, &tls.Config{Certificates: []tls.Certificate{certificate}}), plain: c, out: make(chan castv2.Message, 64), done: make(chan struct{}), to: map[string]bool{}}
		d.mu.Lock()
		d.clients[conn] = true
		d.mu.Unlock()
		d.wg.Go(conn.read)
		d.wg.Go(conn.write)
	}
}

// selfSigned makes a certificate as devices do for themselves.
func selfSigned() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "00112233-4455-6677-8899-aabbccddeeff"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// client is one connection.
type client struct {
	d     *Device
	c     *tls.Conn
	plain net.Conn
	out   chan castv2.Message
	once  sync.Once
	done  chan struct{}

	to map[string]bool // what it's connected to; only with the device's mu
}

func (c *client) close() {
	c.once.Do(func() {
		close(c.done)
		c.plain.Close()
	})
}

func (c *client) write() {
	defer c.close()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		m := castv2.Message{Source: castv2.Platform, Destination: castv2.Us, Namespace: castv2.Heartbeat, Payload: `{"type":"PING"}`}
		select {
		case m = <-c.out:
		case <-ticker.C:
		case <-c.done:
			return
		}
		b := c.d.current()
		if b.Silent {
			continue
		}
		if b.Delay > 0 && m.Namespace != castv2.Heartbeat && !c.d.sleep(b.Delay) {
			return
		}
		if castv2.Write(c.c, m) != nil {
			return
		}
	}
}

// sleep waits, unless the device stops first.
func (d *Device) sleep(t time.Duration) bool {
	d.mu.Lock()
	ctx := d.ctx
	d.mu.Unlock()
	if ctx == nil {
		return false
	}
	timer := time.NewTimer(t)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *client) read() {
	defer func() {
		c.close()
		c.d.mu.Lock()
		defer c.d.mu.Unlock()
		delete(c.d.clients, c)
	}()
	for {
		// A real one hangs up too if it hears nothing.
		_ = c.plain.SetReadDeadline(time.Now().Add(15 * time.Second))
		m, err := castv2.Read(c.c)
		if err != nil {
			return
		}
		q := request{raw: m.Payload}
		if err := json.Unmarshal([]byte(m.Payload), &q); err != nil {
			c.d.Log.Warn("a message makes no sense", "error", err)
			continue
		}
		c.d.mu.Lock()
		c.d.handle(c, m, q)
		c.d.mu.Unlock()
	}
}

// send queues a message. Nobody waits for a client that doesn't read.
func (c *client) send(from, to, namespace string, body map[string]any) {
	text, err := json.Marshal(body)
	if err != nil {
		panic(err) // it's all made here
	}
	select {
	case c.out <- castv2.Message{Source: from, Destination: to, Namespace: namespace, Payload: string(text)}:
	default:
		go c.close()
	}
}

// handle deals with one message. Call it with mu held, as with all that follow.
func (d *Device) handle(c *client, m castv2.Message, q request) {
	if m.Namespace == castv2.Connection {
		switch q.Type {
		case "CONNECT":
			c.to[m.Destination] = true
		case "CLOSE":
			delete(c.to, m.Destination)
		}
		return
	}
	if !c.to[m.Destination] {
		return // it has to connect first
	}
	if m.Namespace == castv2.Heartbeat {
		if q.Type == "PING" {
			c.send(m.Destination, m.Source, castv2.Heartbeat, map[string]any{"type": "PONG"})
		}
		return
	}
	answer := func(body map[string]any) {
		body["requestId"] = q.RequestID
		c.send(m.Destination, m.Source, m.Namespace, body)
	}
	if q.Type != "GET_STATUS" {
		call := q.Type
		if q.Type == "SEEK" {
			call += fmt.Sprint(" ", q.Time)
		}
		d.calls = append(d.calls, call)
	}
	if no := d.behaviour.Refuse[q.Type]; no != "" {
		answer(map[string]any{"type": no, "reason": "NOT_ALLOWED"})
		return
	}
	switch {
	case m.Destination == castv2.Platform && m.Namespace == castv2.Receiver:
		d.platform(q, answer)
	case m.Destination == d.transport && m.Namespace == castv2.Media && d.app == player && d.ready:
		d.player(q, answer)
	}
}

func (d *Device) platform(q request, answer func(map[string]any)) {
	switch q.Type {
	case "GET_STATUS":
	case "LAUNCH":
		if q.AppID != player {
			answer(map[string]any{"type": "LAUNCH_ERROR", "reason": "NOT_FOUND"})
			return
		}
		d.open(player)
		if wait := d.behaviour.LaunchDelay; wait > 0 {
			d.ready = false
			generation := d.generation
			d.after(wait, func() {
				if d.generation == generation {
					d.ready = true
					d.tellReceiver()
				}
			})
		}
	case "STOP":
		if q.SessionID != d.session {
			answer(map[string]any{"type": "INVALID_REQUEST", "reason": "INVALID_SESSION_ID"})
			return
		}
		d.open(backdrop)
	case "SET_VOLUME":
		if d.behaviour.FixedVolume {
			answer(map[string]any{"type": "INVALID_REQUEST", "reason": "INVALID_COMMAND"})
			return
		}
		if q.Volume.Level != nil {
			d.level = *q.Volume.Level
		}
		if q.Volume.Muted != nil {
			d.muted = *q.Volume.Muted
		}
	default:
		answer(map[string]any{"type": "INVALID_REQUEST", "reason": "INVALID_COMMAND"})
		return
	}
	answer(d.receiverStatus())
	if q.Type != "GET_STATUS" {
		d.tellReceiver()
	}
}

// open starts an app in place of whatever is there.
func (d *Device) open(app string) {
	if d.app == app {
		return
	}
	for c := range d.clients {
		if c.to[d.transport] {
			delete(c.to, d.transport)
			c.send(d.transport, castv2.Us, castv2.Connection, map[string]any{"type": "CLOSE"})
		}
	}
	d.started++
	d.generation++
	d.app, d.session, d.transport = app, fmt.Sprint("session-", d.started), fmt.Sprint("transport-", d.started)
	d.ready, d.media, d.state, d.reason, d.position = true, 0, idle, "", 0
}

func (d *Device) receiverStatus() map[string]any {
	apps := []any{}
	if d.ready {
		// The idle screen plays nothing, and doesn't say that it could.
		can := []any{}
		if d.app != backdrop {
			can = append(can, map[string]any{"name": castv2.Media})
		}
		apps = append(apps, map[string]any{
			"appId": d.app, "sessionId": d.session, "transportId": d.transport, "isIdleScreen": d.app == backdrop,
			"displayName": "An app", "statusText": "", "namespaces": can,
		})
	}
	control := "attenuation"
	if d.behaviour.FixedVolume {
		control = "fixed"
	}
	// As a real one, which keeps it as a float of 32 bits.
	volume := map[string]any{"level": float64(float32(d.level)), "muted": d.muted, "controlType": control, "stepInterval": 0.05}
	return map[string]any{"type": "RECEIVER_STATUS", "requestId": 0, "status": map[string]any{"applications": apps, "volume": volume}}
}

func (d *Device) tellReceiver() {
	if d.behaviour.Taciturn {
		return
	}
	for c := range d.clients {
		if c.to[castv2.Platform] {
			c.send(castv2.Platform, castv2.Everyone, castv2.Receiver, d.receiverStatus())
		}
	}
}

func (d *Device) player(q request, answer func(map[string]any)) {
	wrong := func(ok bool) bool {
		switch {
		case d.media == 0 || q.Session != d.media || d.state == idle:
			answer(map[string]any{"type": "INVALID_REQUEST", "reason": "INVALID_MEDIA_SESSION_ID"})
		case !ok:
			answer(map[string]any{"type": "INVALID_PLAYER_STATE"})
		default:
			return false
		}
		return true
	}
	switch q.Type {
	case "GET_STATUS":
		answer(d.mediaStatus(true))
		return
	case "LOAD":
		d.load(q, answer)
		return
	case "PLAY":
		if wrong(d.state == paused) {
			return
		}
		d.enter(playing, d.position)
	case "PAUSE":
		if wrong(d.state == playing) {
			return
		}
		d.enter(paused, d.now())
	case "SEEK":
		if wrong(true) {
			return
		}
		to := time.Duration(q.Time * float64(time.Second))
		if d.duration > 0 {
			to = min(to, d.duration)
		}
		d.enter(d.state, to)
	case "STOP":
		if wrong(true) {
			return
		}
		d.end("CANCELLED")
	default:
		answer(map[string]any{"type": "INVALID_REQUEST", "reason": "INVALID_COMMAND"})
		return
	}
	answer(d.mediaStatus(false))
}

func (d *Device) load(q request, answer func(map[string]any)) {
	if d.media != 0 && d.state != idle {
		d.end("INTERRUPTED")
	}
	d.media++
	d.loaded, d.text = q, ""
	d.duration = time.Duration(q.Media.Duration * float64(time.Second))
	d.enter(buffering, time.Duration(q.Time*float64(time.Second)))
	media, generation := d.media, d.generation
	b, ctx := d.behaviour, d.ctx
	if ctx == nil {
		return
	}
	d.wg.Go(func() {
		status, text := d.fetch(ctx, q)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.fetches = append(d.fetches, status)
		if d.media != media {
			answer(map[string]any{"type": "LOAD_CANCELLED"})
			return
		}
		if b.CantPlay || !strings.HasSuffix(q.Media.ContentID, b.OnlyPlays) || status/100 != 2 {
			d.end("ERROR")
			answer(map[string]any{"type": "LOAD_FAILED", "detailedErrorCode": 104})
			return
		}
		d.text = text
		answer(d.mediaStatus(true))
		if b.GivesUp {
			d.end("ERROR")
			return
		}
		d.after(b.StartDelay, func() {
			if d.generation != generation {
				return
			}
			if q.Autoplay != nil && !*q.Autoplay {
				d.enter(paused, d.position)
			} else {
				d.enter(playing, d.position)
			}
		})
	})
}

func (d *Device) mediaStatus(whole bool) map[string]any {
	all := []any{}
	if d.media != 0 {
		s := map[string]any{
			"mediaSessionId": d.media, "playerState": d.state, "currentTime": d.now().Seconds(), "playbackRate": 1, "supportedMediaCommands": 274447,
			"volume": map[string]any{"level": 1, "muted": false}, "activeTrackIds": d.loaded.Active,
		}
		if d.state == idle {
			s["idleReason"], s["currentTime"] = d.reason, 0
		}
		if whole {
			id := d.loaded.Media.ContentID
			if d.behaviour.Other {
				id = "something else"
			}
			s["media"] = map[string]any{"contentId": id, "contentType": d.loaded.Media.ContentType, "duration": d.duration.Seconds()}
		}
		all = append(all, s)
	}
	return map[string]any{"type": "MEDIA_STATUS", "requestId": 0, "status": all}
}

func (d *Device) tellMedia(whole bool) {
	if d.behaviour.Taciturn {
		return
	}
	for c := range d.clients {
		if c.to[d.transport] {
			c.send(d.transport, castv2.Everyone, castv2.Media, d.mediaStatus(whole))
		}
	}
}

func (d *Device) now() time.Duration {
	if d.state != playing {
		return d.position
	}
	return d.position + time.Since(d.since)
}

// enter changes the state, and tells everyone.
func (d *Device) enter(state string, position time.Duration) {
	d.generation++
	d.state, d.reason, d.position, d.since = state, "", position, time.Now()
	d.tellMedia(false)
	if state != playing || d.duration == 0 {
		return
	}
	generation := d.generation
	d.after(max(0, d.duration-position), func() {
		if d.generation == generation {
			d.end("FINISHED")
		}
	})
}

func (d *Device) end(reason string) {
	d.generation++
	d.state, d.reason, d.position = idle, reason, 0
	d.tellMedia(false)
}

// after does something later, with mu held.
func (d *Device) after(wait time.Duration, do func()) {
	if d.ctx == nil {
		return
	}
	d.wg.Go(func() {
		if d.sleep(wait) {
			d.mu.Lock()
			defer d.mu.Unlock()
			do()
		}
	})
}

// fetch gets the start of what it was given, and the subtitles, under the rules
// that browsers have for a page from somewhere else.
func (d *Device) fetch(ctx context.Context, q request) (status int, text string) {
	status, list := d.get(ctx, q.Media.ContentID, "bytes=0-")
	if status/100 == 2 && strings.Contains(strings.ToLower(q.Media.ContentType), "mpegurl") {
		// Without this it expects MPEG-TS, which this isn't.
		if q.Media.Segments != "fmp4" || q.Media.VideoSegment != "fmp4" || !strings.HasPrefix(list, "#EXTM3U\n") {
			return http.StatusUnsupportedMediaType, ""
		}
		base, err := url.Parse(q.Media.ContentID)
		if err != nil {
			return 0, ""
		}
		parts := 0
		for line := range strings.Lines(list) {
			line = strings.TrimSpace(line)
			if name, ok := strings.CutPrefix(line, `#EXT-X-MAP:URI="`); ok {
				line = strings.TrimSuffix(name, `"`)
			}
			if line == "" || line[0] == '#' || parts == 3 {
				continue
			}
			parts++
			part := *base
			part.Path = path.Join(path.Dir(base.Path), line)
			if status, _ = d.get(ctx, part.String(), ""); status != http.StatusOK {
				return status, ""
			}
		}
	}
	for _, track := range q.Media.Tracks {
		if slices.Contains(q.Active, track.ID) && track.Type == "text/vtt" {
			if found, body := d.get(ctx, track.URL, ""); found == http.StatusOK {
				text = body
			}
		}
	}
	return status, text
}

// get returns 0 if a browser wouldn't let the page have the answer.
func (d *Device) get(ctx context.Context, address, part string) (int, string) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, ""
	}
	r.Header.Set("Origin", origin)
	if part != "" {
		r.Header.Set("Range", part)
	}
	resp, err := d.HTTP.Do(r)
	if err != nil {
		return 0, ""
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return 0, ""
	}
	if allowed := resp.Header.Get("Access-Control-Allow-Origin"); allowed != "*" && allowed != origin {
		return 0, ""
	}
	return resp.StatusCode, string(data)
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

// Status is what the device is really doing, whatever it says.
type Status struct {
	App      string        `json:"app"`
	State    string        `json:"state"`
	URI      string        `json:"uri"`
	Request  string        `json:"request"` // the one that loaded it
	Position time.Duration `json:"position"`
	Volume   int           `json:"volume"` // percent
	Muted    bool          `json:"muted"`
	Calls    []string      `json:"calls"`   // the requests that would change something
	Fetches  []int         `json:"fetches"` // the result of getting each thing it was given
	// Subtitles is the file that it was given to show with it, or "".
	Subtitles string `json:"subtitles"`
}

// Status returns what the device is doing.
func (d *Device) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Status{
		App: d.app, State: d.state, URI: d.loaded.Media.ContentID, Request: d.loaded.raw, Position: d.now(), Volume: int(d.level*100 + 0.5), Muted: d.muted,
		Calls: slices.Clone(d.calls), Fetches: slices.Clone(d.fetches), Subtitles: d.text,
	}
}

// PressPlay, PressPause and PressStop are what someone does with the TV's own
// remote control, or by asking a speaker.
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

// PressStop closes the player.
func (d *Device) PressStop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open(backdrop)
	d.tellReceiver()
}

// Skip moves on by itself, as nobody wants to wait for the end of a film.
func (d *Device) Skip(to time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enter(d.state, to)
}

// TakeOver has another app start.
func (d *Device) TakeOver() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open("233637DE")
	d.tellReceiver()
}

// TakeOverPlayer has someone else give the same player something else.
func (d *Device) TakeOverPlayer() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.end("INTERRUPTED")
	d.media++
	d.loaded, d.duration = request{}, 0
	d.loaded.Media.ContentID = "http://192.0.2.1/another.mp4"
	d.enter(playing, 0)
}

// HangUp breaks every connection, as when Wi-Fi drops out.
func (d *Device) HangUp() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for c := range d.clients {
		c.close()
	}
}

// Announcement returns the name that a device announces itself by, and what it
// says about itself.
func Announcement(id, name, model string, screen bool) (instance string, text []string) {
	can := "4100"
	if screen {
		can = "4101"
	}
	return "Pretend-" + id, []string{"id=" + id, "ve=05", "md=" + model, "fn=" + name, "ca=" + can, "st=0", "rs="}
}

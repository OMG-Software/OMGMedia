// Package fcast finds and controls receivers of FCast, an open protocol for
// sending media to other screens.
//
// Nothing that a receiver sends is trusted. It's only ever contacted at its own
// address, and what it says is limited in size and time.
package fcast

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/fcast"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/nearby"
)

const (
	connectTimeout = 8 * time.Second
	commandTimeout = 10 * time.Second
	// startTimeout is how long to wait for something to start, or fail. After
	// that, it's as if it's loading.
	startTimeout = 5 * time.Second

	tellEvery = time.Second
	soonest   = 200 * time.Millisecond // however much the device says
	// lostAfter is how long to try to get a connection back. Wi-Fi can drop out
	// for a few seconds.
	lostAfter = 20 * time.Second

	// Receivers say how far they are at least every second while they play. Some
	// say nothing if they're stopped, so after quietFor without news we connect
	// again, which is the only way to ask. A paused one is quiet anyway.
	quietFor       = 3 * time.Second
	askAgain       = 10 * time.Second
	askAgainPaused = 30 * time.Second

	// idleFor is how long a receiver has to do nothing for it to count, as it
	// does so between one thing and the next. startWithin is the same for one
	// that hasn't started yet.
	idleFor     = 2 * time.Second
	startWithin = 30 * time.Second
	// settling is how long old news can still come in after a change.
	settling = 2 * time.Second

	maxTitle = 500 // characters, as a message can't be too long
)

// Config is what renderers need to work.
type Config struct {
	Log *slog.Logger
	// Profile returns how to treat a device now, which can change at any time.
	// Nil means that all are the same.
	Profile func(renderer.Info) *device.Profile
	// Dial connects to a device. It's nil for the real network.
	Dial fcast.Dialer
}

// Renderer controls one receiver.
type Renderer struct {
	Config
	device nearby.Device

	turn chan struct{} // held while changing something, or connecting
	wake chan struct{} // holds one signal to tell the state again
	news chan struct{} // holds one signal that something has started or failed

	mu   sync.Mutex
	conn *fcast.Conn // nil unless someone needs it
	// users is how many need the connection. It ends with the last.
	users int
	asked time.Time    // when it was last connected to
	media *fcast.Media // what it can play, if it has said so

	volume int // percent, or -1 if it hasn't said
	// There's no way to mute a receiver but to set the volume to 0. Volume is
	// then what it was before.
	muted   bool
	settled time.Time // when news of the volume can be trusted again

	loaded  renderer.Playable
	pending bool   // it hasn't been given that yet
	old     string // the address of what it had before
	at      time.Time
	has     bool // it has said, on this connection, that it still has it
	unsure  bool // it may have been stopped while we weren't connected
	foreign bool // it has been given something else
	over    bool // it has ended, or been stopped
	started bool // it has played, however little
	failed  string

	state    fcast.State
	since    time.Time     // when the state was last something else
	position time.Duration // at heard
	heard    time.Time     // the last news of how it's playing
	speed    float64
	length   time.Duration
	sought   time.Time // when we last moved it, to target
	target   time.Duration
}

func newRenderer(c Config, d nearby.Device) *Renderer {
	return &Renderer{Config: c, device: d, turn: make(chan struct{}, 1), wake: make(chan struct{}, 1), news: make(chan struct{}, 1), volume: -1}
}

// Info says which device it is.
func (r *Renderer) Info() renderer.Info { return r.device.Info }

func (r *Renderer) key() fcast.Key { return fcast.Key(r.device.Key) }

func (r *Renderer) profile() *device.Profile {
	if r.Profile == nil {
		return device.Unknown()
	}
	return r.Profile(r.device.Info)
}

// Capabilities says what the device can play. Only those with a key say so
// themselves.
func (r *Renderer) Capabilities(ctx context.Context) (playback.Capabilities, error) {
	if r.key() == "" {
		caps := r.profile().Correct(anyReceiver)
		caps.Subtitles = playback.TextHidden // there's no way to send them
		return caps, nil
	}
	r.mu.Lock()
	known := r.media
	r.mu.Unlock()
	if known == nil {
		if err := r.with(ctx, func(context.Context, *fcast.Conn) error { return nil }); err != nil {
			return playback.Capabilities{}, err
		}
		r.mu.Lock()
		known = r.media
		r.mu.Unlock()
	}
	return r.profile().Correct(capabilities(known)), nil
}

// use returns a connection, and a function to call when it's no longer needed.
// The caller must hold the turn.
func (r *Renderer) use(ctx context.Context) (*fcast.Conn, func(), error) {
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
	var c *fcast.Conn
	if r.users == 0 {
		c, r.conn = r.conn, nil
	}
	r.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

// connect opens a connection in place of an old one. The receiver then says how
// things are, as far as it ever does.
func (r *Renderer) connect(ctx context.Context, old *fcast.Conn) (*fcast.Conn, error) {
	if old != nil {
		old.Close()
	}
	r.mu.Lock()
	r.has, r.asked = false, time.Now()
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	c, err := fcast.Dial(ctx, r.Dial, r.device.At, r.key(), r.hear)
	if err != nil {
		return nil, err
	}
	peer := c.Peer()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.conn, r.asked = c, time.Now()
	if peer.Media != nil {
		r.media = peer.Media
	}
	switch {
	case !r.playing():
	case peer.Has && peer.Loaded == "":
		r.over = true // someone stopped it, or it has started again
	case peer.Has && peer.Loaded != r.loaded.URL:
		r.foreign = true
	case !peer.Has && !r.has:
		r.unsure = r.state != fcast.Paused || peer.Version >= 4 // an old one can't tell us
	}
	return c, nil
}

// playing reports whether the device has what we gave it, as far as we know.
// Call it with mu held.
func (r *Renderer) playing() bool {
	return r.loaded.ID != "" && !r.pending && !r.over && !r.foreign
}

// hear takes what the device says, on the connection's own goroutine.
func (r *Renderer) hear(what any) {
	r.mu.Lock()
	r.take(what)
	r.mu.Unlock()
	r.look()
}

// take works out what news means. Call it with mu held.
func (r *Renderer) take(what any) {
	now := time.Now()
	switch w := what.(type) {
	case fcast.Volume:
		// A receiver repeats what it was told, which may be behind.
		if level := percent(w.Level); !now.Before(r.settled) && !(r.muted && level == 0) {
			r.volume, r.muted = level, false
		}
		return
	case fcast.Failed:
		reason := plain(w.Reason)
		switch {
		case w.What == fcast.Subtitles:
			r.Log.Info("a device can't show subtitles from a file", "device", r.device.Info.Name, "reason", reason)
		case w.What != fcast.TheMedia:
			r.Log.Debug("a device couldn't do something", "device", r.device.Info.Name, "reason", reason)
		case !r.over && !r.foreign && r.loaded.ID != "":
			if r.failed = "it can't play this"; reason != "" {
				r.failed += " (" + reason + ")"
			}
			r.over = true
			r.tell()
		}
		return
	}
	if !r.playing() {
		return // or it's about what was there before
	}
	switch w := what.(type) {
	case fcast.Given:
		if w.URL == r.loaded.URL {
			r.has, r.unsure = true, false
		} else if w.URL == "" || w.URL != r.old {
			r.foreign = true
		}
	case fcast.Finished:
		if w.URL == r.loaded.URL {
			r.finish()
		}
	case fcast.Stopped:
		r.position, r.over = r.place(), true
	case fcast.Playback:
		r.follow(w, now)
	}
}

// finish notes that what was playing has come to its end. Call it with mu held.
func (r *Renderer) finish() {
	r.position = r.place()
	if r.length > 0 {
		r.position = r.length
	}
	r.over = true
	r.tell()
}

// follow takes news of how it's playing. Call it with mu held.
func (r *Renderer) follow(p fcast.Playback, now time.Time) {
	if p.Timed && p.State != fcast.Idle {
		since := now.Sub(r.at)
		if !r.started && since < startTimeout && p.Position > since+startTimeout {
			return // it's about what was there before
		}
		if now.Sub(r.sought) < settling && (p.Position-r.target).Abs() > settling+time.Second {
			p.Timed = false // it's from before
		}
	}
	at := r.place()
	switch p.State {
	case fcast.Unsaid:
	case fcast.Ended:
		r.finish()
		return
	default:
		if p.State != r.state {
			r.state, r.since = p.State, now
		}
		if p.State == fcast.Playing {
			r.started = true
			r.tell()
		}
	}
	if p.Speed > 0 {
		r.speed = p.Speed
	}
	if p.State == fcast.Idle {
		// The numbers mean nothing then.
		r.position, r.heard = at, now
		return
	}
	if p.Timed {
		at = p.Position
		if p.Duration > 0 {
			r.length = p.Duration
		}
	}
	r.position, r.heard, r.unsure = at, now, false
}

// place works out how far the device has got. Call it with mu held.
func (r *Renderer) place() time.Duration {
	at := r.position
	if r.state == fcast.Playing && !r.over {
		at += time.Duration(float64(min(time.Since(r.heard), quietFor)) * r.speed)
	}
	if r.length > 0 {
		at = min(at, r.length)
	}
	return at
}

// status works out what the device is doing with what we gave it. Call it with
// mu held.
func (r *Renderer) status() renderer.Status {
	quiet := time.Since(r.heard)
	switch {
	case r.pending:
		return renderer.Loading
	case r.over || (r.unsure && time.Since(r.asked) > quietFor):
		return renderer.Stopped
	case r.state == fcast.Idle && r.started && time.Since(r.since) > idleFor:
		return renderer.Stopped
	case r.state == fcast.Idle && !r.started && time.Since(r.at) > startWithin:
		return renderer.Stopped
	case r.state == fcast.Paused && r.started && r.length > 0 && r.place() >= r.length-time.Second && time.Since(r.since) < settling:
		return renderer.Loading // Android's call it that when they get to the end, just before they say so
	case r.state == fcast.Paused && (r.started || time.Since(r.at) > idleFor):
		return renderer.Paused
	case r.state == fcast.Playing && quiet <= quietFor+tellEvery:
		return renderer.Playing
	}
	return renderer.Loading
}

// now puts it all together.
func (r *Renderer) now() renderer.State {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := renderer.State{ID: r.loaded.ID, Status: renderer.Stopped, Volume: r.volume, Muted: r.muted}
	if s.Volume < 0 {
		s.Volume = 100 // which is what those that don't say start with
	}
	if s.ID == "" {
		return s
	}
	s.Status, s.Position, s.Duration, s.Foreign = r.status(), r.place(), r.length, r.foreign
	return s
}

// wait waits until nobody else is changing anything.
func (r *Renderer) wait(ctx context.Context) error {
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
func (r *Renderer) look() { signal(r.wake) }

// tell has Load find out how it went.
func (r *Renderer) tell() { signal(r.news) }

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// with does something on a connection.
func (r *Renderer) with(ctx context.Context, do func(context.Context, *fcast.Conn) error) error {
	if err := r.wait(ctx); err != nil {
		return err
	}
	defer r.release()
	c, leave, err := r.use(ctx)
	if err != nil {
		return err
	}
	defer leave()
	defer r.look()
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	return do(ctx, c)
}

// Load gives the device something to play, which it starts at once.
func (r *Renderer) Load(ctx context.Context, item renderer.Playable) error {
	return r.with(ctx, func(ctx context.Context, c *fcast.Conn) error {
		r.mu.Lock()
		r.old, r.loaded, r.pending = r.loaded.URL, item, true
		r.has, r.unsure, r.foreign, r.over, r.started, r.failed = false, false, false, false, false, ""
		r.state, r.position, r.speed = fcast.Unsaid, 0, 1
		r.length = max(0, item.Duration-item.Start) // until it says so itself
		r.at, r.since, r.heard, r.sought = time.Now(), time.Now(), time.Now(), time.Time{}
		volume := r.volume
		if r.muted {
			volume = 0
		}
		if volume >= 0 {
			r.settled = time.Now().Add(settling) // some are loud for a moment
		}
		select {
		case <-r.news:
		default:
		}
		r.mu.Unlock()
		r.look()

		err := c.Load(ctx, describe(item, volume, r.profile()))
		r.mu.Lock()
		r.pending, r.at, r.heard = false, time.Now(), time.Now()
		if err != nil {
			r.over = true
		}
		can := r.media
		r.mu.Unlock()
		if err != nil {
			return err
		}
		if address := subtitles(item, can); address != "" {
			if err := c.AddSubtitles(ctx, address, item.Language); err != nil {
				return err
			}
		}
		return r.starts(ctx, c)
	})
}

// starts waits for something to play, or to fail. It isn't an error if it takes
// long.
func (r *Renderer) starts(ctx context.Context, c *fcast.Conn) error {
	timer := time.NewTimer(startTimeout)
	defer timer.Stop()
	for {
		r.mu.Lock()
		started, failed := r.started, r.failed
		r.mu.Unlock()
		switch {
		case failed != "":
			return &renderer.RefusedError{Reason: failed}
		case started:
			return nil
		}
		select {
		case <-r.news:
		case <-timer.C:
			return nil
		case <-c.Done():
			return c.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// describe says what an item is in FCast's terms.
func describe(item renderer.Playable, volume int, profile *device.Profile) fcast.Item {
	i := fcast.Item{
		Type: profile.MIMEType(mimeType(item)), URL: item.URL, Title: short(item.Title), Picture: item.Picture, Audio: item.Kind == media.Audio,
		// Some go to full volume if they aren't told.
		Volume: float64(volume) / 100,
	}
	if i.Audio {
		i.Artist, i.Album = short(item.Artist), short(item.Album)
	}
	if item.Plan != nil {
		i.Type = media.PlaylistType
		// Some play a list that's still growing as if it were live television,
		// from its end, and take 0 as if nothing was said.
		i.Start = time.Millisecond
	}
	return i
}

// mimeType returns what receivers go by. They know MP4 by that name only, and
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

var errNothing = &renderer.RefusedError{Reason: "it has nothing to play"}

// control does something about what's playing, unless it's no longer ours.
// changed notes what comes of it, with mu held.
func (r *Renderer) control(ctx context.Context, do func(context.Context, *fcast.Conn, renderer.Status) error, changed func()) error {
	return r.with(ctx, func(ctx context.Context, c *fcast.Conn) error {
		r.mu.Lock()
		status, ours := r.status(), r.playing()
		r.mu.Unlock()
		if !ours || status == renderer.Stopped {
			return errNothing
		}
		if err := do(ctx, c, status); err != nil {
			return err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if changed != nil && r.playing() {
			changed()
		}
		return nil
	})
}

// Play resumes. What's new starts by itself.
func (r *Renderer) Play(ctx context.Context) error {
	return r.control(ctx, func(ctx context.Context, c *fcast.Conn, status renderer.Status) error {
		if status != renderer.Paused {
			return nil
		}
		return c.Resume(ctx)
	}, func() { r.heard = time.Now() })
}

// Pause pauses.
func (r *Renderer) Pause(ctx context.Context) error {
	return r.control(ctx, func(ctx context.Context, c *fcast.Conn, _ renderer.Status) error { return c.Pause(ctx) }, nil)
}

// Seek moves to another part of what's playing.
func (r *Renderer) Seek(ctx context.Context, to time.Duration) error {
	to = max(0, to)
	return r.control(ctx, func(ctx context.Context, c *fcast.Conn, _ renderer.Status) error { return c.Seek(ctx, to) }, func() {
		// A paused one may not say that it has moved.
		r.position, r.heard, r.sought, r.target = to, time.Now(), time.Now(), to
	})
}

// Stop has the device go back to what it shows when nobody uses it. It leaves
// what others gave it alone.
func (r *Renderer) Stop(ctx context.Context) error {
	err := r.control(ctx, func(ctx context.Context, c *fcast.Conn, _ renderer.Status) error { return c.Stop(ctx) }, func() {
		r.position, r.over = r.place(), true // it only tells others
	})
	if err == errNothing {
		return nil
	}
	return err
}

// SetVolume changes the volume.
func (r *Renderer) SetVolume(ctx context.Context, level int) error {
	level = min(max(level, 0), 100)
	return r.setVolume(ctx, level, func() { r.volume, r.muted = level, false })
}

// SetMute turns the sound off, or on again.
func (r *Renderer) SetMute(ctx context.Context, muted bool) error {
	r.mu.Lock()
	level := r.volume
	r.mu.Unlock()
	if level < 0 {
		level = 100
	}
	to := level
	if muted {
		to = 0
	}
	return r.setVolume(ctx, to, func() { r.volume, r.muted = level, muted })
}

func (r *Renderer) setVolume(ctx context.Context, level int, changed func()) error {
	return r.with(ctx, func(ctx context.Context, c *fcast.Conn) error {
		if err := c.SetVolume(ctx, float64(level)/100); err != nil {
			return err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.settled = time.Now().Add(settling)
		changed()
		return nil
	})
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
	for {
		done, err := r.again(ctx)
		if err == nil {
			leave()
			leave = done
		}
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			failing = time.Time{}
			offer(out, r.now())
		case failing.IsZero():
			failing = time.Now()
			r.Log.Debug("a device didn't say how it is", "device", r.device.Info.Name, "error", err)
		case time.Since(failing) > lostAfter:
			r.Log.Info("lost touch with a device", "device", r.device.Info.Name, "error", err)
			return
		}
		if !pause(ctx, soonest, nil) || !pause(ctx, tellEvery-soonest, r.wake) {
			return
		}
	}
}

// again sees to it that there's a connection, and that the news on it isn't too
// old. It returns a function to call when it's no longer needed.
func (r *Renderer) again(ctx context.Context) (func(), error) {
	r.mu.Lock()
	if c := r.conn; c != nil && c.Err() == nil && !r.stale() {
		r.users++
		r.mu.Unlock()
		return r.leave, nil // without waiting for a turn, as something can take long to load
	}
	r.mu.Unlock()
	if err := r.wait(ctx); err != nil {
		return nil, err
	}
	defer r.release()
	r.mu.Lock()
	if c := r.conn; c != nil && r.stale() {
		r.mu.Unlock()
		c.Close() // so that there's a new one
	} else {
		r.mu.Unlock()
	}
	_, leave, err := r.use(ctx)
	return leave, err
}

// stale reports whether it's time to ask how things are. Call it with mu held.
func (r *Renderer) stale() bool {
	if !r.playing() || !r.started || r.unsure {
		return false
	}
	quiet, asked := time.Since(r.heard), time.Since(r.asked)
	switch r.state {
	case fcast.Playing:
		return quiet > quietFor && asked > askAgain
	case fcast.Paused:
		return r.key() == "" && quiet > askAgainPaused && asked > askAgainPaused
	}
	return false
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

func percent(level float64) int { return int(math.Round(min(max(level, 0), 1) * 100)) }

// plain returns a short text that's fit to show, or "". If it could repeat an
// address that it was given, that has a secret in it.
func plain(text string) string {
	if len(text) > 100 || strings.ContainsFunc(text, func(r rune) bool { return r == '/' || !unicode.IsPrint(r) }) {
		return ""
	}
	return text
}

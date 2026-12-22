package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const (
	saveEvery = 10 * time.Second

	// A device can say it has stopped for a moment before it starts.
	startGrace = 10 * time.Second
	// slowStart is when to tell the user that nothing is happening.
	slowStart = 30 * time.Second
	idleAfter = 10 * time.Minute

	// The end is hard to tell from someone pressing stop. The last position
	// that a device gave can be a while ago, and some leave out the credits.
	endMargin = 10 * time.Second

	seekAgainAfter = 2 * time.Second
	seekTries      = 5
	// seekSettles is how long a device may claim to have stopped while it moves.
	seekSettles = 5 * time.Second

	maxSkips = 10 // over things that the device can't play

	// tokenSlack is how much longer than the item its address lasts, for a
	// session that ends without the device noticing.
	tokenSlack = time.Hour

	convertTime  = 30 * time.Second // for the first few seconds of something
	subtitleTime = 3 * time.Second  // for text that has to be taken out of a film
	goodbyeTime  = 10 * time.Second // for the last things to do
	shutdownTime = 3 * time.Second
	// drift is how far the position can be from where it was expected before
	// anyone is told.
	drift = 2 * time.Second
)

// cast is one session. Everything happens in run, but for reading.
type cast struct {
	m        *Manager
	r        renderer.Renderer
	caps     playback.Capabilities
	ctx      context.Context
	cancel   context.CancelCauseFunc
	commands chan command
	done     chan struct{}

	mu      sync.Mutex
	session Session
	token   string
	sent    mediaserver.Cast // what the token is for

	// The rest is only for run.
	told   Session // what others were last told
	loaded loaded
	skips  int // since anything last played
	// subtitle is what someone chose for this item, as in Request, and choice
	// is what to look for in others.
	subtitle string
	choice   media.SubtitleChoice
	// sound and language are the same for the sound track.
	sound, language string

	saved time.Time
	quiet time.Time // since when it hasn't been playing or paused
}

// loaded is about what the device has now.
type loaded struct {
	id     string
	at     time.Time
	auto   bool // nobody asked for this one in particular
	played bool // it has been playing
	paused bool
	given  bool // it couldn't be played, and we've given up
	notice bool // the problem is about something else, so playing doesn't solve it

	converted bool          // it's made while it plays
	prepared  bool          // it's a copy that was made beforehand
	start     time.Duration // the place in the item where what the device has starts
	tried     tried         // what it wouldn't play
	plan      playback.Decision
	again     bool // it has to be loaded again before it goes on, at seek.to

	position time.Duration // the last that the device gave while playing
	when     time.Time     // it did; zero if it isn't moving
	seek     *seek         // nil if it's where it should be
}

// seek is a change of position that hasn't happened yet.
type seek struct {
	to, from time.Duration
	tries    int
	tried    time.Time
	accepted bool
}

func (c *cast) id() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session.ID
}

func (c *cast) snapshot() Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// file returns what a token is for, if the device has it now.
func (c *cast) file(token string) (mediaserver.Cast, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent, c.token != "" && c.token == token
}

func (c *cast) change(f func(*Session)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(&c.session)
	c.session.Revision++
}

func (c *cast) track() track {
	s := c.snapshot()
	return track{s.Item, s.Queue}
}

// explain says which device an error is about, if it's about one.
func (c *cast) explain(err error) error {
	switch cause := context.Cause(c.ctx); {
	case err == nil:
		return nil
	case errors.Is(cause, ErrReplaced):
		return ErrReplaced
	case cause != nil:
		return ErrNotFound
	case errors.Is(err, ErrNoNeighbour), errors.Is(err, store.ErrNotFound), errors.Is(err, ErrList), errors.Is(err, ErrNoSubtitle), errors.Is(err, ErrNoSound),
		errors.Is(err, transcode.ErrBusy), errors.Is(err, transcode.ErrStopped), errors.Is(err, transcode.ErrStopping), errors.Is(err, stream.ErrGone):
		return err
	}
	if _, ok := errors.AsType[*UnsupportedError](err); ok {
		return err
	}
	if _, ok := errors.AsType[*DeviceError](err); ok {
		return err
	}
	return &DeviceError{c.snapshot().Renderer.Name, err}
}

// run plays until the session ends. begun gets the result of starting.
func (c *cast) run(before *cast, first track, at time.Duration, begun chan<- error) {
	defer close(c.done)
	defer c.cancel(nil)
	if before != nil {
		before.cancel(ErrReplaced)
		<-before.done
	}
	states, err := c.r.Watch(c.ctx)
	if err == nil {
		c.quiet = time.Now()
		err = c.load(first, at, false)
	}
	if err != nil {
		err = c.explain(err)
		c.finish(failed)
		begun <- err
		return
	}
	c.look()
	begun <- nil
	c.m.Log.Info("playing on a device", "device", c.snapshot().Renderer.Name, "item", first.item.ID)
	c.finish(c.loop(states))
}

func (c *cast) loop(states <-chan renderer.State) Reason {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var reason Reason
		select {
		case <-c.ctx.Done():
			switch cause := context.Cause(c.ctx); {
			case errors.Is(cause, errStop):
				return Stopped
			case errors.Is(cause, ErrReplaced):
				return Replaced
			}
			return shutdown
		case q := <-c.commands:
			q.result <- q.do(c)
		case s, ok := <-states:
			if !ok {
				if c.ctx.Err() != nil {
					continue
				}
				return Lost
			}
			reason = c.observe(s)
		case <-ticker.C:
			reason = c.tick()
		}
		if reason != "" {
			return reason
		}
		c.tell()
	}
}

// tell says that something has changed, if it's something that others can't
// work out.
func (c *cast) tell() {
	now := c.snapshot()
	was, position := c.told, c.told.Now()
	was.Position, was.At, was.Revision = now.Position, now.At, now.Revision
	if was == now && (position-now.Now()).Abs() <= drift {
		return
	}
	c.told = now
	if c.m.Changed != nil {
		c.m.Changed()
	}
}

// load gives the device something to play. If the device can't play it, nothing
// changes.
func (c *cast) load(t track, at time.Duration, auto bool) error {
	return c.loadAs(t, at, auto, tried{})
}

// loadAs is load for something that the device may already have failed to play.
func (c *cast) loadAs(t track, at time.Duration, auto bool, already tried) error {
	want := c.wish(t.item.ID, already)
	send, err := c.m.playable(c.ctx, t.item, c.caps, want)
	if err != nil {
		return err
	}
	f, info, plan := send.file, send.info, send.plan
	lib, err := c.m.Store.Library(c.ctx, f.LibraryID)
	if err != nil {
		return err
	}
	if track := plan.Subtitle; track != nil && !c.readable(subtitle.Film{Root: lib.Root, Path: f.Path, Info: info}, track) {
		// The film matters more.
		want.subtitle = media.NoSubtitles
		if send, err = c.m.playable(c.ctx, t.item, c.caps, want); err != nil {
			return err
		}
		f, info, plan = send.file, send.info, send.plan
		plan.Subtitle = &playback.Subtitle{Track: track.Track, How: playback.Hidden, Reason: "these subtitles can't be read"}
	}
	if t.item.Duration > 0 && at >= t.item.Duration {
		at = 0
	}
	sent := mediaserver.Cast{ID: c.id(), Device: c.snapshot().Renderer.Name, Item: t.item, Library: lib, File: f, Info: info, Subtitle: plan.Beside(), Profile: c.m.Devices.Renderer(c.r.Info()).Profile}
	name, size, details := f.Path, f.Size, info
	switch plan.Method {
	case playback.Direct:
	case playback.Prepared:
		sent.Copy = f.Copy
		name, size, details = f.Copy.Name, f.Copy.Size, f.Copy.Info
	default:
		sent.Plan, sent.Start = &plan, at
		// Start now, so that the device doesn't have to wait. From here on it
		// can't go on with what it had, if that was converted as well.
		ctx, cancel := context.WithTimeout(c.ctx, convertTime)
		sent.Job, sent.Start, err = c.m.Convert(ctx, sent.Request())
		cancel()
		if err != nil {
			err = explainConversion(t.item.Title, plan, err)
			if c.loaded.converted {
				c.giveUp(err.Error())
			}
			return err
		}
		at = sent.Start
		if c.m.Missed != nil {
			c.m.Missed(c.ctx, f, send.what, c.caps, send.prefs)
		}
	}
	token := c.m.Signer.Sign(t.item.ID, time.Now().Add(t.item.Duration+tokenSlack))
	folder, err := c.m.Address(c.r.Info().Addr, token)
	if err != nil {
		return err
	}
	file, picture, text, webVTT, language := folder+sent.Name(), folder+mediaserver.CastPicture, "", "", ""
	if s := sent.Subtitle; s != nil {
		text, webVTT, language = folder+mediaserver.CastSubtitles, folder+mediaserver.CastWebVTT, media.Language(s.Language)
	}
	if _, cover := info.CoverStream(); t.item.Kind != media.Video && !cover && f.Sidecar == "" && f.Picture == "" && f.Online == "" {
		picture = ""
	}
	c.save()

	if c.loaded.converted && sent.Plan == nil {
		c.m.Release(sent.Owner())
	}

	c.loaded = loaded{id: rand.Text(), at: time.Now(), auto: auto, converted: sent.Plan != nil, prepared: sent.Copy != nil, start: sent.Start, tried: already, plan: plan}
	if at > 0 && sent.Plan == nil {
		c.loaded.seek = &seek{to: at}
	}
	if t.item.ID != c.snapshot().Item.ID {
		c.subtitle, c.sound = "", ""
	}
	c.change(func(s *Session) {
		c.token, c.sent = token, sent
		s.describe(plan)
		s.Item, s.Queue, s.Previous, s.Next = t.item, t.place, false, false
		s.Status, s.Position, s.At, s.Duration, s.Problem = renderer.Loading, at, time.Now(), t.item.Duration, ""
	})
	c.tell()

	err = c.r.Load(c.ctx, renderer.Playable{
		ID: c.loaded.id, URL: file, Picture: picture, Kind: t.item.Kind, Name: name, Size: size, Info: details, Prepared: sent.Copy != nil, Duration: t.item.Duration,
		Title: t.item.Title, Artist: t.item.Artist, AlbumArtist: t.item.AlbumArtist, Album: t.item.Album, Track: t.item.Track,
		Plan: sent.Plan, Start: sent.Start, Subtitles: text, WebVTT: webVTT, Language: language,
	})
	if err == nil {
		err = c.r.Play(c.ctx)
	}
	if err != nil {
		if renderer.Refused(err) && c.canTryAgain() {
			c.m.Log.Info("a device refused something, so trying another way", "device", sent.Device, "item", t.item.ID, "error", err)
			if c.loadAs(t, at, auto, c.triedThis()) == nil {
				return nil
			}
		}
		c.giveUp(c.explain(err).Error())
		return err
	}
	c.loaded.at = time.Now()
	return nil
}

// describe puts what's sent in words.
func (s *Session) describe(plan playback.Decision) {
	s.Method, s.Reasons, s.Subtitle = plan.Method, strings.Join(plan.Reasons, "\n"), Subtitle{}
	s.Sound, s.SoundReason = "", plan.SoundReason
	if plan.Sound != nil {
		s.Sound = plan.Sound.SoundID()
	}
	if t := plan.Subtitle; t != nil {
		s.Subtitle = Subtitle{t.Track.ID, t.How, t.Reason, t.Unsure}
	}
}

// wish returns how to play an item.
func (c *cast) wish(item int64, already tried) wish {
	s := c.snapshot()
	quality, _ := playback.QualityNamed(s.Quality)
	w := wish{outputs: c.m.outputs(c.r), quality: quality, tried: already, choice: c.choice, language: c.language, draw: s.DrawSubtitles}
	if s.Item.ID == item {
		w.subtitle, w.sound = c.subtitle, c.sound
	}
	return w
}

// readable reports whether subtitles are text that can be read, or something
// else. What has to be taken out of a film gets a head start here. If that takes
// long, the device waits for the rest.
func (c *cast) readable(f subtitle.Film, s *playback.Subtitle) bool {
	if c.m.ReadSubtitles == nil || !s.Track.Text() || s.How == playback.Hidden {
		return true
	}
	ctx, cancel := context.WithTimeout(c.ctx, subtitleTime)
	defer cancel()
	err := c.m.ReadSubtitles(ctx, f, s.Track)
	if err == nil || ctx.Err() != nil {
		return true
	}
	c.m.Log.Warn("can't read subtitles", "path", f.Path, "track", s.Track.ID, "error", err)
	return false
}

// explainConversion says why something can't be converted.
func explainConversion(title string, plan playback.Decision, err error) error {
	if _, ok := errors.AsType[*transcode.FailedError](err); ok {
		return &UnsupportedError{title, []string{"it has to be converted, and that failed"}}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if s := plan.Drawn(); s != nil && s.Text() && !s.Beside() {
			return &UnsupportedError{title, []string{"its subtitles are still being read, so try again in a few minutes"}}
		}
		return &UnsupportedError{title, []string{"it has to be converted, and that takes too long"}}
	}
	return err
}

// canTryAgain reports whether there's another way to send what the device has
// failed to play.
func (c *cast) canTryAgain() bool {
	c.mu.Lock()
	hasCopy := c.sent.File.Copy != nil
	c.mu.Unlock()
	return !c.loaded.converted && c.triedThis() != c.loaded.tried && (hasCopy || len(c.m.outputs(c.r)) > 0)
}

// triedThis returns what the device has failed to play, now that what it has
// doesn't work either.
func (c *cast) triedThis() tried {
	all := c.loaded.tried
	if c.loaded.prepared {
		all.copy = true
	} else if !c.loaded.converted {
		all.original = true
	}
	return all
}

// reload loads the same item again, to go on from somewhere else or in another
// way.
func (c *cast) reload(at time.Duration, already tried) error {
	err := c.loadAs(c.track(), at, c.loaded.auto, already)
	c.look()
	return err
}

// setDevice takes what users have chosen for the device.
func (c *cast) setDevice(d store.Device) error {
	if s := c.snapshot(); s.Quality == d.Quality && s.DrawSubtitles == d.DrawSubtitles {
		return nil
	}
	return c.adjust(func(s *Session) { s.Quality, s.DrawSubtitles = d.Quality, d.DrawSubtitles })
}

// setSubtitle changes the subtitles, now and for what follows.
func (c *cast) setSubtitle(track string) error {
	f, info, err := c.m.Store.ItemFile(c.ctx, c.snapshot().Item.ID)
	if err != nil {
		return err
	}
	choice, err := choose(f, info, track, c.choice)
	if err != nil {
		return err
	}
	c.subtitle, c.choice = track, choice
	return c.adjust(func(*Session) {})
}

// setSound changes the sound track, now and for what follows.
func (c *cast) setSound(track string) error {
	_, info, err := c.m.Store.ItemFile(c.ctx, c.snapshot().Item.ID)
	if err != nil {
		return err
	}
	language, err := chooseSound(info, track, c.language)
	if err != nil {
		return err
	}
	c.sound, c.language = track, language
	return c.adjust(func(*Session) {})
}

// adjust changes how things are sent. The item is only loaded again if that
// makes a difference to it.
func (c *cast) adjust(change func(*Session)) error {
	was := c.snapshot()
	c.change(change)
	if c.loaded.given {
		return nil
	}
	send, err := c.m.playable(c.ctx, was.Item, c.caps, c.wish(was.Item.ID, c.loaded.tried))
	if err != nil {
		return err
	}
	plan := send.plan
	switch {
	case sameResult(c.loaded.plan, plan):
		c.loaded.again = c.loaded.again && c.loaded.converted
		c.change(func(s *Session) { s.describe(plan) })
		return nil
	case was.Status == renderer.Paused:
		c.loaded.seek, c.loaded.again = &seek{to: was.Now()}, true
		c.change(func(s *Session) { s.describe(plan) })
		return nil
	}
	return c.reload(was.Now(), c.loaded.tried)
}

// sameResult reports whether two decisions lead to the same, whatever the
// reasons.
func sameResult(a, b playback.Decision) bool {
	bare := func(d playback.Decision) playback.Decision {
		d.Reasons, d.SoundReason = nil, ""
		if d.Subtitle != nil {
			d.Subtitle = &playback.Subtitle{Track: d.Subtitle.Track, How: d.Subtitle.How}
			if d.Subtitle.How == playback.Hidden {
				d.Subtitle = nil
			}
		}
		return d
	}
	return reflect.DeepEqual(bare(a), bare(b))
}

// look finds out what comes before and after.
func (c *cast) look() {
	from, user := c.track(), c.snapshot().UserID
	_, previous, err := neighbour(c.ctx, c.m.Store, user, from, -1)
	_, next, err2 := neighbour(c.ctx, c.m.Store, user, from, 1)
	if err := errors.Join(err, err2); err != nil && c.ctx.Err() == nil {
		c.m.Log.Warn("can't tell what comes next", "error", err)
	}
	c.change(func(s *Session) { s.Previous, s.Next = previous, next })
}

// giveUp stays with something that can't be played, saying why.
func (c *cast) giveUp(problem string) {
	c.loaded.given = true
	c.loaded.when = time.Time{}
	c.change(func(s *Session) { s.Status, s.Problem = renderer.Stopped, problem })
}

// skip plays whatever comes next, or before, that the device can play. If
// auto is set, that's because something has ended.
func (c *cast) skip(step int, auto bool) error {
	from, user := c.track(), c.snapshot().UserID
	var problem error
	for {
		t, ok, err := neighbour(c.ctx, c.m.Store, user, from, step)
		if err != nil {
			return err
		}
		if !ok || c.skips >= maxSkips || (auto && !follows(from, t)) {
			if !auto {
				c.skips = 0
			}
			if problem != nil {
				return problem
			}
			return ErrNoNeighbour
		}
		at, err := c.m.resume(c.ctx, c.snapshot().UserID, t.item)
		if err != nil {
			return err
		}
		err = c.load(t, at, auto)
		if err == nil {
			c.look()
			if problem != nil {
				c.loaded.notice = true
				c.change(func(s *Session) { s.Problem = "Skipped: " + problem.Error() })
			}
			return nil
		}
		_, unsupported := errors.AsType[*UnsupportedError](err)
		if !unsupported && !errors.Is(err, store.ErrNotFound) && !(auto && renderer.Refused(err)) {
			c.look()
			return err
		}
		c.m.Log.Info("skipping something that a device can't play", "item", t.item.ID, "error", err)
		c.skips++
		from, problem = t, err
	}
}

// follows reports whether one thing should lead to another by itself. Albums,
// series, playlists and anything shuffled carry on, but one film doesn't lead
// to another.
func follows(a, b track) bool {
	return a.item.Kind == media.Audio || chosen(a.place.List) || (a.item.Series != "" && a.item.Series == b.item.Series)
}

func (c *cast) play() error {
	if c.loaded.given {
		c.skips = 0
		err := c.load(c.track(), c.snapshot().Position, false)
		c.look()
		return err
	}
	if c.loaded.again {
		return c.reload(c.loaded.seek.to, c.loaded.tried)
	}
	return c.r.Play(c.ctx)
}

func (c *cast) seekTo(to time.Duration) error {
	s := c.snapshot()
	if s.Duration > 0 {
		to = min(to, s.Duration-time.Second)
	}
	to = max(to, 0)
	c.change(func(s *Session) { s.Position, s.At = to, time.Now() })
	if c.loaded.given {
		return nil // it's where to try again from
	}
	c.change(func(s *Session) { s.Problem = "" })
	if c.loaded.converted && s.Status != renderer.Paused {
		// Few devices can move around in something that has no size, so give
		// it another that starts there.
		return c.reload(to, c.loaded.tried)
	}
	c.loaded.seek, c.loaded.again = &seek{to: to}, c.loaded.again || c.loaded.converted
	if s.Status == renderer.Playing {
		c.trySeek(s.Now())
	}
	return nil
}

// trySeek carries out a change of position. Devices may refuse until they've
// been playing for a while, or say that they've done it when they haven't. So
// this is called with each new position until it's right.
func (c *cast) trySeek(position time.Duration) {
	k := c.loaded.seek
	if k == nil {
		return
	}
	since := time.Since(k.tried)
	if k.accepted {
		// Players go to the nearest place that they can start from.
		early := min(12*time.Second, (k.to-k.from).Abs()/2)
		if position >= k.to-early && position <= k.to+since+5*time.Second {
			c.loaded.seek = nil
			return
		}
	}
	if k.tries > 0 && since < seekAgainAfter {
		return
	}
	if k.tries >= seekTries {
		c.loaded.seek = nil
		c.change(func(s *Session) { s.Problem = s.Renderer.Name + " won't move to another part of this." })
		return
	}
	k.tries++
	err := c.r.Seek(c.ctx, k.to)
	k.tried, k.from, k.accepted = time.Now(), position, err == nil
	if err != nil {
		c.m.Log.Debug("a device won't seek yet", "device", c.snapshot().Renderer.Name, "error", err)
	}
}

// observe takes news of the device. It returns a reason if that's the end.
func (c *cast) observe(s renderer.State) Reason {
	c.change(func(now *Session) { now.Volume, now.Muted = s.Volume, s.Muted })
	l := &c.loaded
	if s.ID != l.id {
		return "" // from before
	}
	if s.Foreign {
		return TakenOver
	}
	// It only knows about what it was given, which may start further on.
	s.Position += l.start
	if s.Duration > 0 {
		s.Duration += l.start
	}
	now := time.Now()
	if s.Status == renderer.Stopped {
		return c.stopped(now, s.Duration)
	}
	if s.Status == renderer.Playing && l.again {
		// Someone pressed play on the device itself.
		if err := c.reload(l.seek.to, l.tried); err != nil {
			c.m.Log.Info("can't go on with something", "error", err)
			c.giveUp(c.explain(err).Error())
		}
		return ""
	}
	if l.given && s.Status == renderer.Loading {
		return "" // it hasn't noticed that we've given up
	}
	was := c.snapshot()
	switch s.Status {
	case renderer.Playing:
		if !l.played || l.given {
			l.played, l.given, c.skips = true, false, 0
			c.saved = now
			if was.Problem != "" && !l.notice {
				c.change(func(s *Session) { s.Problem = "" })
			}
		}
		l.paused, l.position, l.when = false, s.Position, now
		c.trySeek(s.Position)
	case renderer.Paused:
		l.played, l.paused, l.position, l.when = true, true, s.Position, time.Time{}
	case renderer.Loading:
		l.position, l.when = c.reached(now), time.Time{}
	}
	position := l.position
	if l.seek != nil {
		position = l.seek.to // it isn't there yet, but it will be
	}
	c.change(func(n *Session) {
		n.Status, n.Position, n.At = s.Status, position, now
		if n.Item.Duration == 0 && s.Duration > 0 {
			n.Duration = s.Duration
		}
	})
	if s.Status == renderer.Paused && was.Status != renderer.Paused {
		c.save()
	}
	return ""
}

// reached returns how far the device has really got.
func (c *cast) reached(now time.Time) time.Duration {
	if c.loaded.when.IsZero() {
		return c.loaded.position
	}
	return c.loaded.position + now.Sub(c.loaded.when)
}

// stopped works out why the device has stopped.
func (c *cast) stopped(now time.Time, length time.Duration) Reason {
	l := &c.loaded
	if l.given {
		return ""
	}
	if s := c.snapshot(); s.Item.Duration > 0 {
		length = s.Item.Duration
	}
	if l.seek != nil && now.Sub(l.seek.tried) < seekSettles {
		return ""
	}
	reached := c.reached(now)
	if !l.played {
		waited := now.Sub(l.at)
		if length > 0 && length < startGrace && waited > length {
			reached = length // too short for us to have seen it playing
		} else if waited < startGrace {
			return ""
		} else {
			return c.unplayable()
		}
	}
	margin := min(endMargin, length/3)
	if l.paused || length <= 0 || reached < length-margin {
		return Stopped // by someone at the device
	}
	c.keep(length)
	l.played = false
	err := c.skip(1, true)
	switch {
	case err == nil:
		return ""
	case c.ctx.Err() != nil:
		return "" // loop will see why
	case errors.Is(err, ErrNoNeighbour):
	default:
		c.m.Log.Info("couldn't carry on to the next item", "error", err)
	}
	return Finished
}

// unplayable deals with something that the device accepted but didn't play.
func (c *cast) unplayable() Reason {
	s := c.snapshot()
	c.m.Log.Info("a device stopped without playing something", "device", s.Renderer.Name, "item", s.Item.ID)
	if c.canTryAgain() && c.reload(s.Position, c.triedThis()) == nil {
		return ""
	}
	if c.loaded.auto {
		c.skips++
		if c.skip(1, true) == nil {
			return ""
		}
		return Finished
	}
	c.giveUp(fmt.Sprintf("%s couldn't play this.", s.Renderer.Name))
	return ""
}

// tick does what depends only on the time.
func (c *cast) tick() Reason {
	now := time.Now()
	s := c.snapshot()
	if s.Status == renderer.Playing || s.Status == renderer.Paused {
		c.quiet = now
	}
	if now.Sub(c.quiet) >= idleAfter {
		return Idle
	}
	if s.Status == renderer.Loading && !c.loaded.played && s.Problem == "" && now.Sub(c.loaded.at) >= slowStart {
		c.change(func(s *Session) { s.Problem = s.Renderer.Name + " is taking a long time to start." })
	}
	if s.Status == renderer.Playing && now.Sub(c.saved) >= saveEvery {
		c.save()
	}
	return ""
}

// save keeps the user's progress, unless the device isn't where it should be.
func (c *cast) save() {
	if c.loaded.played && c.loaded.seek == nil {
		c.keep(c.reached(time.Now()))
	}
}

func (c *cast) keep(position time.Duration) {
	s := c.snapshot()
	c.saved = time.Now()
	if !resumes(s.Item) {
		return
	}
	// It matters most when we're stopping.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), shutdownTime)
	defer cancel()
	all, err := c.m.Store.Progress(ctx, s.UserID, []int64{s.Item.ID})
	p := all[s.Item.ID].At(position, s.Duration)
	if err == nil {
		err = c.m.Store.SetProgress(ctx, s.UserID, s.Item.ID, p)
	}
	switch {
	case errors.Is(err, store.ErrNotFound): // the item or the user has been removed
	case err != nil:
		c.m.Log.Error("can't save how far a user got", "error", err)
	case c.m.Progress != nil:
		c.m.Progress(s.UserID, s.Item.ID, p)
	}
}

// finish tidies up after the session.
func (c *cast) finish(why Reason) {
	limit := goodbyeTime
	if why == shutdown {
		limit = shutdownTime
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), limit)
	defer cancel()
	c.save()
	last := c.snapshot()
	last.Position, last.At, last.Status = last.Now(), time.Now(), renderer.Stopped
	c.change(func(s *Session) { *s = last })
	last = c.snapshot()
	// Leave the device alone if someone else is using it, or it has stopped by
	// itself.
	cause := context.Cause(c.ctx)
	if why == Idle || (cause != nil && !errors.Is(cause, ErrReplaced)) {
		if err := c.r.Stop(ctx); err != nil {
			c.m.Log.Debug("a device didn't stop", "device", last.Renderer.Name, "error", err)
		}
	}
	if c.m.Release != nil {
		c.m.Release(mediaserver.Cast{ID: last.ID}.Owner())
	}
	c.m.mu.Lock()
	if c.m.casts[last.Renderer.ID] == c {
		delete(c.m.casts, last.Renderer.ID)
	}
	c.m.mu.Unlock()
	if why != failed {
		c.m.Log.Info("no longer playing on a device", "device", last.Renderer.Name, "reason", why)
		if c.m.Ended != nil {
			c.m.Ended(last, why)
		}
	}
	if c.m.Changed != nil {
		c.m.Changed()
	}
}

// Package session plays things on renderers on behalf of users. The server
// owns each session, so it carries on when every browser is closed.
package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// Session is something being played on a renderer, as it was at one moment.
type Session struct {
	ID       string
	UserID   int64 // who started it, and whose progress is saved
	UserName string
	Renderer renderer.Info
	Started  time.Time

	Item           store.Item
	Queue          Place
	Previous, Next bool // whether there's anything there

	Status   renderer.Status
	Position time.Duration // at At; see Now
	At       time.Time
	Duration time.Duration // 0 if it isn't known
	Volume   int           // percent, or -1 if it can't be changed
	Muted    bool
	// Quality is the most to send to the device, as chosen by a user, or "".
	Quality string
	// Method is how the item is sent. Reasons say why it isn't sent as it is,
	// one on each line.
	Method  playback.Method
	Reasons string
	// Sound is the ID of the track that's heard, or "" if there's no sound. If
	// it isn't the one that someone chose, SoundReason says why.
	Sound, SoundReason string
	// Subtitle is the track that's shown, and is empty if there's none.
	Subtitle Subtitle
	// DrawSubtitles means that a user chose to have them drawn onto the
	// picture for this device, as it doesn't show them itself.
	DrawSubtitles bool
	// Problem says, to a person, what went wrong last, or is "".
	Problem string
	// Revision goes up with every change, to tell which of two is newer.
	Revision int
}

// Subtitle says how a track of subtitles is shown.
type Subtitle struct {
	ID     string // as in media.Subtitle
	How    playback.SubtitleMethod
	Reason string // see playback.Subtitle
	Unsure bool   // it's up to the device, which doesn't say if it shows them
}

// Now returns the position now.
func (s Session) Now() time.Duration {
	if s.Status != renderer.Playing {
		return s.Position
	}
	p := s.Position + time.Since(s.At)
	if s.Duration > 0 {
		p = min(p, s.Duration)
	}
	return p
}

// Reason is why a session ended.
type Reason string

const (
	Stopped   Reason = "stopped"    // by someone, here or at the device
	Finished  Reason = "finished"   // there's nothing left to play
	TakenOver Reason = "taken_over" // another app is using the device
	Lost      Reason = "lost"       // the device can't be reached
	Replaced  Reason = "replaced"   // by another session on the same device
	Idle      Reason = "idle"       // it couldn't play, and nobody did anything about it
	shutdown  Reason = "shutdown"
	failed    Reason = "failed" // it never started
)

var (
	ErrNoRenderer  = errors.New("that device isn't there any more")
	ErrNotFound    = errors.New("that session has ended")
	ErrNoNeighbour = errors.New("there's nothing more to play")
	ErrBlocked     = errors.New("that device is blocked")
	ErrStopping    = errors.New("the server is starting or stopping")
	ErrPhoto       = errors.New("photos can't be played on a device yet")
	ErrNoSubtitle  = errors.New("those subtitles aren't there any more")
	ErrNoSound     = errors.New("that sound track isn't there any more")
	ErrReplaced    = errors.New("something else was started on that device")
	errStop        = errors.New("stopped")
)

// UnsupportedError means that a device can't play something.
type UnsupportedError struct {
	Title   string
	Reasons []string // for people
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("“%s” can't be played on this device: %s", e.Title, strings.Join(e.Reasons, "; "))
}

// DeviceError means that a device didn't do as it was told.
type DeviceError struct {
	Name string // of the device
	Err  error
}

func (e *DeviceError) Unwrap() error { return e.Err }

func (e *DeviceError) Error() string {
	if renderer.Refused(e.Err) {
		return fmt.Sprintf("%s: %v", e.Name, e.Err)
	}
	return e.Name + " isn't answering"
}

// Manager runs the sessions. There's at most one for each renderer.
type Manager struct {
	Store     *store.Store
	Renderers *renderer.Registry
	Devices   *device.Book
	Signer    *auth.Signer
	// Address returns where a device can fetch things with a token, ending with
	// a slash. What's there is called Cast.Name, CastPicture and CastSubtitles.
	Address func(device netip.Addr, token string) (string, error)
	Log     *slog.Logger

	// Outputs lists what an item can be converted to for a device, best first.
	// It's empty if that's turned off, as it is if Outputs is nil.
	Outputs func(renderer.Info) []string
	// Convert starts to convert something, or joins in if that's being done.
	// Once there's something to play, it returns the job's ID and where the
	// result really starts. Release ends what an owner has.
	Convert func(context.Context, transcode.Request) (job string, start time.Duration, err error)
	Release func(owner string)
	// Ready returns what to tell playback.Decide about the copy of a film that
	// was prepared, or nil if it can't be played. Missed says that a film is
	// converted for want of one. Either may be nil, but then so is the other.
	Ready  func(*store.Copy) *playback.Copy
	Missed func(context.Context, store.File, playback.Media, playback.Capabilities, playback.Preferences)
	// ReadSubtitles fails if a track of text can't be read. If it's inside a
	// film, that can take a while the first time. Nil means that all can.
	ReadSubtitles func(context.Context, subtitle.Film, media.Subtitle) error
	// CantDraw reports whether text can't be drawn onto a film. Nil means that
	// it can.
	CantDraw func() bool

	// These say that something has happened, and must not block. Any may be
	// nil.
	Changed  func() // the list, or anything in it but the time
	Ended    func(Session, Reason)
	Progress func(userID, itemID int64, p store.Progress)

	mu    sync.Mutex
	ctx   context.Context // nil unless running
	wg    sync.WaitGroup
	casts map[string]*cast // by the renderer's ID
}

// Run lets sessions start until ctx is cancelled, and then stops them all.
func (m *Manager) Run(ctx context.Context) error {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	m.ctx = nil
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}

// Request says what to play, and where.
type Request struct {
	User     store.User
	Renderer string // its ID
	ItemID   int64
	Position *time.Duration // nil to carry on from where the user got to
	Queue    Place          // may be empty
	// Subtitle is the ID of a track, media.NoSubtitles, or "" for whatever the
	// user chose before.
	Subtitle string
	// Sound is the ID of a sound track, or "" for the language that the user
	// chose before.
	Sound string
}

// Start plays something. It returns once the device has accepted it. If the
// device can't play it at all, whatever is on there is left alone.
func (m *Manager) Start(ctx context.Context, q Request) (Session, error) {
	r, ok := m.Renderers.Get(q.Renderer)
	if !ok {
		return Session{}, ErrNoRenderer
	}
	known := m.Devices.Renderer(r.Info())
	if known.Blocked {
		return Session{}, ErrBlocked
	}
	item, err := m.Store.Item(ctx, q.ItemID)
	if err != nil {
		return Session{}, err
	}
	if q.Queue.List != "" {
		if _, err := listAt(m.Store, q.User.ID, q.Queue.List); err != nil {
			return Session{}, err
		}
	}
	caps, err := r.Capabilities(ctx)
	if err != nil {
		return Session{}, &DeviceError{known.Name, err}
	}
	quality, _ := playback.QualityNamed(known.Quality) // one that's gone means no limit
	choice, err := m.Store.SubtitleChoice(ctx, q.User.ID)
	if err != nil {
		return Session{}, err
	}
	language, err := m.Store.SoundChoice(ctx, q.User.ID)
	if err != nil {
		return Session{}, err
	}
	want := wish{outputs: m.outputs(r), quality: quality, sound: q.Sound, language: language, subtitle: q.Subtitle, choice: choice, draw: known.DrawSubtitles}
	send, err := m.playable(ctx, item, caps, want)
	if err != nil {
		return Session{}, err
	}
	if want.choice, err = choose(send.file, send.info, q.Subtitle, choice); err != nil {
		return Session{}, err
	}
	if want.language, err = chooseSound(send.info, q.Sound, language); err != nil {
		return Session{}, err
	}
	at, err := m.resume(ctx, q.User.ID, item)
	if err != nil {
		return Session{}, err
	}
	if q.Position != nil {
		at = *q.Position
	}

	m.mu.Lock()
	if m.ctx == nil || m.ctx.Err() != nil {
		m.mu.Unlock()
		return Session{}, ErrStopping
	}
	on := r.Info()
	on.Name = known.Name
	c := &cast{
		m: m, r: r, caps: caps, subtitle: q.Subtitle, choice: want.choice, sound: q.Sound, language: want.language, commands: make(chan command), done: make(chan struct{}),
		session: Session{
			ID: uuid.NewV4().String(), UserID: q.User.ID, UserName: q.User.Name, Renderer: on, Started: time.Now(),
			Item: item, Queue: q.Queue, Status: renderer.Loading, Position: at, At: time.Now(), Duration: item.Duration, Volume: -1, Quality: quality.Name, Method: playback.Direct,
			DrawSubtitles: known.DrawSubtitles,
		},
	}
	c.ctx, c.cancel = context.WithCancelCause(m.ctx)
	if m.casts == nil {
		m.casts = map[string]*cast{}
	}
	before := m.casts[q.Renderer]
	m.casts[q.Renderer] = c
	begun := make(chan error, 1)
	m.wg.Go(func() { c.run(before, track{item, q.Queue}, at, begun) })
	m.mu.Unlock()

	select {
	case err := <-begun:
		return c.snapshot(), err
	case <-ctx.Done(): // the browser has gone, but it's what the user wanted
		return Session{}, ctx.Err()
	}
}

// List returns the sessions, oldest first.
func (m *Manager) List() []Session {
	var all []Session
	for _, c := range m.all() {
		all = append(all, c.snapshot())
	}
	slices.SortFunc(all, func(a, b Session) int { return a.Started.Compare(b.Started) })
	return all
}

// Using returns the names of the devices that have a file on them now. file is
// its full path.
func (m *Manager) Using(file string) []string {
	if m == nil {
		return nil
	}
	var all []string
	for _, c := range m.all() {
		c.mu.Lock()
		f := c.sent
		if c.token != "" && (filepath.Join(f.Library.Root, filepath.FromSlash(f.File.Path)) == file || (f.Copy != nil && filepath.Join(f.Copy.Folder, f.Copy.Name) == file)) {
			all = append(all, f.Device)
		}
		c.mu.Unlock()
	}
	return all
}

func (m *Manager) all() []*cast {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := make([]*cast, 0, len(m.casts))
	for _, c := range m.casts {
		all = append(all, c)
	}
	return all
}

func (m *Manager) find(id string) (*cast, error) {
	for _, c := range m.all() {
		if c.id() == id {
			return c, nil
		}
	}
	return nil, ErrNotFound
}

// Get returns one session.
func (m *Manager) Get(id string) (Session, error) {
	c, err := m.find(id)
	if err != nil {
		return Session{}, err
	}
	return c.snapshot(), nil
}

// Stop ends a session, and returns how it was at the end.
func (m *Manager) Stop(ctx context.Context, id string) (Session, error) {
	c, err := m.find(id)
	if err != nil {
		return Session{}, err
	}
	c.cancel(errStop) // whatever it's in the middle of
	select {
	case <-c.done:
		return c.snapshot(), nil
	case <-ctx.Done():
		return Session{}, ctx.Err()
	}
}

// Play starts again after a pause or a problem.
func (m *Manager) Play(ctx context.Context, id string) (Session, error) {
	return m.command(ctx, id, (*cast).play)
}

// Pause pauses.
func (m *Manager) Pause(ctx context.Context, id string) (Session, error) {
	return m.command(ctx, id, func(c *cast) error { return c.r.Pause(c.ctx) })
}

// Seek moves to another part of the item. The device may take a moment.
func (m *Manager) Seek(ctx context.Context, id string, to time.Duration) (Session, error) {
	return m.command(ctx, id, func(c *cast) error { return c.seekTo(to) })
}

// Skip plays what comes after, or before if step is -1.
func (m *Manager) Skip(ctx context.Context, id string, step int) (Session, error) {
	return m.command(ctx, id, func(c *cast) error { return c.skip(step, false) })
}

// SetVolume changes the volume, in percent.
func (m *Manager) SetVolume(ctx context.Context, id string, percent int) (Session, error) {
	return m.command(ctx, id, func(c *cast) error {
		err := c.r.SetVolume(c.ctx, percent)
		if err == nil {
			c.change(func(s *Session) { s.Volume = percent })
		}
		return err
	})
}

// SetMute turns the sound off, or on again.
func (m *Manager) SetMute(ctx context.Context, id string, muted bool) (Session, error) {
	return m.command(ctx, id, func(c *cast) error {
		err := c.r.SetMute(c.ctx, muted)
		if err == nil {
			c.change(func(s *Session) { s.Muted = muted })
		}
		return err
	})
}

// SetSubtitle changes the subtitles to the track with this ID, or to none for
// media.NoSubtitles. Whatever plays next gets the like.
func (m *Manager) SetSubtitle(ctx context.Context, id, track string) (Session, error) {
	return m.command(ctx, id, func(c *cast) error { return c.setSubtitle(track) })
}

// SetSound changes to the sound track with this ID. Whatever plays next is in
// the same language, if it has that.
func (m *Manager) SetSound(ctx context.Context, id, track string) (Session, error) {
	return m.command(ctx, id, func(c *cast) error { return c.setSound(track) })
}

// Choices are what a user changes about a device. Nil leaves something as it
// is.
type Choices struct {
	Quality       *playback.Quality
	DrawSubtitles *bool
}

// SetDevice remembers what users choose for a device. If something's playing
// there, it changes at once.
func (m *Manager) SetDevice(ctx context.Context, renderer string, choices Choices) error {
	if _, ok := m.Renderers.Get(renderer); !ok {
		return ErrNoRenderer
	}
	known, err := m.Devices.Change(ctx, renderer, func(d *store.Device) {
		if choices.Quality != nil {
			d.Quality = choices.Quality.Name
		}
		if choices.DrawSubtitles != nil {
			d.DrawSubtitles = *choices.DrawSubtitles
		}
	})
	if errors.Is(err, device.ErrUnknown) {
		return ErrNoRenderer
	}
	if err != nil {
		return err
	}
	return m.Refresh(ctx, known.Device)
}

// Refresh brings what's playing on a device in line with what's chosen for it.
// If the device is blocked now, that ends.
func (m *Manager) Refresh(ctx context.Context, d store.Device) error {
	var all error
	for _, c := range m.all() {
		var err error
		s := c.snapshot()
		switch {
		case m.Devices.Renderer(s.Renderer).Blocked: // maybe because of its address
			_, err = m.Stop(ctx, s.ID)
		case s.Renderer.ID == d.ID:
			if name := m.Devices.Renderer(s.Renderer).Name; name != s.Renderer.Name {
				c.change(func(s *Session) { s.Renderer.Name = name })
			}
			_, err = m.command(ctx, s.ID, func(c *cast) error { return c.setDevice(d) })
		}
		if !errors.Is(err, ErrNotFound) { // or it has just ended
			all = errors.Join(all, err)
		}
	}
	return all
}

type command struct {
	do     func(*cast) error
	result chan error
}

func (m *Manager) command(ctx context.Context, id string, do func(*cast) error) (Session, error) {
	c, err := m.find(id)
	if err != nil {
		return Session{}, err
	}
	q := command{do, make(chan error, 1)}
	select {
	case c.commands <- q:
	case <-c.done:
		return Session{}, ErrNotFound
	case <-ctx.Done():
		return Session{}, ctx.Err()
	}
	select {
	case err := <-q.result:
		return c.snapshot(), c.explain(err)
	case <-ctx.Done():
		return Session{}, ctx.Err()
	}
}

// File finds what a token is for. It fails with store.ErrNotFound if the token
// isn't ours, or has expired. That doesn't happen while its session is going
// on, as a film can be paused for days.
//
// How something is converted is only known here, not in the address, and only
// for as long as it's playing.
func (m *Manager) File(ctx context.Context, token string) (mediaserver.Cast, error) {
	id, expires, ok := m.Signer.Verify(token)
	if !ok {
		return mediaserver.Cast{}, store.ErrNotFound
	}
	for _, c := range m.all() {
		if file, ok := c.file(token); ok {
			return file, nil
		}
	}
	if time.Now().After(expires) {
		return mediaserver.Cast{}, store.ErrNotFound
	}
	f, info, err := m.Store.ItemFile(ctx, id)
	if err != nil {
		return mediaserver.Cast{}, err
	}
	lib, err := m.Store.Library(ctx, f.LibraryID)
	return mediaserver.Cast{Library: lib, File: f, Info: info}, err
}

// tried is what a device has failed to play of an item.
type tried struct{ original, copy bool }

// wish is what matters besides the item and the device.
type wish struct {
	outputs  []string // see Manager
	quality  playback.Quality
	tried    tried
	sound    string // as in Request
	language string // of the sound, or ""
	subtitle string // as in Request
	choice   media.SubtitleChoice
	draw     bool
}

func (m *Manager) outputs(r renderer.Renderer) []string {
	if m.Outputs == nil {
		return nil
	}
	return m.Outputs(r.Info())
}

// choose returns what to remember of someone's choice of a track.
func choose(f store.File, info *media.Info, track string, before media.SubtitleChoice) (media.SubtitleChoice, error) {
	switch track {
	case "":
		return before, nil
	case media.NoSubtitles:
		return media.SubtitleChoice{Language: media.NoSubtitles}, nil
	}
	s, ok := media.SubtitleNamed(media.Subtitles(info, f.Subtitles), track)
	if !ok {
		return before, ErrNoSubtitle
	}
	return media.ChoiceOf(s), nil
}

// chooseSound returns the language to remember of someone's choice of a sound
// track.
func chooseSound(info *media.Info, track, before string) (string, error) {
	if track == "" {
		return before, nil
	}
	s, ok := media.SoundNamed(info, track)
	if !ok {
		return before, ErrNoSound
	}
	return media.SoundChoice(s), nil
}

// playable finds an item's file, and how to send it if the device can't play it
// as it is. It fails if that's not possible either.
func (m *Manager) playable(ctx context.Context, item store.Item, caps playback.Capabilities, w wish) (sending, error) {
	if item.Kind == media.Photo {
		return sending{}, ErrPhoto
	}
	f, info, err := m.Store.ItemFile(ctx, item.ID)
	if err != nil {
		return sending{}, err
	}
	prefs := playback.Preferences{Outputs: w.outputs, Quality: w.quality, Failed: w.tried.original, CopyFailed: w.tried.copy, Draw: w.draw, CantDraw: m.CantDraw != nil && m.CantDraw()}
	if item.Kind == media.Video {
		s, ok := media.SoundNamed(info, w.sound)
		if !ok { // or the file has changed since it was chosen
			s, ok = media.ChooseSound(info, w.language)
		}
		if ok {
			prefs.Sound = &s
		}
	}
	if w.subtitle != media.NoSubtitles {
		all := media.Subtitles(info, f.Subtitles)
		s, ok := media.SubtitleNamed(all, w.subtitle)
		if !ok { // or its file has gone since it was chosen
			s, ok = media.Choose(all, prefs.Spoken(), w.choice)
		}
		if ok {
			prefs.Subtitle = &s
		}
	}
	what := playback.Media{Kind: media.KindOf(f.Path), Container: media.Container(f.Path, info), Info: info}
	if m.Ready != nil && f.Copy != nil {
		what.Copy = m.Ready(f.Copy)
	}
	d := playback.Decide(what, caps, prefs)
	if d.Method == playback.None {
		return sending{}, &UnsupportedError{item.Title, d.Reasons}
	}
	return sending{file: f, info: info, plan: d, what: what, prefs: prefs}, nil
}

// sending is what to send of an item, with what that was decided from.
type sending struct {
	file  store.File
	info  *media.Info
	plan  playback.Decision
	what  playback.Media
	prefs playback.Preferences
}

const (
	longAudio     = 10 * time.Minute // such as an audiobook
	worthResuming = 10 * time.Second // before this, start again
)

// resumes reports whether to remember how far a user got. Nobody wants a song
// to start in the middle. The web interface has the same rule for itself.
func resumes(item store.Item) bool {
	return item.Kind == media.Video || (item.Kind == media.Audio && item.Duration >= longAudio)
}

// resume returns where a user should start.
func (m *Manager) resume(ctx context.Context, userID int64, item store.Item) (time.Duration, error) {
	if !resumes(item) {
		return 0, nil
	}
	all, err := m.Store.Progress(ctx, userID, []int64{item.ID})
	if p := all[item.ID].Position; p >= worthResuming {
		return p, err
	}
	return 0, err
}

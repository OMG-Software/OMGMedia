// Package session plays things on renderers on behalf of users. The server
// owns each session, so it carries on when every browser is closed.
package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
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
	// Problem says, to a person, what went wrong last, or is "".
	Problem string
	// Revision goes up with every change, to tell which of two is newer.
	Revision int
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
	ErrStopping    = errors.New("the server is starting or stopping")
	ErrPhoto       = errors.New("photos can't be played on a device yet")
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
	Signer    *auth.Signer
	// Address returns the addresses where a device can fetch a file, and its
	// picture, with a token.
	Address func(device netip.Addr, token, name string) (file, picture string, err error)
	Log     *slog.Logger

	// Outputs lists what an item can be converted to for a device, best first.
	// It's empty if that's turned off.
	Outputs []string
	// Convert starts to convert something, or joins in if that's being done.
	// It returns where the result really starts, once there's something to
	// play. Release ends what an owner has.
	Convert func(context.Context, transcode.Request) (time.Duration, error)
	Release func(owner string)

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
}

// Start plays something. It returns once the device has accepted it. If the
// device can't play it at all, whatever is on there is left alone.
func (m *Manager) Start(ctx context.Context, q Request) (Session, error) {
	r, ok := m.Renderers.Get(q.Renderer)
	if !ok {
		return Session{}, ErrNoRenderer
	}
	item, err := m.Store.Item(ctx, q.ItemID)
	if err != nil {
		return Session{}, err
	}
	if q.Queue.List != "" {
		if _, err := listAt(m.Store, q.Queue.List); err != nil {
			return Session{}, err
		}
	}
	caps, err := r.Capabilities(ctx)
	if err != nil {
		return Session{}, &DeviceError{r.Info().Name, err}
	}
	device, err := m.Store.Device(ctx, q.Renderer)
	if err != nil {
		return Session{}, err
	}
	quality, _ := playback.QualityNamed(device.Quality) // one that's gone means no limit
	if _, _, _, err := m.playable(ctx, item, caps, quality, false); err != nil {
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
	c := &cast{
		m: m, r: r, caps: caps, commands: make(chan command), done: make(chan struct{}),
		session: Session{
			ID: uuid.NewV4().String(), UserID: q.User.ID, UserName: q.User.Name, Renderer: r.Info(), Started: time.Now(),
			Item: item, Queue: q.Queue, Status: renderer.Loading, Position: at, At: time.Now(), Duration: item.Duration, Volume: -1, Quality: quality.Name, Method: playback.Direct,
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

// SetQuality remembers the most to send to a device. If something's playing
// there, it changes at once.
func (m *Manager) SetQuality(ctx context.Context, renderer string, q playback.Quality) error {
	if _, ok := m.Renderers.Get(renderer); !ok {
		return ErrNoRenderer
	}
	if err := m.Store.SetDevice(ctx, renderer, store.Device{Quality: q.Name}); err != nil {
		return err
	}
	for _, c := range m.all() {
		if s := c.snapshot(); s.Renderer.ID == renderer {
			_, err := m.command(ctx, s.ID, func(c *cast) error { return c.setQuality(q) })
			if !errors.Is(err, ErrNotFound) { // it has just ended
				return err
			}
		}
	}
	return nil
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

// playable finds an item's file, and how to send it if the device can't play it
// as it is. It fails if that's not possible either. failed means that the
// device has tried.
func (m *Manager) playable(ctx context.Context, item store.Item, caps playback.Capabilities, quality playback.Quality, failed bool) (store.File, *media.Info, playback.Decision, error) {
	if item.Kind == media.Photo {
		return store.File{}, nil, playback.Decision{}, ErrPhoto
	}
	f, info, err := m.Store.ItemFile(ctx, item.ID)
	if err != nil {
		return store.File{}, nil, playback.Decision{}, err
	}
	d := playback.Decide(playback.Media{Kind: media.KindOf(f.Path), Container: media.Container(f.Path, info), Info: info}, caps,
		playback.Preferences{Outputs: m.Outputs, Quality: quality, Failed: failed})
	if d.Method == playback.None {
		return store.File{}, nil, d, &UnsupportedError{item.Title, d.Reasons}
	}
	return f, info, d, nil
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

// Package prepared keeps copies of films, made beforehand for devices that can't
// play the originals. A copy can be sent like any other file, so moving about in
// it works everywhere, and a slow computer has all the time it needs.
//
// Originals are never touched. Everything here can be made again, so whenever
// there's a doubt, a copy goes. But it has a few rules:
//
//   - A copy is made under another name, checked, and only then used.
//   - It belongs to the content of a file. If that changes, the copy goes. If the
//     file is missing, it stays, as a drive may only be unmounted.
//   - Only files that are on record, or are named just like ours, are deleted.
//   - Whoever is playing something always goes first.
package prepared

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// Config is what a Manager needs.
type Config struct {
	Store   *store.Store
	Convert *transcode.Manager
	Prober  library.Prober
	Folder  Folder
	// Limit is the most that all copies may take up, in bytes. With 0, none are
	// kept.
	Limit int64
	// Leave is how much room there always has to be on the drive for others.
	Leave int64
	// Using says who is playing a file, given its full path, in words that
	// complete "it's being …". It may be nil.
	Using func(file string) []string
	// Changed is called when something changes besides progress. It must not
	// block, and may be nil.
	Changed func()
	Log     *slog.Logger
}

// Manager makes copies, and looks after them. A nil one has none.
type Manager struct {
	Config
	wake chan struct{} // holds one signal

	mu      sync.Mutex
	problem string           // why the folder can't be used, or ""
	dirty   bool             // there may be more to do than making the next one
	cleaned bool             // since the folder could last be used
	skip    map[int64]string // copies that can't be made for now, and why
	held    map[string]time.Time
	now     *making // or nil

	// crash is for tests: it's called at each step, and if it returns true we
	// stop as if the power had gone.
	crash func(step string) bool
}

// New makes a manager. Nothing can be done with copies until Run has looked at
// the folder.
func New(c Config) *Manager {
	return &Manager{
		Config: c, wake: make(chan struct{}, 1), problem: "The server has only just started.", dirty: true,
		skip: map[int64]string{}, held: map[string]time.Time{},
	}
}

func (m *Manager) changed() {
	if m.Changed != nil {
		m.Changed()
	}
}

func (m *Manager) signal() {
	select {
	case m.wake <- struct{}{}:
	default: // it will look anyway
	}
}

// Look makes the manager look again at what there is to do. Call it when a
// library has changed: its files, or its settings.
func (m *Manager) Look() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.dirty = true
	clear(m.skip)
	m.mu.Unlock()
	m.signal()
}

// Usable returns what to tell playback.Decide about the copy of a file, or nil
// if there's none that can be used now.
func (m *Manager) Usable(c *store.Copy) *playback.Copy {
	if m == nil || c == nil || c.Folder != m.Folder.Path || m.unusable() != "" {
		return nil
	}
	return &playback.Copy{Container: media.Container(c.Name, c.Info), Info: c.Info, Sound: c.Sound, PictureKept: c.PictureKept}
}

// Ready is Usable for a copy that's about to be played, so it also looks if it's
// still there.
func (m *Manager) Ready(c *store.Copy) *playback.Copy {
	usable := m.Usable(c)
	if usable == nil {
		return nil
	}
	if stat, err := os.Stat(Path(c)); err != nil || stat.Size() != c.Size {
		m.Look()
		return nil
	}
	return usable
}

// Clashes reports whether copies would end up in a library that's at root.
func (m *Manager) Clashes(root string) bool { return m != nil && m.Folder.Inside(root) }

func (m *Manager) unusable() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.problem
}

// Path returns the full path of a copy.
func Path(c *store.Copy) string { return filepath.Join(c.Folder, c.Name) }

// Send answers a request with a copy, including any ranges asked for. If it
// returns an error, nothing has been sent. named returns what to call the type
// of file, and may be nil.
func (m *Manager) Send(w http.ResponseWriter, r *http.Request, c *store.Copy, named func(string) string) error {
	if m == nil || c == nil {
		return store.ErrNotFound
	}
	mime := media.MIMEType(c.Name)
	if named != nil {
		mime = named(mime)
	}
	err := stream.FileAs(w, r, c.Folder, c.Name, mime)
	if errors.Is(err, stream.ErrGone) {
		m.Look() // somebody deleted it, or its drive has gone
	}
	return err
}

// playedAgain is how old a note of when a copy was played may be. It would
// otherwise change with each part that a player asks for.
const playedAgain = 10 * time.Minute

// Played notes that a copy is being played, so that others go before it.
func (m *Manager) Played(ctx context.Context, c *store.Copy) {
	if m == nil || c == nil || time.Since(c.Played) < playedAgain {
		return
	}
	if err := m.Store.CopyWasPlayed(ctx, c.ID, time.Now()); err != nil && ctx.Err() == nil {
		m.Log.Warn("can't note that a copy was played", "error", err)
	}
}

// Missed is for a film that's being converted while someone plays it. If a copy
// would have been sent instead, and its library wants that, there'll be one the
// next time.
func (m *Manager) Missed(ctx context.Context, f store.File, film playback.Media, caps playback.Capabilities, prefs playback.Preferences) {
	if m == nil || film.Copy != nil || !m.makes() || !playback.CopyWouldHelp(film, caps, prefs) {
		return
	}
	lib, err := m.Store.Library(ctx, f.LibraryID)
	if err == nil && lib.Prepare != store.PrepareOff {
		_, err = m.want(ctx, f.ID, store.ByPlaying)
	}
	if err != nil && ctx.Err() == nil {
		m.Log.Warn("can't note that a film needs a copy", "file", f.ID, "error", err)
	}
}

// makes reports whether copies are made at all.
func (m *Manager) makes() bool { return m != nil && m.Limit > 0 && m.Convert.Limit() > 0 }

func (m *Manager) want(ctx context.Context, fileID int64, why store.Wanted) (bool, error) {
	news, err := m.Store.WantCopy(ctx, fileID, why, time.Now())
	if err == nil && news {
		m.changed()
		m.signal()
	}
	return news, err
}

// Error is a reason not to do something, written for people.
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

var (
	// ErrOff means that no copies are made here.
	ErrOff = &Error{"No copies are made on this server: converting is turned off, or there's no room set aside for copies."}
	// ErrNotNeeded is for a film that common devices play.
	ErrNotNeeded = &Error{"Common devices can play this as it is, so it needs no copy."}
	// ErrInUse means that someone is playing a copy.
	ErrInUse = &Error{"The copy is being played. Try again once that has stopped."}
)

// Needed reports whether a film should have a copy.
func Needed(kind media.Kind, name string, info *media.Info) bool {
	if info == nil {
		return false
	}
	_, needed := playback.ForCopy(playback.Media{Kind: kind, Container: media.Container(name, info), Info: info})
	return needed
}

// Ask asks for a copy of a file, to be made before those that nobody asked for.
func (m *Manager) Ask(ctx context.Context, f store.File, kind media.Kind, info *media.Info) error {
	switch {
	case !m.makes():
		return ErrOff
	case !Needed(kind, f.Path, info):
		return ErrNotNeeded
	}
	_, err := m.want(ctx, f.ID, store.ByAsking)
	return err
}

// Delete deletes the copy of a file, or stops it from being made. It isn't made
// again unless someone asks for it or plays the film.
func (m *Manager) Delete(ctx context.Context, fileID int64) error {
	if m == nil {
		return store.ErrNotFound
	}
	p, err := m.Store.Prepared(ctx, fileID)
	if err != nil {
		return err
	}
	if err := m.delete(ctx, p); err != nil {
		return err
	}
	m.changed()
	m.freed()
	return nil
}

// freed looks again at those that there was no room for.
func (m *Manager) freed() {
	m.mu.Lock()
	clear(m.skip)
	m.mu.Unlock()
	m.signal()
}

func (m *Manager) delete(ctx context.Context, p store.Prepared) error {
	if p.State != store.CopyReady {
		// On record first, or it could be started again at once.
		cancelled, err := m.Store.CancelCopy(ctx, p.ID)
		if err != nil {
			return err
		}
		m.stop(func(now *making) bool { return now.id == p.ID }, errUnwanted)
		if cancelled {
			return nil
		}
		// It was finished at the last moment.
		if p, err = m.Store.Prepared(ctx, p.FileID); err != nil {
			return err
		}
	}
	if why := m.unusable(); why != "" {
		return &Error{why}
	}
	if len(m.using(p)) > 0 {
		return ErrInUse
	}
	if err := m.remove(p); err != nil {
		m.Log.Warn("can't delete a copy", "file", p.Name, "error", err)
		return &Error{"The copy can't be deleted: " + cause(err).Error() + "."}
	}
	return m.Store.CopyNotWanted(ctx, p.ID)
}

// DeleteAll deletes every copy that nobody is playing, and forgets the films
// that were waiting for one. It returns how many copies were deleted, and how
// many are being played.
//
// If the folder can't be used, the copies are only forgotten. What's left of
// them is deleted if it ever comes back.
func (m *Manager) DeleteAll(ctx context.Context) (deleted, inUse int, err error) {
	if m == nil {
		return 0, 0, nil
	}
	if err := m.Store.CancelCopies(ctx); err != nil {
		return 0, 0, err
	}
	m.stop(func(*making) bool { return true }, errUnwanted)
	defer m.changed()
	defer m.Look()
	copies, _, err := m.Store.PreparedIn(ctx, store.CopyReady, store.Page{})
	if err != nil {
		return 0, 0, err
	}
	gone := m.unusable() != ""
	for _, p := range copies {
		if gone {
			err = m.Store.CopyNotWanted(ctx, p.ID)
		} else {
			err = m.delete(ctx, p)
		}
		switch {
		case errors.Is(err, ErrInUse):
			inUse++
		case errors.Is(err, store.ErrNotFound): // someone else was quicker
		case err != nil:
			return deleted, inUse, err
		default:
			deleted++
		}
	}
	return deleted, inUse, nil
}

func (m *Manager) using(p store.Prepared) []string {
	if m.Using == nil {
		return nil
	}
	return m.Using(filepath.Join(p.Folder, p.Name))
}

// letGoFor is how long a file isn't opened after LetGo, so that whoever asked
// for that has time to move it.
const letGoFor = 10 * time.Second

// LeaveLibrary stops making a copy of a film in a library whose settings have changed,
// or that's about to be removed. If one is still wanted, it's begun again.
func (m *Manager) LeaveLibrary(id int64) {
	if m == nil {
		return
	}
	m.stop(func(now *making) bool { return now.libraryID == id }, errLetGo)
	m.Look()
}

// LetGo stops making a copy of a file, given its full path, and returns once
// it's no longer open. It's for whoever is about to move the file, which Windows
// doesn't allow while it's open. It's tried again later, if the file is still
// there. staying means that it will be, only with another name. Then there's no
// need to stop anywhere else.
func (m *Manager) LetGo(file string, staying bool) {
	if m == nil || (staying && runtime.GOOS != "windows") {
		return
	}
	m.mu.Lock()
	m.held[file] = time.Now().Add(letGoFor)
	m.mu.Unlock()
	m.stop(func(now *making) bool { return now.source == file }, errLetGo)
}

// stop ends what's being made, if it's the right thing, and waits until nothing
// is left of it.
func (m *Manager) stop(is func(*making) bool, why error) bool {
	m.mu.Lock()
	now := m.now
	m.mu.Unlock()
	if now == nil || !is(now) {
		return false
	}
	now.cancel(why)
	<-now.done
	return true
}

// Status is how things are, for admins.
type Status struct {
	On      bool   // copies are made
	Folder  string // where they are
	Problem string // why it can't be used, or ""
	Limit   int64
	Used    int64
	Free    int64 // what's left on the drive for copies, or -1 if that isn't known
	Ready   int
	Waiting int
	Failed  int
	Making  *Making
}

// Step is how far a copy has got.
type Step string

const (
	Converting Step = "converting"
	Paused     Step = "paused"    // for someone who's playing something that's converted
	Finishing  Step = "finishing" // writing the index, and checking it
	NoRoom     Step = "no_room"   // until something can be deleted
)

// Making is the copy that's being made.
type Making struct {
	ItemID   int64
	Title    string
	Step     Step
	Reached  time.Duration // the place in the film
	Duration time.Duration // of the film
	Speed    float64       // times as fast as it plays, or 0 if that's not known yet
}

// Status returns how things are.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	if m == nil {
		return Status{Free: -1}, nil
	}
	s := Status{On: m.makes(), Folder: printable(m.Folder.Path), Problem: m.unusable(), Limit: m.Limit, Free: -1}
	var err error
	if s.Used, s.Ready, err = m.Store.CopySize(ctx); err != nil {
		return s, err
	}
	for state, n := range map[store.PreparedState]*int{store.CopyWaiting: &s.Waiting, store.CopyFailed: &s.Failed} {
		if _, *n, err = m.Store.PreparedIn(ctx, state, store.Page{Limit: 1}); err != nil {
			return s, err
		}
	}
	if s.Problem == "" {
		if left, err := m.free(); err == nil && left < 1<<60 { // more than that means that nobody knows
			s.Free = max(0, left)
		}
	}
	m.mu.Lock()
	now := m.now
	m.mu.Unlock()
	if now != nil {
		s.Making = now.describe()
		s.Waiting = max(0, s.Waiting-1) // which it's still among
	}
	return s, nil
}

// Note says why a copy that's waiting can't be made for now, or returns "".
func (m *Manager) Note(id int64) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.skip[id]
}

// Progress describes a copy that's being made, or returns nil.
func (m *Manager) Progress(id int64) *Making {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	now := m.now
	m.mu.Unlock()
	if now == nil || now.id != id {
		return nil
	}
	return now.describe()
}

// sentence makes a reason into one.
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

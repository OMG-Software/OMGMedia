package prepared

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/disk"
	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const (
	// maxTries is how often a copy may fail because of ffmpeg, and maxCrashes
	// how often the server may stop in the middle of making one, before it's
	// left alone. The file itself could be the reason.
	maxTries   = 2
	maxCrashes = 3

	lookAgain = 15 * time.Minute // at what there was no room for, or whose drive was gone
	retry     = time.Minute      // for what may be over soon
	recently  = time.Hour        // a copy that was played since then doesn't have to make room

	checkRoomEvery = 32 << 20 // bytes
)

var (
	errUnwanted = errors.New("nobody wants the copy any more")
	errLetGo    = errors.New("someone else needs the file")
	errNoRoom   = errors.New(noRoom)
	errChanged  = errors.New("the file has changed")
	errCrash    = errors.New("a test pulled the plug")
)

// wrongError means that the result isn't fit to be used, and wouldn't be the
// next time either.
type wrongError struct{ reason string }

func (e *wrongError) Error() string { return e.reason }

func wrong(format string, args ...any) error { return &wrongError{fmt.Sprintf(format, args...)} }

// making is a copy that's being made.
type making struct {
	id        int64
	itemID    int64
	libraryID int64
	title     string
	source    string // the full path of the film
	duration  time.Duration
	cancel    context.CancelCauseFunc
	done      chan struct{} // closed once nothing is open any more

	transcode.Preparation

	mu   sync.Mutex
	step Step
}

func (n *making) describe() *Making {
	at := n.Progress()
	n.mu.Lock()
	defer n.mu.Unlock()
	d := &Making{ItemID: n.itemID, Title: n.title, Step: n.step, Reached: at.Reached, Duration: n.duration, Speed: at.Speed}
	if d.Step == Converting && at.Paused {
		d.Step = Paused
	}
	return d
}

func (m *Manager) step(n *making, s Step) {
	n.mu.Lock()
	n.step = s
	n.mu.Unlock()
	m.changed()
}

func (m *Manager) at(step string) error {
	if m.crash != nil && m.crash(step) {
		return errCrash
	}
	return nil
}

// Run makes copies until ctx is cancelled, one at a time.
func (m *Manager) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		wait := m.turn(ctx)
		if wait == 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-m.wake:
		case <-timer.C:
			m.Look() // the wake that it leaves behind only makes for one more look
		}
		timer.Stop()
	}
	return nil
}

// turn does the next thing that there is to do, and returns how long to wait
// before the one after it.
func (m *Manager) turn(ctx context.Context) (wait time.Duration) {
	problem := ""
	if err := m.check(ctx); err != nil {
		if ctx.Err() != nil {
			return retry
		}
		why, ok := errors.AsType[*unavailableError](err)
		if !ok {
			m.Log.Error("can't look after the copies of films", "error", err)
			return retry
		}
		problem = why.reason
	}
	m.mu.Lock()
	news := m.problem != problem
	dirty, cleaned := m.dirty, m.cleaned
	m.dirty, m.cleaned = problem != "", problem == "" // all of it again once it's back
	m.mu.Unlock()
	if problem != "" {
		m.say(problem, news)
		return retry
	}
	if !cleaned {
		if err := m.clean(ctx); err != nil && ctx.Err() == nil {
			m.Log.Warn("can't clear up the folder for copies", "error", err)
		}
	}
	wait = lookAgain
	if dirty {
		later, err := m.tidy(ctx)
		if err != nil && ctx.Err() == nil {
			m.Log.Error("can't look after the copies of films", "error", err)
		}
		if later || err != nil {
			wait = retry
		}
	}
	m.say(problem, news) // only now, as some of them may have gone
	if !m.makes() || ctx.Err() != nil {
		return wait
	}
	next, until, err := m.next(ctx)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			m.Log.Error("can't find the next film to copy", "error", err)
		}
		return retry
	case next == nil && !until.IsZero():
		return max(time.Until(until), time.Millisecond)
	case next == nil:
		return wait
	}
	m.make(ctx, *next)
	return 0
}

// say remembers why the folder can't be used, or that it can.
func (m *Manager) say(problem string, news bool) {
	if !news {
		return
	}
	m.mu.Lock()
	m.problem = problem
	m.mu.Unlock()
	if problem != "" {
		m.Log.Warn("no copies of films can be made or used for now", "reason", problem)
	}
	m.changed()
}

// tidy brings what we have in line with the libraries and the settings. later
// means that something couldn't be done yet.
func (m *Manager) tidy(ctx context.Context) (later bool, err error) {
	news, err := m.Store.DropUnwanted(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		if news {
			m.changed()
		}
	}()

	// Copies that were made of something else, or are somewhere else.
	spare, err := m.Store.SpareCopies(ctx, m.Folder.Path)
	if err != nil {
		return false, err
	}
	for _, p := range spare {
		if p.State == store.CopyReady {
			if len(m.using(p)) > 0 {
				later = true
				continue
			}
			if err := m.remove(p); err != nil {
				if p.Folder == m.Folder.Path {
					m.Log.Warn("can't delete a copy; will try again", "file", p.Name, "error", err)
					later = true
					continue
				}
				m.Log.Warn("can't delete a copy in the folder that was used before; delete it by hand", "folder", p.Folder, "file", p.Name, "error", err)
			}
		}
		if err := m.Store.ForgetCopy(ctx, p.ID); err != nil {
			return later, err
		}
		news = true
	}

	// Copies that somebody else deleted.
	copies, err := m.Store.LeastPlayed(ctx, m.Folder.Path)
	if err != nil {
		return later, err
	}
	for _, p := range copies {
		if _, err := os.Lstat(filepath.Join(p.Folder, p.Name)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		m.Log.Info("a copy of a film has gone", "item", p.ItemID, "file", p.Name)
		if err := m.Store.ForgetCopy(ctx, p.ID); err != nil {
			return later, err
		}
		news = true
	}

	// The limit may be lower than it was.
	if err := m.makeRoom(ctx, 0, 0); errors.Is(err, errNoRoom) {
		later = true
	} else if err != nil {
		return later, err
	}
	if !m.makes() {
		return later, nil
	}

	films, err := m.Store.CopyCandidates(ctx)
	if err != nil {
		return later, err
	}
	for _, c := range films {
		if !Needed(media.Video, c.Path, c.Info) {
			continue
		}
		added, err := m.Store.WantCopy(ctx, c.FileID, store.ByLibrary, time.Now())
		if err != nil {
			return later, err
		}
		news = news || added
	}
	return later, nil
}

// next picks the copy to make. If all have to wait, until is when to look
// again, or zero if nothing is known about that.
func (m *Manager) next(ctx context.Context) (next *store.Prepared, until time.Time, err error) {
	waiting, err := m.Store.WaitingCopies(ctx)
	if err != nil {
		return nil, until, err
	}
	libraries, err := m.Store.Libraries(ctx)
	if err != nil {
		return nil, until, err
	}
	roots := map[int64]string{}
	for _, l := range libraries {
		roots[l.ID] = l.Root
	}
	m.mu.Lock()
	for file, end := range m.held {
		if !time.Now().Before(end) {
			delete(m.held, file)
		}
	}
	skip, held := maps.Clone(m.skip), maps.Clone(m.held)
	m.mu.Unlock()
	for _, p := range waiting {
		if _, ok := skip[p.ID]; ok {
			continue
		}
		if len(held) > 0 {
			f, err := m.Store.File(ctx, p.FileID)
			if err != nil {
				continue // it has just gone
			}
			if end, ok := held[fullPath(roots[f.LibraryID], f)]; ok {
				if until.IsZero() || end.Before(until) {
					until = end
				}
				continue
			}
		}
		return &p, time.Time{}, nil
	}
	return nil, until, nil
}

func fullPath(root string, f store.File) string {
	return filepath.Join(root, filepath.FromSlash(f.Path))
}

// make makes one copy, and records what came of it.
func (m *Manager) make(ctx context.Context, p store.Prepared) {
	log := m.Log.With("item", p.ItemID)
	fail := func(why string) {
		if err := m.Store.CopyCantBeMade(ctx, p.ID, why); err != nil && ctx.Err() == nil {
			log.Error("can't note that a copy failed", "error", err)
			m.pass(p.ID, "it can't be made")
		}
		m.changed()
	}
	if p.Attempts >= maxCrashes {
		log.Warn("giving up on a copy, as the server stopped each time that it was made")
		fail(sentence("the server stopped each time that it was made"))
		return
	}
	lib, f, info, err := m.film(ctx, p.FileID)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("can't look up a film to copy", "error", err)
		}
		m.pass(p.ID, notThere) // or it would be tried again at once
		return
	}
	plan, needed := playback.ForCopy(playback.Media{Kind: media.Video, Container: media.Container(f.Path, info), Info: info})
	if !needed {
		fail(ErrNotNeeded.Message)
		return
	}
	if err := m.Store.TryingCopy(ctx, p.ID); err != nil {
		m.pass(p.ID, "it can't be made") // unless nobody wants it any more
		return
	}

	now := &making{
		id: p.ID, itemID: p.ItemID, libraryID: lib.ID, title: p.Title, source: fullPath(lib.Root, f), duration: info.Duration,
		done: make(chan struct{}), step: Converting,
	}
	inner, cancel := context.WithCancelCause(ctx)
	now.cancel = cancel
	m.mu.Lock()
	m.now = now
	m.mu.Unlock()
	m.changed()
	log.Debug("making a copy", "title", p.Title)
	began := time.Now()
	made, err := m.produce(inner, now, p, lib, f, info, plan)
	m.mu.Lock()
	m.now = nil
	m.mu.Unlock()
	close(now.done)
	ended := context.Cause(inner)
	cancel(nil)
	defer m.changed()

	// Nothing was wrong with the film, so it doesn't count as an attempt. That
	// matters after a restart too, so it's noted even when the server is stopping.
	putOff := func() {
		if err := m.Store.PutOffCopy(context.WithoutCancel(ctx), p.ID); err != nil {
			log.Warn("can't put off a copy", "error", err)
		}
	}
	failure, exit := errors.AsType[*ffmpeg.ExitError](err)
	unfit, bad := errors.AsType[*wrongError](err)
	cant, unable := errors.AsType[*transcode.CantPrepareError](err)
	switch {
	case err == nil:
		log.Info("made a copy for devices that can't play the original", "title", p.Title, "mb", made>>20, "took", time.Since(began).Round(time.Second).String())
	case errors.Is(err, errCrash):
	case errors.Is(ended, errUnwanted):
	case ended != nil: // the server is stopping, or someone needs the file
		putOff()
	case unable:
		putOff()
		m.pass(p.ID, cant.Reason)
	case errors.Is(err, errNoRoom):
		log.Info("there's no room for a copy")
		putOff()
		m.pass(p.ID, noRoom)
	case disk.Full(err), exit && failure.DriveFull():
		// It looked as if there was, which happens if there's a quota. So this
		// does count, or all that work would be done again and again.
		log.Warn("the drive with the copies of films is full", "error", err)
		if p.Attempts+1 >= maxTries {
			fail("There wasn't enough room on the drive for it.")
		} else {
			m.pass(p.ID, noRoom)
		}
	case errors.Is(err, errChanged), errors.Is(err, stream.ErrGone), !m.unchanged(ctx, f):
		// A scan will tell what has become of it.
		putOff()
		m.pass(p.ID, notThere)
	case bad:
		log.Warn("a copy can't be made", "error", err)
		fail(sentence(unfit.reason))
	case exit:
		log.Warn("ffmpeg can't make a copy", "error", err)
		if p.Attempts+1 >= maxTries {
			fail("FFmpeg can't convert it. The server's log says more.")
		}
	default: // something about our own folder
		log.Error("can't make a copy", "error", err)
		putOff()
		m.pass(p.ID, "the folder for copies can't be written to")
	}
}

const (
	notThere = "the file isn't there, or has changed"
	noRoom   = "there isn't enough room"
)

// pass leaves a copy alone until something changes.
func (m *Manager) pass(id int64, why string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.skip[id] = why
}

// film returns all that's known about a file.
func (m *Manager) film(ctx context.Context, fileID int64) (lib store.Library, f store.File, info *media.Info, err error) {
	if f, err = m.Store.File(ctx, fileID); err != nil {
		return lib, f, nil, err
	}
	if lib, err = m.Store.Library(ctx, f.LibraryID); err != nil {
		return lib, f, nil, err
	}
	if info, err = m.Store.FileInfo(ctx, f.ID); err == nil && info == nil {
		err = errChanged // it can no longer be read
	}
	return lib, f, info, err
}

// unchanged reports whether a file is still what it was, although it may have
// another name by now.
func (m *Manager) unchanged(ctx context.Context, was store.File) bool {
	lib, f, _, err := m.film(ctx, was.ID)
	return err == nil && f.Fingerprint == was.Fingerprint && f.Size == was.Size && f.ModTime == was.ModTime && same(lib, f)
}

// same reports whether a file is there, and is what the last scan found.
func same(lib store.Library, f store.File) bool {
	file, stat, err := stream.Open(lib.Root, f.Path)
	if err != nil {
		return false
	}
	file.Close()
	return stat.Size() == f.Size && stat.ModTime().UnixNano() == f.ModTime
}

// produce makes a copy, and returns its size. Whatever goes wrong, it leaves no
// files behind, except when a test makes it crash.
func (m *Manager) produce(ctx context.Context, now *making, p store.Prepared, lib store.Library, f store.File, info *media.Info, plan playback.Decision) (size int64, err error) {
	if !same(lib, f) {
		return 0, errChanged
	}
	if err := m.expect(ctx, p, estimate(info, plan, f.Size)); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(m.Folder.Path)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	name := newName()
	tidy := func(name string) {
		if errors.Is(err, errCrash) {
			return
		}
		if e := root.Remove(name); e != nil && !errors.Is(e, os.ErrNotExist) {
			m.Log.Warn("can't delete part of a copy; will try again after a restart", "file", name, "error", e)
		}
	}

	part, err := root.OpenFile(name+unindexed, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	open := true
	finish := func() {
		if open {
			open = false
			part.Close()
			tidy(name + unindexed)
		}
	}
	defer finish()
	out := &careful{m: m, file: part}
	source := transcode.Source{ItemID: p.ItemID, Title: p.Title, Root: lib.Root, Path: f.Path, Info: info}
	if err := m.Convert.Prepare(ctx, source, plan, out, &now.Preparation); err != nil {
		return 0, err
	}
	if err := m.at("converted"); err != nil {
		return 0, err
	}

	// For a moment it's there twice.
	if err := m.waitForRoom(ctx, now, p.Wanted, out.size); err != nil {
		return 0, err
	}
	m.step(now, Finishing)
	defer func() {
		if err != nil {
			tidy(name + unchecked)
		}
	}()
	if err := m.Convert.Index(ctx, part, m.Folder.Path, name+unchecked); err != nil {
		return 0, err
	}
	finish()
	if err := m.at("indexed"); err != nil {
		return 0, err
	}
	copied, err := m.inspect(ctx, root, name+unchecked, info, plan)
	if err != nil {
		return 0, err
	}
	if !m.unchanged(ctx, f) {
		return 0, errChanged
	}
	if err := m.at("checked"); err != nil {
		return 0, err
	}
	copied.Folder, copied.Name, copied.Made = m.Folder.Path, name+whole, time.Now()
	if err := root.Rename(name+unchecked, copied.Name); err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			tidy(copied.Name)
		}
	}()
	if dir, err := root.Open("."); err == nil {
		_ = dir.Sync() // some systems can't, and then there's nothing more to be done
		dir.Close()
	}
	if err := m.at("renamed"); err != nil {
		return 0, err
	}
	if err := m.Store.CopyIsReady(ctx, p.ID, f.Fingerprint, copied); errors.Is(err, store.ErrNotFound) {
		return 0, errChanged
	} else if err != nil {
		return 0, err
	}
	return copied.Size, nil
}

// inspect puts a new copy safely on the disk, and checks that it's what it
// should be.
func (m *Manager) inspect(ctx context.Context, root *os.Root, name string, film *media.Info, plan playback.Decision) (store.Copy, error) {
	file, err := root.OpenFile(name, os.O_RDWR, 0) // Windows only syncs what could be written to
	if err != nil {
		return store.Copy{}, err
	}
	stat, err := file.Stat()
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return store.Copy{}, err
	}
	info, err := m.Prober.Probe(ctx, filepath.Join(m.Folder.Path, name), media.Video)
	if err != nil {
		if ctx.Err() != nil {
			return store.Copy{}, err
		}
		return store.Copy{}, wrong("the result can't be read")
	}
	if _, needed := playback.ForCopy(playback.Media{Kind: media.Video, Container: media.Container(name, info), Info: info}); needed {
		return store.Copy{}, wrong("the result isn't something that common devices play")
	}
	sound, has := info.Main(media.AudioStream)
	if has != (plan.Audio != nil) || (has && plan.Audio.Channels > 0 && sound.Channels != plan.Audio.Channels) {
		return store.Copy{}, wrong("the result doesn't have the right sound")
	}
	// Tracks of a film seldom end at the same moment.
	slack := min(film.Duration/10+500*time.Millisecond, film.Duration/500+3*time.Second)
	if info.Duration < film.Duration-slack {
		return store.Copy{}, wrong("only %s of %s could be converted, so the file is probably damaged", clock(info.Duration), clock(film.Duration))
	}
	c := store.Copy{Size: stat.Size(), Info: info, Sound: -1, PictureKept: plan.Video != nil && plan.Video.Copy}
	if plan.Audio != nil {
		c.Sound = plan.Audio.Index
	}
	return c, nil
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// estimate returns the most that a copy is likely to need, in bytes. size is
// that of the original.
func estimate(info *media.Info, plan playback.Decision, size int64) int64 {
	var rate int64
	if v := plan.Video; v != nil {
		if v.Copy && v.BitRate == 0 {
			return size // of which most is the picture
		}
		rate += v.BitRate
	}
	if a := plan.Audio; a != nil {
		rate += max(a.BitRate, 128_000)
	}
	return int64(info.Duration.Seconds() * float64(rate) / 8 * 1.03)
}

// expect makes sure that there's likely to be room for a copy before it's
// begun.
func (m *Manager) expect(ctx context.Context, p store.Prepared, size int64) error {
	if p.Wanted == store.ByLibrary {
		// If this could push out others, a library that's larger than the limit
		// would never be done.
		used, _, err := m.Store.CopySize(ctx)
		if err != nil {
			return err
		}
		left, err := m.free()
		if err != nil {
			return err
		}
		if used+size > m.Limit || left < 2*size {
			return errNoRoom
		}
		return nil
	}
	return m.makeRoom(ctx, 0, size)
}

// waitForRoom makes room for the last step of a copy, and for the copy itself.
// If everything is being played, it waits until something isn't: by now, much
// work has gone into this.
func (m *Manager) waitForRoom(ctx context.Context, now *making, why store.Wanted, size int64) error {
	if size > m.Limit {
		return errTooBig
	}
	for {
		err := m.makeRoom(ctx, size, size)
		if !errors.Is(err, errNoRoom) || why == store.ByLibrary {
			return err
		}
		m.step(now, NoRoom)
		timer := time.NewTimer(retry)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
	}
}

var errTooBig = wrong("the copy would be larger than all the room that's set aside for them")

// makeRoom deletes the copies that nobody has played for the longest, until
// there's room for more within the limit, and on the drive. It never deletes one
// that's being played or was a short while ago, and none at all if that wouldn't
// be enough.
func (m *Manager) makeRoom(ctx context.Context, more, onDrive int64) error {
	used, _, err := m.Store.CopySize(ctx)
	if err != nil {
		return err
	}
	short := used + more - m.Limit
	if onDrive > 0 {
		left, err := m.free()
		if err != nil {
			return err
		}
		short = max(short, onDrive-left)
	}
	if short <= 0 {
		return nil
	}
	copies, err := m.Store.LeastPlayed(ctx, m.Folder.Path)
	if err != nil {
		return err
	}
	var spare int64
	copies = slices.DeleteFunc(copies, func(p store.Prepared) bool {
		if time.Since(p.Played) < recently || len(m.using(p)) > 0 {
			return true
		}
		spare += p.Size
		return false
	})
	if spare < short && more+onDrive > 0 { // or else there are too many in any case
		return errNoRoom
	}
	for _, p := range copies {
		if short <= 0 {
			break
		}
		if err := m.remove(p); err != nil {
			m.Log.Warn("can't delete a copy to make room", "file", p.Name, "error", err)
			continue
		}
		if err := m.Store.ForgetCopy(ctx, p.ID); err != nil {
			return err
		}
		m.Log.Info("deleted a copy to make room", "title", p.Title, "mb", p.Size>>20)
		m.changed()
		short -= p.Size
	}
	if short > 0 {
		return errNoRoom
	}
	return nil
}

// careful writes a file, but never fills the drive.
type careful struct {
	m     *Manager
	file  *os.File
	size  int64
	check int64 // the size at which to look again
}

func (c *careful) Write(b []byte) (int, error) {
	if c.size >= c.check {
		c.check = c.size + checkRoomEvery
		left, err := c.m.free()
		if err != nil {
			return 0, err
		}
		if left < checkRoomEvery {
			return 0, errNoRoom
		}
		if c.size > c.m.Limit {
			return 0, errTooBig
		}
	}
	n, err := c.file.Write(b)
	c.size += int64(n)
	return n, err
}

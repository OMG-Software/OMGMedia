package library

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	// After a change, wait for things to go quiet before scanning, but not
	// for ever if they never do.
	quietTime    = 2 * time.Second
	maxQuietWait = 30 * time.Second

	// emptyRetry is how soon to look again at a library with no files in it,
	// which may be a drive about to be mounted. Mounting sends no event, and
	// scanning nothing costs nothing.
	emptyRetry = time.Minute
)

// Manager keeps every library up to date: it scans each one at the start,
// when something in it changes, and regularly in case a change was missed.
// Network drives often don't report changes at all.
type Manager struct {
	Scanner  *Scanner
	Interval time.Duration // between regular scans
	// Changed is called when a library's status changes. It must not block.
	Changed func(Status)
	// Prepare is called before each scan, when nothing else is changing the
	// library's files. It may be nil.
	Prepare func(context.Context, store.Library)

	turn chan struct{} // held while scanning, one at a time, as scans compete for disks
	wg   sync.WaitGroup

	mu      sync.Mutex
	ctx     context.Context // nil until Run
	stopped bool
	keepers map[int64]*keeper
	locks   map[int64]*lock
}

// lock makes scans of a library and changes to its files take turns. A scan
// that ran at the same time as a change could undo what's known about it, as
// it goes by what the database said at the start.
type lock struct {
	held chan struct{}
	// These need the manager's mu. interrupt stops the scan that holds the
	// lock, and is nil if there's none.
	interrupt context.CancelFunc
	waiting   int // changes that want the lock, or have it
}

// Status says what is happening with a library.
type Status struct {
	LibraryID   int64
	Scanning    bool
	LastScan    time.Time // when the last one finished, or zero
	Failed      bool      // the last scan stopped with an error
	Unavailable bool      // the library's folder couldn't be read
}

// keeper looks after one library.
type keeper struct {
	stop   context.CancelFunc
	done   chan struct{}
	rescan chan struct{} // holds one request
	status Status
}

// Run works until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) error {
	m.mu.Lock()
	m.ctx, m.keepers, m.turn = ctx, map[int64]*keeper{}, make(chan struct{}, 1)
	m.mu.Unlock()

	libs, err := m.Scanner.Store.Libraries(ctx)
	if ctx.Err() != nil {
		return nil // told to stop while starting
	}
	if err != nil {
		return err
	}
	if len(libs) == 0 {
		m.Scanner.Log.Info("no libraries yet")
	}
	for _, lib := range libs {
		m.Start(lib)
	}
	<-ctx.Done()
	m.mu.Lock()
	m.stopped = true // so nothing can start while waiting
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}

// Start begins looking after a library, if that isn't happening already.
// Before Run it does nothing, as Run starts every library.
func (m *Manager) Start(lib store.Library) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || m.stopped || m.keepers[lib.ID] != nil {
		return
	}
	ctx, stop := context.WithCancel(m.ctx)
	k := &keeper{stop: stop, done: make(chan struct{}), rescan: make(chan struct{}, 1), status: Status{LibraryID: lib.ID}}
	m.keepers[lib.ID] = k
	m.wg.Go(func() {
		defer close(k.done)
		m.keep(ctx, lib, k)
	})
}

// Stop ends work on a library and waits for any scan of it to finish.
func (m *Manager) Stop(id int64) {
	m.mu.Lock()
	k := m.keepers[id]
	delete(m.keepers, id)
	m.mu.Unlock()
	if k != nil {
		k.stop()
		<-k.done
	}
}

// Scan asks for a library to be scanned soon. It returns false if the library
// isn't being looked after.
func (m *Manager) Scan(id int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.keepers[id]
	if k == nil {
		return false
	}
	select {
	case k.rescan <- struct{}{}:
	default: // already asked
	}
	return true
}

func (m *Manager) lockOf(id int64) *lock {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.locks == nil {
		m.locks = map[int64]*lock{}
	}
	if m.locks[id] == nil {
		m.locks[id] = &lock{held: make(chan struct{}, 1)}
	}
	return m.locks[id]
}

// Exclusive runs f while nothing else changes a library, and no scan of it is
// under way. It doesn't wait for a scan, which can take hours: it stops it,
// and the scan soon carries on from where it was.
func (m *Manager) Exclusive(ctx context.Context, id int64, f func() error) error {
	l := m.lockOf(id)
	m.mu.Lock()
	l.waiting++
	if l.interrupt != nil {
		l.interrupt()
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		l.waiting--
	}()
	select {
	case l.held <- struct{}{}:
		defer func() { <-l.held }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return f()
}

// scan scans a library once. interrupted means that it made way for a change,
// so there's still something to do.
func (m *Manager) scan(ctx context.Context, lib store.Library, enter func(string)) (sum Summary, interrupted bool, err error) {
	l := m.lockOf(lib.ID)
	select {
	case l.held <- struct{}{}:
		defer func() { <-l.held }()
	case <-ctx.Done():
		return sum, false, ctx.Err()
	}
	scanning, stop := context.WithCancel(ctx)
	defer stop()
	m.mu.Lock()
	busy := l.waiting > 0
	if !busy {
		l.interrupt = stop
	}
	m.mu.Unlock()
	if busy {
		return sum, true, nil
	}
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		l.interrupt = nil
	}()
	if m.Prepare != nil {
		m.Prepare(scanning, lib)
	}
	sum, err = m.Scanner.Scan(scanning, lib, enter)
	if scanning.Err() != nil && ctx.Err() == nil && err != nil {
		return sum, true, nil
	}
	return sum, false, err
}

// Status returns the status of every library, by ID.
func (m *Manager) Status() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := make([]Status, 0, len(m.keepers))
	for _, k := range m.keepers {
		all = append(all, k.status)
	}
	slices.SortFunc(all, func(a, b Status) int { return cmp.Compare(a.LibraryID, b.LibraryID) })
	return all
}

func (m *Manager) update(k *keeper, change func(*Status)) {
	m.mu.Lock()
	change(&k.status)
	status := k.status
	m.mu.Unlock()
	if m.Changed != nil {
		m.Changed(status)
	}
}

func (m *Manager) keep(ctx context.Context, lib store.Library, k *keeper) {
	log := m.Scanner.Log.With("library", lib.Name)
	w := newWatch(log)
	defer w.close()

	unsettledRetry := settleTime
	for {
		select {
		case m.turn <- struct{}{}:
		case <-ctx.Done():
			return
		}
		start := time.Now()
		m.update(k, func(s *Status) { s.Scanning = true })
		sum, interrupted, err := m.scan(ctx, lib, w.add)
		<-m.turn
		if ctx.Err() != nil {
			return
		}
		if interrupted {
			m.update(k, func(s *Status) { s.Scanning = false })
			if wait(ctx, nil, k.rescan, quietTime) != nil {
				return
			}
			continue
		}
		m.update(k, func(s *Status) {
			s.Scanning, s.LastScan, s.Failed, s.Unavailable = false, time.Now(), err != nil, sum.Unavailable
		})

		delay := m.Interval
		if err != nil {
			// Such as a full disk. It may be fixed before the next scan.
			log.Error("scan failed", "error", err)
		} else {
			level := slog.LevelInfo
			if sum == (Summary{Unchanged: sum.Unchanged}) {
				level = slog.LevelDebug
			}
			log.Log(ctx, level, "scanned", "files", sum, "took", time.Since(start).Round(time.Millisecond))
		}
		if sum.Unsettled > 0 {
			// Back off, in case a file never settles.
			delay = min(delay, unsettledRetry)
			unsettledRetry *= 2
		} else {
			unsettledRetry = settleTime
		}
		if sum.empty() {
			delay = min(delay, emptyRetry)
		}
		if wait(ctx, w.changed, k.rescan, delay) != nil {
			return
		}
	}
}

// empty reports whether the scan found no files at all.
func (s Summary) empty() bool {
	return s.Unchanged+s.Added+s.Updated+s.Moved+s.Restored+s.Unsettled == 0
}

// wait returns after delay, when now fires, or once changed has fired and then
// gone quiet.
func wait(ctx context.Context, changed, now <-chan struct{}, delay time.Duration) error {
	regular := time.NewTimer(delay)
	defer regular.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-regular.C:
		return nil
	case <-now:
		return nil
	case <-changed:
	}
	quiet, limit := time.NewTimer(quietTime), time.NewTimer(maxQuietWait)
	defer quiet.Stop()
	defer limit.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-quiet.C:
			return nil
		case <-limit.C:
			return nil
		case <-now:
			return nil
		case <-changed:
			quiet.Reset(quietTime)
		}
	}
}

// watch reports changes in the directories added to it.
type watch struct {
	log     *slog.Logger
	addDir  func(string) error // nil once watching has failed
	changed chan struct{}      // holds one signal, however many events
	close   func()
}

func newWatch(log *slog.Logger) *watch {
	w := &watch{log: log, changed: make(chan struct{}, 1), close: func() {}}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		w.failed(err)
		return w
	}
	w.addDir = fsw.Add
	var wg sync.WaitGroup
	wg.Go(func() { w.listen(fsw.Events, fsw.Errors) })
	w.close = func() {
		fsw.Close() // also closes both channels
		wg.Wait()
	}
	return w
}

// add watches a directory. It's safe to repeat.
func (w *watch) add(dir string) {
	if w.addDir == nil {
		return
	}
	// A directory that just vanished, or can't be read, is the scan's concern.
	err := w.addDir(dir)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) {
		w.failed(err)
	}
}

func (w *watch) failed(err error) {
	w.addDir = nil
	w.log.Warn("can't watch every folder for changes, so some will only be noticed by regular scans; "+
		"raising fs.inotify.max_user_watches may help", "error", err)
}

// listen turns events into signals. It keeps up during scans too, as unread
// events would overflow the system's queue.
func (w *watch) listen(events <-chan fsnotify.Event, errs <-chan error) {
	for events != nil || errs != nil {
		select {
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if e.Op == fsnotify.Chmod || Ignored(filepath.Base(e.Name)) {
				continue
			}
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			w.log.Debug("events were lost", "error", err) // so assume a change
		}
		select {
		case w.changed <- struct{}{}:
		default:
		}
	}
}

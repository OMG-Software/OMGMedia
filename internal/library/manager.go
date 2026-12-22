package library

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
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
}

// Run works until ctx is cancelled. It picks up libraries when it starts.
func (m *Manager) Run(ctx context.Context) error {
	libs, err := m.Scanner.Store.Libraries(ctx)
	if err != nil {
		return err
	}
	if len(libs) == 0 {
		m.Scanner.Log.Info("no libraries yet; add one with: omgmedia library add")
	}
	var wg sync.WaitGroup
	turn := make(chan struct{}, 1) // one scan at a time, as they compete for disks
	for _, lib := range libs {
		wg.Go(func() { m.keep(ctx, lib, turn) })
	}
	wg.Wait()
	<-ctx.Done()
	return nil
}

func (m *Manager) keep(ctx context.Context, lib store.Library, turn chan struct{}) {
	log := m.Scanner.Log.With("library", lib.Name)
	w := newWatch(log)
	defer w.close()

	unsettledRetry := settleTime
	for {
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
			return
		}
		start := time.Now()
		sum, err := m.Scanner.Scan(ctx, lib, w.add)
		<-turn

		delay := m.Interval
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			// Such as a full disk. It may be fixed before the next scan.
			log.Error("scan failed", "error", err)
		default:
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
		if wait(ctx, w.changed, delay) != nil {
			return
		}
	}
}

// empty reports whether the scan found no files at all.
func (s Summary) empty() bool {
	return s.Unchanged+s.Added+s.Updated+s.Moved+s.Restored+s.Unsettled == 0
}

// wait returns after delay, or once changed has fired and then gone quiet.
func wait(ctx context.Context, changed <-chan struct{}, delay time.Duration) error {
	regular := time.NewTimer(delay)
	defer regular.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-regular.C:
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
			if e.Op == fsnotify.Chmod || ignored(filepath.Base(e.Name)) {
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

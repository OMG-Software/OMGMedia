package library

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestWait(t *testing.T) {
	tests := []struct {
		name    string
		changes []time.Duration // when, from the start
		want    time.Duration
	}{
		{"nothing happens", nil, time.Hour},
		{"one change", []time.Duration{time.Minute}, time.Minute + quietTime},
		{"a burst", []time.Duration{time.Minute, time.Minute + time.Second, time.Minute + 2*time.Second}, time.Minute + 2*time.Second + quietTime},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				changed := make(chan struct{}, 1)
				start := time.Now()
				go func() {
					for _, at := range tt.changes {
						time.Sleep(at - time.Since(start))
						changed <- struct{}{}
					}
				}()
				if err := wait(t.Context(), changed, nil, time.Hour); err != nil || time.Since(start) != tt.want {
					t.Errorf("waited %s, %v; want %s", time.Since(start), err, tt.want)
				}
			})
		})
	}

	t.Run("never quiet", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			changed := make(chan struct{}, 1)
			go func() {
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				for {
					select {
					case changed <- struct{}{}:
					default:
					}
					select {
					case <-tick.C:
					case <-ctx.Done():
						return
					}
				}
			}()
			start := time.Now()
			if err := wait(ctx, changed, nil, time.Hour); err != nil || time.Since(start) != maxQuietWait {
				t.Errorf("waited %s, %v", time.Since(start), err)
			}
		})
	})
}

func TestWatchLimitFallsBackToRescans(t *testing.T) {
	var out bytes.Buffer
	calls := 0
	w := &watch{log: slog.New(slog.NewTextHandler(&out, nil)), addDir: func(string) error {
		calls++
		return &os.SyscallError{Syscall: "inotify_add_watch", Err: syscall.ENOSPC}
	}}
	for range 3 {
		w.add("/dir")
	}
	if calls != 1 || strings.Count(out.String(), "max_user_watches") != 1 {
		t.Errorf("%d attempts, and logged:\n%s", calls, &out)
	}
}

// TestManagerNoticesChanges uses real files and events, so it can't fake time.
func TestManagerNoticesChanges(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { (&Manager{Scanner: f.scan, Interval: time.Hour}).Run(ctx) })
	defer wg.Wait()
	defer cancel()

	eventually := func(what string, ok func(map[string]int64) bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); ; <-time.After(20 * time.Millisecond) {
			if ok(f.ids()) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: items are %v", what, f.ids())
			}
		}
	}
	eventually("first scan", func(ids map[string]int64) bool { return len(ids) == 1 })
	id := f.ids()["a.mp3"]

	// The new folder isn't watched yet when its file is written.
	f.write("new/deep/b.mp3", "two")
	eventually("new folder", func(ids map[string]int64) bool { return ids["new/deep/b.mp3"] != 0 })
	// Now it is.
	f.must(os.Rename(filepath.Join(f.root, "a.mp3"), filepath.Join(f.root, "new", "deep", "a.mp3")))
	eventually("rename", func(ids map[string]int64) bool { return ids["new/deep/a.mp3"] == id })
}

func TestManagerStartsAndStopsLibraries(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	statuses := make(chan Status, 100)
	m := &Manager{Scanner: f.scan, Interval: time.Hour, Changed: func(s Status) { statuses <- s }}
	m.Start(f.lib) // too early to do anything, but harmless
	if m.Scan(f.lib.ID) {
		t.Error("scanning before Run")
	}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { m.Run(ctx) })
	defer wg.Wait()
	defer cancel()

	scanned := func() {
		t.Helper()
		if s := <-statuses; !s.Scanning || s.LibraryID != f.lib.ID {
			t.Errorf("got %+v, want scanning", s)
		}
		if s := <-statuses; s.Scanning || s.Failed || s.LastScan.IsZero() {
			t.Errorf("got %+v, want finished", s)
		}
	}
	scanned()
	if !m.Scan(f.lib.ID) {
		t.Error("the library isn't being looked after")
	}
	scanned()
	m.Start(f.lib) // already started
	if got := m.Status(); len(got) != 1 || got[0].Scanning {
		t.Errorf("status is %+v", got)
	}

	m.Stop(f.lib.ID)
	m.Stop(f.lib.ID)
	if m.Scan(f.lib.ID) || len(m.Status()) != 0 {
		t.Error("still looked after once stopped")
	}
	f.must(f.store.DeleteLibrary(ctx, f.lib.ID))
	if libs, err := f.store.Libraries(ctx); err != nil || len(libs) != 0 || f.search("one") != 0 {
		t.Errorf("left behind: %v, %v", libs, err)
	}
}

func TestManagerStoppedWhileStarting(t *testing.T) {
	f := newFixture(t, media.Music)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (&Manager{Scanner: f.scan, Interval: time.Hour}).Run(ctx); err != nil {
		t.Errorf("got %v", err)
	}
}

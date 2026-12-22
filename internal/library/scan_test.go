package library

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// fakeProber treats a file's text as its title tag. "broken" is unreadable.
type fakeProber struct {
	mu     sync.Mutex
	probed []string
	during func(path string) // called while a file is being read
	err    error
}

func (p *fakeProber) Probe(ctx context.Context, path string, kind media.Kind) (*media.Info, error) {
	p.mu.Lock()
	p.probed = append(p.probed, filepath.Base(path))
	p.mu.Unlock()
	data, err := os.ReadFile(path)
	if p.during != nil {
		p.during(path)
	}
	switch {
	case p.err != nil:
		return nil, p.err
	case err != nil:
		return nil, &probe.UnreadableError{Err: err}
	case string(data) == "broken":
		return nil, &probe.UnreadableError{Err: errors.New("broken")}
	}
	return &media.Info{Tags: map[string]string{"title": string(data), "artist": "Artist", "album": "Album"}}, nil
}

type fixture struct {
	t      *testing.T
	root   string
	store  *store.Store
	lib    store.Library
	prober *fakeProber
	scan   *Scanner
}

func newFixture(t *testing.T, kind media.LibraryKind) *fixture {
	t.Helper()
	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{t: t, root: filepath.Join(t.TempDir(), "lib"), store: s, prober: &fakeProber{}}
	if err := os.Mkdir(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	f.lib, err = s.AddLibrary(t.Context(), store.Library{Name: "test", Kind: kind, Root: f.root})
	if err != nil {
		t.Fatal(err)
	}
	f.scan = &Scanner{Store: s, Prober: f.prober, Log: slog.New(slog.DiscardHandler), Settle: -1}
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(name, content string) {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	f.must(os.MkdirAll(filepath.Dir(path), 0o755))
	f.must(os.WriteFile(path, []byte(content), 0o644))
}

func (f *fixture) rename(from, to string) {
	f.t.Helper()
	f.must(os.MkdirAll(filepath.Dir(filepath.Join(f.root, to)), 0o755))
	f.must(os.Rename(filepath.Join(f.root, from), filepath.Join(f.root, to)))
}

// run scans and checks the summary and which files were probed.
func (f *fixture) run(want Summary, probed ...string) {
	f.t.Helper()
	f.prober.probed = nil
	got, err := f.scan.Scan(f.t.Context(), f.lib, func(string) {})
	f.must(err)
	if got != want {
		f.t.Errorf("summary is %+v, want %+v", got, want)
	}
	slices.Sort(f.prober.probed)
	if !slices.Equal(f.prober.probed, probed) {
		f.t.Errorf("probed %v, want %v", f.prober.probed, probed)
	}
}

// ids maps the path of each present file to its item.
func (f *fixture) ids() map[string]int64 {
	f.t.Helper()
	files, err := f.store.Files(f.t.Context(), f.lib.ID)
	f.must(err)
	ids := map[string]int64{}
	for _, file := range files {
		if !file.Missing {
			ids[file.Path] = file.ItemID
		}
	}
	return ids
}

func (f *fixture) wantIDs(want map[string]int64) {
	f.t.Helper()
	if got := f.ids(); !maps.Equal(got, want) {
		f.t.Errorf("items are %v, want %v", got, want)
	}
}

func (f *fixture) search(text string) int {
	f.t.Helper()
	items, err := f.store.Search(f.t.Context(), text, store.Page{})
	f.must(err)
	return len(items)
}

func (f *fixture) containers(kind store.ContainerKind) []string {
	f.t.Helper()
	list, err := f.store.Containers(f.t.Context(), f.lib.ID, kind, store.Page{})
	f.must(err)
	var titles []string
	for _, c := range list {
		titles = append(titles, c.Title)
	}
	return titles
}

func TestSecondScanProbesNothing(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	f.write("sub/b.mp3", "two")
	f.write("bad.mp3", "broken")
	f.write("notes.txt", "x")
	f.write("film.mkv", "wrong kind of library")
	f.write(".hidden.mp3", "x")
	f.write("@eaDir/c.mp3", "x")
	f.run(Summary{Added: 3, Unreadable: 1}, "a.mp3", "b.mp3", "bad.mp3")
	f.run(Summary{Unchanged: 3})

	counts, err := f.store.Counts(t.Context(), f.lib.ID)
	f.must(err)
	if want := (store.LibraryCounts{Items: 2, Unreadable: 1}); counts != want {
		t.Errorf("got %+v, want %+v", counts, want)
	}
}

func TestMovesKeepIDs(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("Old/a.mp3", "one")
	f.write("Old/b.mp3", "two")
	f.write("swap1.mp3", "left side")
	f.write("swap2.mp3", "right")
	f.write("bad.mp3", "broken")
	f.run(Summary{Added: 5, Unreadable: 1}, "a.mp3", "b.mp3", "bad.mp3", "swap1.mp3", "swap2.mp3")
	before := f.ids()

	f.rename("Old", "New/Deeper")
	f.rename("swap1.mp3", "tmp")
	f.rename("swap2.mp3", "swap1.mp3")
	f.rename("tmp", "swap2.mp3")
	f.rename("bad.mp3", "worse.mp3")
	f.run(Summary{Moved: 5})
	f.wantIDs(map[string]int64{
		"New/Deeper/a.mp3": before["Old/a.mp3"], "New/Deeper/b.mp3": before["Old/b.mp3"],
		"swap1.mp3": before["swap2.mp3"], "swap2.mp3": before["swap1.mp3"], "worse.mp3": 0,
	})
	root, err := f.store.Containers(t.Context(), f.lib.ID, store.Folder, store.Page{})
	f.must(err)
	top, err := f.store.Browse(t.Context(), root[0].ID, store.Page{})
	f.must(err)
	// "Old" has gone, and the unreadable file isn't counted.
	if len(root) != 1 || len(top.Containers) != 1 || top.Containers[0].Title != "New" || len(top.Items) != 2 || top.Total != 3 {
		t.Errorf("the top folder %v holds %+v", root, top)
	}
	f.run(Summary{Unchanged: 5})
}

func TestRenamingOverAnotherFileFollowsTheContent(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	f.write("b.mp3", "second")
	f.run(Summary{Added: 2}, "a.mp3", "b.mp3")
	b := f.ids()["b.mp3"]
	f.rename("b.mp3", "a.mp3")
	f.run(Summary{Moved: 1, Missing: 1})
	f.wantIDs(map[string]int64{"a.mp3": b})
}

func TestNewContentKeepsID(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "before")
	f.run(Summary{Added: 1}, "a.mp3")
	ids := f.ids()

	f.write("a.mp3", "after it changed")
	f.run(Summary{Updated: 1}, "a.mp3")
	f.wantIDs(ids)
	if f.search("before") != 0 || f.search("changed") != 1 {
		t.Error("the search index wasn't updated")
	}

	f.write("a.mp3", "broken")
	f.run(Summary{Updated: 1, Unreadable: 1}, "a.mp3")
	f.wantIDs(ids)
	if f.search("changed") != 0 {
		t.Error("an unreadable file is still offered")
	}
	f.write("a.mp3", "repaired")
	f.run(Summary{Updated: 1}, "a.mp3")
	f.wantIDs(ids)

	// Only the date changed, as after restoring a backup.
	f.must(os.Chtimes(filepath.Join(f.root, "a.mp3"), time.Now(), time.Now().Add(-time.Hour)))
	f.run(Summary{Unchanged: 1})
	f.run(Summary{Unchanged: 1})
}

func TestIdenticalFilesAreNotGuessed(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "same")
	f.write("b.mp3", "same")
	f.run(Summary{Added: 2}, "a.mp3", "b.mp3")
	before := f.ids()

	// A copy is a new item, not a move, while the original is still there.
	f.write("copy.mp3", "same")
	f.run(Summary{Unchanged: 2, Added: 1}, "copy.mp3")

	f.rename("a.mp3", "c.mp3")
	f.rename("b.mp3", "d.mp3")
	f.run(Summary{Unchanged: 1, Added: 2, Missing: 2}, "c.mp3", "d.mp3")
	for path, id := range f.ids() {
		if path != "copy.mp3" && (id == before["a.mp3"] || id == before["b.mp3"]) {
			t.Errorf("%s was guessed to be item %d", path, id)
		}
	}
}

func TestUnmountedDriveLosesNothing(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("x/a.mp3", "one")
	f.write("b.mp3", "two")
	f.run(Summary{Added: 2}, "a.mp3", "b.mp3")
	ids := f.ids()
	folders, err := f.store.Containers(t.Context(), f.lib.ID, store.Folder, store.Page{})
	f.must(err)
	away := f.root + "-away"

	for _, mountPoint := range []string{"gone", "empty"} {
		f.must(os.Rename(f.root, away))
		if mountPoint == "empty" {
			f.must(os.Mkdir(f.root, 0o755))
		}
		f.run(Summary{Missing: 2, Unavailable: mountPoint == "gone"})
		f.run(Summary{Unavailable: mountPoint == "gone"})
		if n := f.search("one"); n != 0 || len(f.containers(store.Folder)) != 0 {
			t.Errorf("%s: missing files are still offered", mountPoint)
		}
		if mountPoint == "empty" {
			f.must(os.Remove(f.root))
		}
		f.must(os.Rename(away, f.root))
		f.run(Summary{Restored: 2})
		f.wantIDs(ids)
		again, err := f.store.Containers(t.Context(), f.lib.ID, store.Folder, store.Page{})
		f.must(err)
		if !slices.Equal(again, folders) {
			t.Errorf("%s: folders were %v, now %v", mountPoint, folders, again)
		}
	}
}

func TestMissingFileCanReturnElsewhere(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	f.run(Summary{Added: 1}, "a.mp3")
	id := f.ids()["a.mp3"]
	aside := filepath.Join(t.TempDir(), "a")
	f.must(os.Rename(filepath.Join(f.root, "a.mp3"), aside))
	f.run(Summary{Missing: 1})
	f.must(os.Rename(aside, filepath.Join(f.root, "z.mp3")))
	f.run(Summary{Moved: 1})
	f.wantIDs(map[string]int64{"z.mp3": id})
}

func TestUnreadableFolderIsNotMissing(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("permissions don't apply")
	}
	f := newFixture(t, media.Music)
	f.write("locked/a.mp3", "one")
	f.write("b.mp3", "two")
	f.run(Summary{Added: 2}, "a.mp3", "b.mp3")
	ids := f.ids()
	locked := filepath.Join(f.root, "locked")
	f.must(os.Chmod(locked, 0))
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	f.run(Summary{Unchanged: 1})
	f.wantIDs(ids)
}

func TestSymlinksAreIgnored(t *testing.T) {
	f := newFixture(t, media.Music)
	outside := filepath.Join(t.TempDir(), "secret.mp3")
	f.must(os.WriteFile(outside, []byte("secret"), 0o644))
	if err := os.Symlink(outside, filepath.Join(f.root, "link.mp3")); err != nil {
		t.Skip(err)
	}
	f.must(os.Symlink(f.root, filepath.Join(f.root, "loop")))
	f.run(Summary{})
}

func TestFilesStillBeingWrittenWait(t *testing.T) {
	f := newFixture(t, media.Music)
	f.scan.Settle = 0 // the real delay
	f.write("a.mp3", "partial")
	f.run(Summary{Unsettled: 1})
	old := time.Now().Add(-time.Minute)
	f.must(os.Chtimes(filepath.Join(f.root, "a.mp3"), old, old))
	f.write("future.mp3", "wrong clock")
	ahead := time.Now().Add(24 * time.Hour)
	f.must(os.Chtimes(filepath.Join(f.root, "future.mp3"), ahead, ahead))
	f.run(Summary{Added: 2}, "a.mp3", "future.mp3")

	// Changing while it's read, whatever its date said.
	f.scan.Settle = -1
	f.write("b.mp3", "start")
	f.prober.during = func(path string) { f.write("b.mp3", "start and more") }
	f.run(Summary{Unchanged: 2, Unsettled: 1}, "b.mp3")
	f.prober.during = nil
	f.run(Summary{Unchanged: 2, Added: 1}, "b.mp3")
}

func TestProberFailureStopsTheScan(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("a.mp3", "one")
	f.prober.err = fs.ErrPermission // ffprobe can't be run
	if _, err := f.scan.Scan(t.Context(), f.lib, func(string) {}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("got %v", err)
	}
	f.prober.err = context.DeadlineExceeded // one slow file
	f.run(Summary{Unsettled: 1}, "a.mp3")
	f.prober.err = nil
	f.run(Summary{Added: 1}, "a.mp3")
}

func TestInterruptedScanCarriesOn(t *testing.T) {
	f := newFixture(t, media.Music)
	const files = batchSize * 4
	for i := range files {
		f.write(strings.Repeat("x", i+1)+".mp3", strings.Repeat("y", i+1))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.prober.during = func(string) {
		f.prober.mu.Lock()
		defer f.prober.mu.Unlock()
		if len(f.prober.probed) >= files*3/4 {
			cancel()
		}
	}
	if _, err := f.scan.Scan(ctx, f.lib, func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	f.prober.during = nil
	saved := len(f.ids())
	if saved == 0 || saved == files {
		t.Fatalf("%d of %d files were saved", saved, files)
	}
	f.prober.probed = nil
	sum, err := f.scan.Scan(t.Context(), f.lib, func(string) {})
	f.must(err)
	if want := (Summary{Unchanged: saved, Added: files - saved}); sum != want {
		t.Errorf("got %+v, want %+v", sum, want)
	}
}

func TestSidecarArtwork(t *testing.T) {
	f := newFixture(t, media.Music)
	f.write("x/a.mp3", "one")
	f.run(Summary{Added: 1}, "a.mp3")
	sidecar := func() string {
		file, _, err := f.store.ItemFile(t.Context(), f.ids()["x/a.mp3"])
		f.must(err)
		return file.Sidecar
	}
	f.write("x/Folder.JPG", "picture")
	f.run(Summary{Unchanged: 1})
	if got := sidecar(); got != "x/Folder.JPG" {
		t.Errorf("got %q", got)
	}
	f.write("x/A.png", "picture")
	f.run(Summary{Unchanged: 1})
	if got := sidecar(); got != "x/A.png" {
		t.Errorf("a picture named after the file should win, got %q", got)
	}
}

func TestSamplesLandInTheRightPlace(t *testing.T) {
	samples := testmedia.Dir(t)
	copies := func(f *fixture, files map[string]string) {
		for from, to := range files {
			data, err := os.ReadFile(filepath.Join(samples, from))
			f.must(err)
			f.write(to, string(data))
		}
		f.scan.Prober = probe.Prober{Program: "ffprobe"}
	}

	t.Run("music", func(t *testing.T) {
		f := newFixture(t, media.Music)
		copies(f, map[string]string{"tone.flac": "a.flac", "tone.mp3": "b.mp3", "tone.opus": "c.opus"})
		f.run(Summary{Added: 3})
		if got := f.containers(store.Artist); !slices.Equal(got, []string{"Björk Example"}) {
			t.Errorf("artists are %v", got)
		}
		albums, err := f.store.Containers(t.Context(), f.lib.ID, store.Album, store.Page{})
		f.must(err)
		if len(albums) != 1 {
			t.Fatalf("albums are %v", albums)
		}
		tracks, err := f.store.ContainerItems(t.Context(), albums[0].ID, store.Page{})
		f.must(err)
		if len(tracks) != 2 || tracks[0].Title != "Test Tone & Friends" || tracks[0].Year != 2026 || tracks[0].Track != 1 {
			t.Errorf("tracks are %+v", tracks)
		}
		if f.search("bjork tone") != 2 || f.search("c") != 1 {
			t.Error("search didn't find the tracks")
		}
	})
	t.Run("videos", func(t *testing.T) {
		f := newFixture(t, media.Videos)
		copies(f, map[string]string{
			"h264-aac.mp4": "Show/Season 1/Show.S01E02.mp4", "h264-ac3.mkv": "Show/Season 1/Show.S01E01.mkv",
			"vfr.mp4": "Film (2001).mp4", "empty.mp4": "empty.mp4", "disguised-playlist.avi": "trap.avi", "mpeg2-ac3.ts": "mpeg2-ac3.ts",
		})
		f.run(Summary{Added: 6, Unreadable: 2})
		series, err := f.store.Containers(t.Context(), f.lib.ID, store.Series, store.Page{})
		f.must(err)
		seasons, err := f.store.Children(t.Context(), series[0].ID, store.Page{})
		f.must(err)
		episodes, err := f.store.ContainerItems(t.Context(), seasons[0].ID, store.Page{})
		f.must(err)
		if len(episodes) != 2 || *episodes[0].Episode != 1 || *episodes[1].Episode != 2 || *episodes[0].Season != 1 {
			t.Errorf("episodes are %+v", episodes)
		}
	})
	t.Run("photos", func(t *testing.T) {
		f := newFixture(t, media.Photos)
		copies(f, map[string]string{"photo-turned.jpg": "a.jpg", "photo.png": "b.png", "h264-aac.mp4": "c.mp4"})
		f.run(Summary{Added: 3})
		thisMonth := time.Now().Format("January 2006")
		if got := f.containers(store.Month); !slices.Contains(got, "July 2024") || !slices.Contains(got, thisMonth) {
			t.Errorf("months are %v", got)
		}
	})
}

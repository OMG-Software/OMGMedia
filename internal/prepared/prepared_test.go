package prepared

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// fixture is a library of films that few devices play, and a manager that's only
// running if start was called.
type fixture struct {
	*Manager
	t    *testing.T
	root string
	lib  store.Library
	scan *library.Scanner
	used []string // full paths of files that are being played
}

func newFixture(t *testing.T, change func(*Config)) *fixture {
	t.Helper()
	return newFixtureWith(t, "ffmpeg", change)
}

func newFixtureWith(t *testing.T, program string, change func(*Config)) *fixture {
	t.Helper()
	testmedia.Needed(t)
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug}))
	db, err := store.Open(t.Context(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	convert, err := transcode.New(transcode.Config{
		FFmpeg: program, FFprobe: "ffprobe", Dir: filepath.Join(dir, "transcode"), DiskLimit: 1 << 30, MaxJobs: 2, Encoder: transcode.Software, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- convert.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	prober := probe.Prober{Program: "ffprobe"}
	f := &fixture{t: t, root: filepath.Join(dir, "films"), scan: &library.Scanner{Store: db, Prober: prober, Log: log, Settle: -1}}
	f.must(os.Mkdir(f.root, 0o700))
	f.lib, err = db.AddLibrary(t.Context(), store.Library{Name: "Films", Kind: media.Videos, Root: f.root, DLNAVisible: true})
	f.must(err)
	c := Config{
		Store: db, Convert: convert, Prober: prober, Folder: Folder{Path: filepath.Join(dir, "copies")}, Limit: 1 << 30, Log: log,
		Using: func(file string) []string {
			if slices.Contains(f.used, file) {
				return []string{"played by a test"}
			}
			return nil
		},
	}
	if change != nil {
		change(&c)
	}
	f.Manager = New(c)
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// film adds a film with DTS sound, which only a few devices play.
func (f *fixture) film(name string, seconds int) store.File {
	f.t.Helper()
	testmedia.Clock(f.t, filepath.Join(f.root, name), seconds, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2", "-ac", "2")
	f.rescan()
	return f.file(name)
}

func (f *fixture) rescan() {
	f.t.Helper()
	_, err := f.scan.Scan(f.t.Context(), f.lib, func(string) {})
	f.must(err)
	f.Look()
}

func (f *fixture) file(name string) store.File {
	f.t.Helper()
	all, err := f.Store.Files(f.t.Context(), f.lib.ID)
	f.must(err)
	for _, file := range all {
		if file.Path == name {
			full, err := f.Store.File(f.t.Context(), file.ID)
			f.must(err)
			return full
		}
	}
	f.t.Fatalf("there's no %s", name)
	return store.File{}
}

func (f *fixture) ask(file store.File) {
	f.t.Helper()
	info, err := f.Store.FileInfo(f.t.Context(), file.ID)
	f.must(err)
	f.must(f.Ask(f.t.Context(), file, media.Video, info))
}

// work does all that there is to do.
func (f *fixture) work() {
	f.t.Helper()
	for range 20 {
		if f.turn(f.t.Context()) != 0 {
			return
		}
	}
	f.t.Fatal("there's no end to it")
}

// state returns what's known about a copy, or "".
func (f *fixture) state(file store.File) store.PreparedState {
	f.t.Helper()
	p, err := f.Store.Prepared(f.t.Context(), file.ID)
	if errors.Is(err, store.ErrNotFound) {
		return ""
	}
	f.must(err)
	return p.State
}

func (f *fixture) want(file store.File, state store.PreparedState) {
	f.t.Helper()
	if got := f.state(file); got != state {
		p, _ := f.Store.Prepared(f.t.Context(), file.ID)
		f.t.Errorf("the copy of %s is %q, want %q: %+v, %q", file.Path, got, state, p, f.Note(p.ID))
	}
}

// copies lists our files in the folder.
func (f *fixture) copies() (all []string) {
	f.t.Helper()
	entries, err := os.ReadDir(f.Folder.Path)
	f.must(err)
	for _, e := range entries {
		if e.Name() != marker {
			all = append(all, e.Name())
		}
	}
	return all
}

func (f *fixture) wantCopies(n int) {
	f.t.Helper()
	if all := f.copies(); len(all) != n {
		f.t.Errorf("there are %v, want %d", all, n)
	}
}

func TestCopy(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a film.mkv", 6)
	before, err := os.ReadFile(filepath.Join(f.root, "a film.mkv"))
	f.must(err)
	f.work()
	f.want(film, "") // nobody has played it
	f.ask(film)
	f.want(film, store.CopyWaiting)
	f.work()
	f.want(film, store.CopyReady)
	f.wantCopies(1)

	film = f.file("a film.mkv")
	c := film.Copy
	if c == nil || !c.PictureKept || c.Sound != 1 || c.Folder != f.Folder.Path || !ourName.MatchString(c.Name) || c.Info.Duration < 5900*time.Millisecond {
		t.Fatalf("got %+v", c)
	}
	if u := f.Ready(c); u == nil || u.Container != media.MP4 || u.Sound != 1 || !u.PictureKept {
		t.Errorf("got %+v", u)
	}
	st, err := f.Status(t.Context())
	if err != nil || !st.On || st.Problem != "" || st.Ready != 1 || st.Used != c.Size || st.Waiting != 0 || st.Making != nil {
		t.Errorf("got %+v, %v", st, err)
	}
	after, err := os.ReadFile(filepath.Join(f.root, "a film.mkv"))
	if err != nil || !slices.Equal(before, after) {
		t.Error("the original isn't what it was", err)
	}
	if entries, _ := os.ReadDir(f.root); len(entries) != 1 {
		t.Errorf("the library has %v", entries)
	}

	// Another name, or no file for a while, makes no difference.
	f.must(os.Mkdir(filepath.Join(f.root, "sub"), 0o700))
	f.must(os.Rename(filepath.Join(f.root, "a film.mkv"), filepath.Join(f.root, "sub", "other.mkv")))
	f.rescan()
	f.work()
	moved := f.file("sub/other.mkv")
	if moved.ID != film.ID || moved.Copy == nil || moved.Copy.ID != c.ID {
		t.Errorf("after a rename: %+v", moved)
	}
	f.must(os.Rename(filepath.Join(f.root, "sub", "other.mkv"), filepath.Join(f.root, "..", "away.mkv")))
	f.rescan()
	f.work()
	f.wantCopies(1)
	f.must(os.Rename(filepath.Join(f.root, "..", "away.mkv"), filepath.Join(f.root, "sub", "other.mkv")))
	f.rescan()
	f.work()
	if f.Ready(f.file("sub/other.mkv").Copy) == nil {
		t.Error("the copy was gone when the film came back")
	}

	// Other content needs another copy.
	changed := f.film("sub/other.mkv", 8)
	if changed.Copy != nil {
		t.Error("the copy of the old content is still used")
	}
	f.work()
	f.wantCopies(0)
	f.want(changed, "")

	// Nothing stays of a library that's gone.
	f.ask(changed)
	f.work()
	f.wantCopies(1)
	f.must(f.Store.DeleteLibrary(t.Context(), f.lib.ID))
	f.Look()
	f.work()
	f.wantCopies(0)
}

func TestModes(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a.mkv", 4)
	testmedia.Clock(t, filepath.Join(f.root, "fine.mp4"), 4, "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-c:a", "aac")
	f.rescan()
	fine := f.file("fine.mp4")
	missed := func(file store.File, caps playback.Capabilities) {
		t.Helper()
		info, err := f.Store.FileInfo(t.Context(), file.ID)
		f.must(err)
		what := playback.Media{Kind: media.Video, Container: media.Container(file.Path, info), Info: info}
		f.Missed(t.Context(), file, what, caps, playback.Preferences{Outputs: []string{media.HLS}})
	}
	mode := func(m store.PrepareMode) {
		t.Helper()
		f.must(f.Store.SetPrepare(t.Context(), f.lib.ID, m))
		f.LeaveLibrary(f.lib.ID)
	}
	missed(fine, playback.Browser)
	f.want(fine, "") // a copy would be no better
	mode(store.PrepareOff)
	missed(film, playback.Browser)
	f.want(film, "")
	mode(store.PreparePlayed)
	f.work()
	f.want(film, "")
	missed(film, playback.Browser)
	f.want(film, store.CopyWaiting)
	mode(store.PrepareOff)
	f.work()
	f.want(film, "")
	mode(store.PrepareAll)
	f.work()
	f.want(film, store.CopyReady)
	f.want(fine, "")
	mode(store.PrepareOff)
	f.work()
	f.want(film, store.CopyReady) // no more are made, but it's still of use

	// What an admin deletes stays away until someone plays it.
	mode(store.PrepareAll)
	f.must(f.Delete(t.Context(), film.ID))
	f.work()
	f.want(film, store.CopyDeleted)
	f.wantCopies(0)
	missed(film, playback.Browser)
	f.work()
	f.want(film, store.CopyReady)

	if err := f.Ask(t.Context(), fine, media.Video, f.infoOf(fine)); err != ErrNotNeeded {
		t.Errorf("a film that plays everywhere: %v", err)
	}
	f.Limit = 0
	if err := f.Ask(t.Context(), film, media.Video, f.infoOf(film)); err != ErrOff {
		t.Errorf("no room for any: %v", err)
	}
}

func (f *fixture) infoOf(file store.File) *media.Info {
	f.t.Helper()
	info, err := f.Store.FileInfo(f.t.Context(), file.ID)
	f.must(err)
	return info
}

// TestCrashes pulls the plug at each step, and starts again.
func TestCrashes(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a.mkv", 4)
	theirs := []string{"holiday.mp4", "omgmedia-notes.mp4", namePrefix + strings.Repeat("a", 26) + ".mkv"}
	for _, step := range []string{"converted", "indexed", "checked", "renamed"} {
		f.ask(film)
		f.crash = func(at string) bool { return at == step }
		f.turn(t.Context())
		f.want(film, store.CopyWaiting)
		if n := len(f.copies()); n == 0 {
			t.Errorf("%s: it didn't leave anything behind, so this proves nothing", step)
		}
		for _, name := range theirs {
			f.must(os.WriteFile(filepath.Join(f.Folder.Path, name), []byte("theirs"), 0o600))
		}
		stale := filepath.Join(f.Folder.Path, newName()+unchecked)
		f.must(os.WriteFile(stale, nil, 0o600))

		f.Manager = New(f.Config) // as after a restart
		if p, err := f.Store.Prepared(t.Context(), film.ID); err != nil || p.Attempts != 1 {
			t.Errorf("%s: %+v, %v", step, p, err)
		}
		f.work()
		f.want(film, store.CopyReady)
		if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: what an earlier one left is still there", step)
		}
		for _, name := range theirs {
			f.must(os.Remove(filepath.Join(f.Folder.Path, name))) // so it was still there
		}
		f.wantCopies(1)
		if f.Ready(f.file("a.mkv").Copy) == nil {
			t.Errorf("%s: the copy can't be used", step)
		}
		f.must(f.Delete(t.Context(), film.ID))
		f.wantCopies(0)
	}

	// A film that brings the server down each time is left alone.
	f.ask(film)
	for range maxCrashes {
		f.crash = func(string) bool { return true }
		f.turn(t.Context())
		f.Manager = New(f.Config)
	}
	f.work()
	f.want(film, store.CopyFailed)
	f.wantCopies(0)
	f.ask(film) // but someone may insist
	f.work()
	f.want(film, store.CopyReady)
}

func TestBadFilms(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a.mkv", 20)
	// The first half is fine, and the rest has never arrived.
	path := filepath.Join(f.root, "a.mkv")
	data, err := os.ReadFile(path)
	f.must(err)
	stat, err := os.Stat(path)
	f.must(err)
	clear(data[len(data)/2:])
	f.must(os.WriteFile(path, data, 0o600))
	f.must(os.Chtimes(path, time.Time{}, stat.ModTime())) // so that nobody has noticed
	f.ask(film)
	f.work()
	f.want(film, store.CopyFailed)
	f.wantCopies(0)
	p, err := f.Store.Prepared(t.Context(), film.ID)
	if err != nil || !strings.Contains(p.Error, "damaged") {
		t.Errorf("got %+v, %v", p, err)
	}
	f.Look()
	f.work()
	f.want(film, store.CopyFailed)

	// This one isn't what the last scan saw, which says nothing about the film.
	other := f.film("b.mkv", 4)
	f.must(os.WriteFile(filepath.Join(f.root, "b.mkv"), []byte("something else"), 0o600))
	f.ask(other)
	f.work()
	f.want(other, store.CopyWaiting)
	if p, err := f.Store.Prepared(t.Context(), other.ID); err != nil || p.Attempts != 0 || f.Note(p.ID) == "" {
		t.Errorf("got %+v, %v, %q", p, err, f.Note(p.ID))
	}
}

// There can be a quota, which nobody tells us about beforehand. That isn't the
// film's fault, but trying for ever would be no use either.
func TestDriveIsFull(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip(err)
	}
	script := filepath.Join(t.TempDir(), "ffmpeg")
	full := script + ".full" // while it's there, so is the quota
	if err := errors.Join(os.WriteFile(full, nil, 0o600), os.WriteFile(script, []byte(`#!/bin/sh
case "$*" in *faststart*) if [ -e "`+full+`" ]; then echo "Error writing trailer: Disk quota exceeded" >&2; exit 134; fi;; esac
exec "`+real+`" "$@"
`), 0o700)); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, script, nil)
	film := f.film("a.mkv", 4)
	f.ask(film)
	f.work()
	f.want(film, store.CopyWaiting)
	if p, err := f.Store.Prepared(t.Context(), film.ID); err != nil || f.Note(p.ID) != noRoom {
		t.Errorf("got %+v, %v, %q", p, err, f.Note(p.ID))
	}
	f.wantCopies(0)
	f.Look()
	f.work()
	f.want(film, store.CopyFailed)
	if p, err := f.Store.Prepared(t.Context(), film.ID); err != nil || !strings.Contains(p.Error, "room") {
		t.Errorf("got %+v, %v", p, err)
	}
	// Once there is, someone can have it tried again.
	f.must(os.Remove(full))
	f.ask(film)
	f.work()
	f.want(film, store.CopyReady)
}

func TestFolderOnADrive(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a.mkv", 4)
	f.ask(film)
	f.work()
	film = f.file("a.mkv")
	away := f.Folder.Path + "-away"
	f.must(os.Rename(f.Folder.Path, away))
	f.must(os.Mkdir(f.Folder.Path, 0o700)) // the empty folder that a drive is mounted on
	if f.Ready(film.Copy) != nil {
		t.Error("a copy that isn't there can be played")
	}
	other := f.film("b.mkv", 4)
	f.ask(other)
	if f.turn(t.Context()) == 0 {
		t.Error("it goes on without the drive")
	}
	if st, err := f.Status(t.Context()); err != nil || !strings.Contains(st.Problem, "connected") {
		t.Errorf("got %+v, %v", st, err)
	}
	if entries, _ := os.ReadDir(f.Folder.Path); len(entries) > 0 {
		t.Errorf("it wrote %v where the drive should be", entries)
	}
	f.want(film, store.CopyReady)
	f.want(other, store.CopyWaiting)
	if f.Usable(film.Copy) != nil {
		t.Error("a copy that isn't there is offered")
	}
	if err := f.Delete(t.Context(), film.ID); err == nil {
		t.Error("a copy that isn't there can be deleted")
	}
	f.must(os.Remove(f.Folder.Path))
	f.must(os.Rename(away, f.Folder.Path))
	f.work()
	f.want(film, store.CopyReady)
	f.want(other, store.CopyReady)
	if f.Ready(f.file("a.mkv").Copy) == nil {
		t.Error("the drive is back, but not the copy")
	}

	// If it never comes back, one can start anew.
	f.must(os.RemoveAll(f.Folder.Path)) // our own temporary folder
	f.Look()
	f.turn(t.Context())
	if n, _, err := f.DeleteAll(t.Context()); n != 2 || err != nil {
		t.Errorf("forgot %d, %v", n, err)
	}
	f.work()
	if st, err := f.Status(t.Context()); err != nil || st.Problem != "" || st.Ready != 0 {
		t.Errorf("got %+v, %v", st, err)
	}

	// Copies that somebody deletes by hand are forgotten.
	f.ask(film)
	f.work()
	f.must(os.Remove(filepath.Join(f.Folder.Path, f.copies()[0])))
	if f.Ready(f.file("a.mkv").Copy) != nil {
		t.Error("a copy that's gone can be played")
	}
	f.work()
	f.want(film, "")
}

func TestNewFolder(t *testing.T) {
	f := newFixture(t, nil)
	film := f.film("a.mkv", 4)
	f.ask(film)
	f.work()
	old := f.Folder.Path
	c := f.Config
	c.Folder.Path = old + "2"
	f.Manager = New(c)
	f.work()
	f.wantCopies(0)
	f.want(film, "")
	if entries, _ := os.ReadDir(old); len(entries) != 1 || entries[0].Name() != marker {
		t.Errorf("left in the old folder: %v", entries)
	}
}

func TestRoom(t *testing.T) {
	f := newFixture(t, nil)
	a, b, c := f.film("a.mkv", 4), f.film("b.mkv", 5), f.film("c.mkv", 6)
	for _, film := range []store.File{a, b} {
		f.ask(film)
		f.work()
	}
	used, _, err := f.Store.CopySize(t.Context())
	f.must(err)
	f.Limit = used + 1000 // no room for a third

	// A library may not push others out.
	f.must(f.Store.SetPrepare(t.Context(), f.lib.ID, store.PrepareAll))
	f.Look()
	f.work()
	f.want(c, store.CopyWaiting)
	if p, _ := f.Store.Prepared(t.Context(), c.ID); f.Note(p.ID) == "" {
		t.Error("nobody is told why")
	}
	f.wantCopies(2)

	// But someone who asks may, unless they're being played.
	f.used = []string{Path(f.file("a.mkv").Copy), Path(f.file("b.mkv").Copy)}
	f.ask(c)
	f.work()
	f.want(c, store.CopyWaiting)
	f.wantCopies(2)
	f.used = f.used[:1]
	f.Look()
	f.work()
	f.want(c, store.CopyReady)
	f.want(a, store.CopyReady)
	if f.state(b) == store.CopyReady {
		t.Error("the copy that made room is still there")
	}

	// One that was played a moment ago stays as well.
	f.used = nil
	f.Played(t.Context(), f.file("a.mkv").Copy)
	f.Limit = 1000
	f.Look()
	f.work()
	f.want(a, store.CopyReady)
	if f.state(c) == store.CopyReady {
		t.Error("the limit is lower, but nothing went")
	}

	// The drive counts too.
	f.Limit, f.Leave = 1<<40, 1<<60
	f.ask(b)
	f.work()
	f.want(b, store.CopyWaiting)
	f.Leave = 0
	f.Look()
	f.work()
	f.want(b, store.CopyReady)
}

func TestDeleteWhilePlaying(t *testing.T) {
	f := newFixture(t, nil)
	a, b := f.film("a.mkv", 4), f.film("b.mkv", 5)
	f.ask(a)
	f.ask(b)
	f.work()
	f.used = []string{Path(f.file("a.mkv").Copy)}
	if err := f.Delete(t.Context(), a.ID); err != ErrInUse {
		t.Errorf("got %v", err)
	}
	if n, busy, err := f.DeleteAll(t.Context()); n != 1 || busy != 1 || err != nil {
		t.Errorf("deleted %d, with %d in use, %v", n, busy, err)
	}
	f.want(a, store.CopyReady)
	f.want(b, store.CopyDeleted)
	// Not even if the film changes, until it has ended.
	f.film("a.mkv", 7)
	f.work()
	f.wantCopies(1)
	f.used = nil
	f.Look()
	f.work()
	f.wantCopies(0)
}

// start runs the manager until the test ends or stop is called.
func (f *fixture) start() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Run(ctx) }()
	stop = func() { cancel(); <-done }
	f.t.Cleanup(stop)
	return stop
}

func (f *fixture) eventually(what string, ok func() bool) {
	f.t.Helper()
	deadline := time.After(time.Minute)
	for !ok() {
		select {
		case <-deadline:
			f.t.Fatalf("never: %s", what)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestStopping(t *testing.T) {
	f := newFixture(t, nil)
	// This one takes a while, as the picture has to be converted.
	testmedia.Clock(t, filepath.Join(f.root, "long.avi"), 900, "-c:v", "mpeg4", "-q:v", "2", "-c:a", "libmp3lame")
	f.rescan()
	film := f.file("long.avi")
	path := filepath.Join(f.root, "long.avi")
	making := func() bool {
		st, err := f.Status(f.t.Context())
		f.must(err)
		return st.Making != nil && st.Making.Reached > 0
	}
	f.ask(film)
	stop := f.start()
	f.eventually("it begins", making)
	began := time.Now()
	stop()
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("stopping took %s", took)
	}
	f.wantCopies(0)
	if p, err := f.Store.Prepared(t.Context(), film.ID); err != nil || p.State != store.CopyWaiting || p.Attempts != 0 {
		t.Errorf("got %+v, %v", p, err)
	}

	// It carries on after a restart. Then someone moves the film.
	f.Manager = New(f.Config)
	f.start()
	f.eventually("it begins again", making)
	f.LetGo(path, false)
	if st, _ := f.Status(t.Context()); st.Making != nil {
		t.Errorf("still making %+v", st.Making)
	}
	f.wantCopies(0)
	f.must(os.Rename(path, path+".away"))
	f.rescan()
	f.want(film, store.CopyWaiting)
	f.must(os.Rename(path+".away", path))
	f.rescan()
	f.eventually("it begins once more", making)

	// Deleting the copy stops it for good.
	f.must(f.Delete(t.Context(), film.ID))
	f.want(film, store.CopyDeleted)
	f.wantCopies(0)
	f.ask(film)
	f.eventually("someone insists", making)
	if n, busy, err := f.DeleteAll(t.Context()); n != 0 || busy != 0 || err != nil {
		t.Error(n, busy, err)
	}
	f.want(film, store.CopyDeleted)
	if st, _ := f.Status(t.Context()); st.Making != nil || st.Waiting != 0 {
		t.Errorf("got %+v", st)
	}
}

func TestInside(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "films")
	if err := os.MkdirAll(filepath.Join(lib, ".hidden", "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path string
		own  bool
		want bool
	}{
		{lib, false, true},
		{filepath.Join(lib, "copies"), false, true},
		{filepath.Join(lib, "a", "b", "not there"), false, true},
		{filepath.Join(lib, "..", "films", "x"), false, true},
		{filepath.Join(dir, "films2"), false, false},
		{dir, false, false},
		{filepath.Join(lib, ".hidden", "data", "prepared"), false, true},
		{filepath.Join(lib, ".hidden", "data", "prepared"), true, false},
		{filepath.Join(lib, "data", "prepared"), true, true},
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(lib, link); err != nil {
			t.Fatal(err)
		}
		tests = append(tests, struct {
			path string
			own  bool
			want bool
		}{filepath.Join(link, "copies"), false, true})
	}
	for _, tt := range tests {
		if got := (Folder{tt.path, tt.own}).Inside(lib); got != tt.want {
			t.Errorf("%s (own: %v): %v", tt.path, tt.own, got)
		}
	}

	f := newFixture(t, nil)
	f.Folder.Path = filepath.Join(f.root, "copies")
	film := f.film("a.mkv", 4)
	f.ask(film)
	f.work()
	f.want(film, store.CopyWaiting)
	if _, err := os.Stat(f.Folder.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("it made a folder in the library", err)
	}
	if st, err := f.Status(t.Context()); err != nil || !strings.Contains(st.Problem, "inside the library") {
		t.Errorf("got %+v, %v", st, err)
	}
	if !f.Clashes(f.root) || f.Clashes(filepath.Join(f.root, "..", "other")) {
		t.Error("it's wrong about which libraries it would be in")
	}
}

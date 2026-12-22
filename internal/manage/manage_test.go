package manage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// textProber takes a file's text for its artist, so that tests need no real
// media. A file that says "bad" can't be read.
type textProber struct{}

func (textProber) Probe(_ context.Context, path string, kind media.Kind) (*media.Info, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(text), "bad") {
		return nil, &probe.UnreadableError{Err: errors.New("bad")}
	}
	return &media.Info{Format: "test", Duration: time.Hour, Tags: map[string]string{"artist": string(text)},
		Streams: []media.Stream{{Type: media.VideoStream}, {Index: 1, Type: media.AudioStream}}}, nil
}

type fixture struct {
	*Manager
	t    *testing.T
	root string
	lib  store.Library
	scan *library.Scanner
	user store.User
}

func newFixture(t *testing.T, kind media.LibraryKind, files ...string) *fixture {
	t.Helper()
	return newFixtureIn(t, t.TempDir(), kind, files...)
}

func newFixtureIn(t *testing.T, root string, kind media.LibraryKind, files ...string) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	scanner := &library.Scanner{Store: db, Prober: textProber{}, Log: slog.New(slog.DiscardHandler), Settle: -1}
	f := &fixture{t: t, root: root, scan: scanner, Manager: &Manager{
		Store: db, Prober: textProber{}, Log: scanner.Log, MaxUpload: 1 << 30, Libraries: &library.Manager{Scanner: scanner},
	}}
	for _, name := range files {
		f.write(name, name)
	}
	f.lib, err = db.AddLibrary(t.Context(), store.Library{Name: "Test", Kind: kind, Root: f.root, DLNAVisible: true})
	f.must(err)
	f.user, err = db.AddUser(t.Context(), store.User{Name: "Jo", PasswordHash: "x", Role: store.Admin}, true)
	f.must(err)
	f.rescan()
	f.must(f.SetWritable(t.Context(), f.lib.ID, true))
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(name, text string) {
	f.t.Helper()
	full := filepath.Join(f.root, name)
	f.must(os.MkdirAll(filepath.Dir(full), 0o755))
	f.must(os.WriteFile(full, []byte(text), 0o644))
}

// rescan does what the library manager does, and returns what it found.
func (f *fixture) rescan() library.Summary {
	f.t.Helper()
	var err error
	f.lib, err = f.libraryNow()
	f.must(err)
	f.Prepare(f.t.Context(), f.lib)
	sum, err := f.scan.Scan(f.t.Context(), f.lib, func(string) {})
	f.must(err)
	return sum
}

func (f *fixture) libraryNow() (store.Library, error) {
	if f.lib.ID == 0 {
		return f.lib, nil
	}
	return f.Store.Library(f.t.Context(), f.lib.ID)
}

// tree lists the files in the library with their text, apart from the marker.
// The trash's random names are left out.
func (f *fixture) tree() map[string]string {
	f.t.Helper()
	all := map[string]string{}
	f.must(filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), markerPrefix) {
			return err
		}
		name, _ := filepath.Rel(f.root, p)
		name = filepath.ToSlash(name)
		text := "a link"
		if d.Type().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			text = string(data)
		}
		if rest, ok := strings.CutPrefix(name, trashFolder+"/"); ok {
			_, rest, _ = strings.Cut(rest, "/")
			name = "trash:" + rest
		}
		all[name] = text
		return nil
	}))
	return all
}

func (f *fixture) wantTree(want map[string]string) {
	f.t.Helper()
	if got := f.tree(); !maps.Equal(got, want) {
		f.t.Errorf("the library has\n%s\nwant\n%s", show(got), show(want))
	}
}

func show(m map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "  %s: %.40q\n", k, m[k])
	}
	return b.String()
}

// same is the tree when nothing has moved.
func same(names ...string) map[string]string {
	all := map[string]string{}
	for _, n := range names {
		all[n] = n
	}
	return all
}

// item returns the item at a path, or 0.
func (f *fixture) item(name string) int64 {
	f.t.Helper()
	files, err := f.Store.Files(f.t.Context(), f.lib.ID)
	f.must(err)
	for _, file := range files {
		if file.Path == name && !file.Missing {
			return file.ItemID
		}
	}
	return 0
}

func (f *fixture) wantItem(name string, id int64) {
	f.t.Helper()
	if got := f.item(name); got != id {
		f.t.Errorf("%s is item %d, want %d", name, got, id)
	}
}

// unchanged rescans and expects nothing new.
func (f *fixture) unchanged(files int) {
	f.t.Helper()
	if sum := f.rescan(); sum != (library.Summary{Unchanged: files}) {
		f.t.Errorf("the scan afterwards found %+v, want only %d unchanged", sum, files)
	}
}

func (f *fixture) wantKind(what string, err error, want Kind) {
	f.t.Helper()
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != want {
		f.t.Errorf("%s: got %v, want an error of the kind %s", what, err, want)
	}
}

func (f *fixture) trash() []store.Trashed {
	f.t.Helper()
	all, total, err := f.Store.Trash(f.t.Context(), store.Page{})
	if f.must(err); total != len(all) {
		f.t.Errorf("the trash says it has %d things, but lists %d", total, len(all))
	}
	return all
}

func to(folder, name string) Target {
	var t Target
	if folder != "" {
		t.Folder = &folder
	}
	if name != "" {
		t.Name = &name
	}
	return t
}

var film = []string{
	"Film (2020)/Film (2020).mkv", "Film (2020)/Film (2020).en.srt", "Film (2020)/Film (2020)-poster.jpg", "Film (2020)/film (2020).nfo",
	"Film (2020)/Subs/2_French.srt", "Film (2020)/Subs/Film (2020).de.srt", "Film (2020)/Subs/Film (2020)/3_Spanish.srt",
}

func TestMoveTakesEverythingAlong(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files []string
		item  string
		to    Target
		want  map[string]string // from the new names to the old, of what moved
	}{
		{"rename", film, film[0], to("", "New"), map[string]string{
			"Film (2020)/New.mkv": film[0], "Film (2020)/New.en.srt": film[1], "Film (2020)/New-poster.jpg": film[2], "Film (2020)/New.nfo": film[3],
			"Film (2020)/Subs/New.de.srt": film[5], "Film (2020)/Subs/New/3_Spanish.srt": film[6],
		}},
		{"to another folder", append([]string{"Other/Else.mkv"}, film...), film[0], to("Other", ""), map[string]string{
			"Other/Film (2020).mkv": film[0], "Other/Film (2020).en.srt": film[1], "Other/Film (2020)-poster.jpg": film[2], "Other/film (2020).nfo": film[3],
			"Other/Subs/Film (2020)/2_French.srt": film[4], "Other/Subs/Film (2020).de.srt": film[5], "Other/Subs/Film (2020)/3_Spanish.srt": film[6],
		}},
		{"to the top, with a new name", film, film[0], to("/", "X"), map[string]string{
			"X.mkv": film[0], "X.en.srt": film[1], "X-poster.jpg": film[2], "X.nfo": film[3],
			"Subs/X/2_French.srt": film[4], "Subs/X.de.srt": film[5], "Subs/X/3_Spanish.srt": film[6],
		}},
		{"what's for another stays", []string{"a.mkv", "a.b.mkv", "a.b.srt", "a.srt", "a 2.srt", "a.b-poster.jpg", "cover.jpg", "a.txt"}, "a.mkv", to("new/deep", "z"), map[string]string{
			"new/deep/z.mkv": "a.mkv", "new/deep/z.srt": "a.srt",
		}},
		{"what's for two stays", []string{"a.mkv", "a.mp4", "a.srt", "a.jpg"}, "a.mkv", to("", "z"), map[string]string{"z.mkv": "a.mkv"}},
		{"only case", []string{"a.mkv", "a.srt"}, "a.mkv", to("", "A"), map[string]string{"A.mkv": "a.mkv", "A.srt": "a.srt"}},
		{"not text", []string{"\xff.mkv", "\xff.srt"}, "\xff.mkv", to("dir", ""), map[string]string{"dir/\xff.mkv": "\xff.mkv", "dir/\xff.srt": "\xff.srt"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "not text" && runtime.GOOS == "windows" {
				t.Skip("every name there is text")
			}
			f := newFixture(t, media.Videos, tt.files...)
			id := f.item(tt.item)
			before, _, err := f.Store.ItemFile(t.Context(), id)
			f.must(err)
			subtitles := map[string]string{} // IDs by the first path
			for _, s := range before.Subtitles {
				subtitles[s.Path] = s.ID
			}
			f.must(f.Move(t.Context(), "Jo", id, tt.to))
			want := same(tt.files...)
			for now, was := range tt.want {
				delete(want, was)
				want[now] = was
			}
			f.wantTree(want)
			media := len(slices.DeleteFunc(slices.Clone(tt.files), func(s string) bool { e := path.Ext(s); return e != ".mkv" && e != ".mp4" }))
			f.unchanged(media)
			after, _, err := f.Store.ItemFile(t.Context(), id)
			f.must(err)
			if len(after.Subtitles) != len(before.Subtitles) && !strings.Contains(tt.name, "stays") {
				t.Errorf("it had %d subtitles and now has %d", len(before.Subtitles), len(after.Subtitles))
			}
			for _, s := range after.Subtitles {
				was, moved := tt.want[s.Path]
				if !moved {
					was = s.Path
				}
				if s.ID != subtitles[was] {
					t.Errorf("subtitles %s are now %s, and were %s", s.Path, s.ID, subtitles[was])
				}
			}
			if left, err := f.Store.Changes(t.Context(), f.lib.ID); err != nil || len(left) > 0 {
				t.Errorf("changes left: %v, %v", left, err)
			}
		})
	}
}

func TestMoveIsRefused(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "a.srt", "b.mkv", "dir/c.srt", "file.txt", "dir/a.mkv")
	outside := t.TempDir()
	f.must(os.Symlink(outside, filepath.Join(f.root, "out")))
	f.must(os.Symlink("dir", filepath.Join(f.root, "inner")))
	want := f.tree()
	a := f.item("a.mkv")
	for _, tt := range []struct {
		to   Target
		kind Kind
	}{
		{to("", "b"), Taken},
		{to("dir", ""), Taken},
		{to("dir", "c"), Taken}, // its subtitles would be
		{to("out", ""), Taken},
		{to("inner", ""), Taken},
		{to("file.txt", ""), Taken},
		{to("..", ""), Invalid},
		{to("dir/../..", ""), Invalid},
		{to("dir//x", ""), Invalid},
		{to(".omgmedia", ""), Invalid},
		{to("dir/.hidden", ""), Invalid},
		{to("a\x00b", ""), Invalid},
		{to("new:", ""), Invalid},
		{to("", "../b"), Invalid},
		{to("", "x/y"), Invalid},
		{to("", `x\y`), Invalid},
		{to("", ".x"), Invalid},
		{to("", " x"), Invalid},
		{to("", "x "), Invalid},
		{to("", "x\n"), Invalid},
		{to("", "x\x00"), Invalid},
		{to("", "x\xff"), Invalid},
		{to("", "what?"), Invalid},
		{to("", "con"), Invalid},
		{to("", "LPT1.x"), Invalid},
		{to("", strings.Repeat("x", 252)), Invalid},
		{Target{Name: new("")}, Invalid},
	} {
		what := fmt.Sprintf("%q %q", *cmpOr(tt.to.Folder), *cmpOr(tt.to.Name))
		f.wantKind(what, f.Move(t.Context(), "Jo", a, tt.to), tt.kind)
	}
	for _, name := range []string{"", " ", "x "} {
		if err := f.Move(t.Context(), "Jo", a, Target{Name: &name}); err == nil || !strings.Contains(err.Error(), "can't be empty") {
			t.Errorf("renaming to %q says: %v", name, err)
		}
	}
	f.wantTree(want)
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("something got out: %v", entries)
	}
	f.wantItem("a.mkv", a)
	f.unchanged(3)
	// These look like the ones above, but are fine.
	for _, name := range []string{"console", "COM", "COM10", "...x"[3:], "Ünïcode ’ 日本", strings.Repeat("x", 251)} {
		f.must(f.Move(t.Context(), "Jo", a, to("", name)))
	}
}

func cmpOr(s *string) *string {
	if s == nil {
		return new("-")
	}
	return s
}

// A file can change between being scanned and being moved. What's there then
// isn't what someone wanted to delete.
func TestChangedFilesAreLeftAlone(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "b.mkv", "c.mkv")
	a, b, c := f.item("a.mkv"), f.item("b.mkv"), f.item("c.mkv")
	f.write("a.mkv", "something else")
	f.must(os.Remove(filepath.Join(f.root, "b.mkv")))
	f.must(os.Remove(filepath.Join(f.root, "c.mkv")))
	f.must(os.Symlink("a.mkv", filepath.Join(f.root, "c.mkv")))
	for _, id := range []int64{a, b, c} {
		f.wantKind("move", f.Move(t.Context(), "Jo", id, to("", "z")), Changed)
		f.wantKind("trash", f.Trash(t.Context(), "Jo", id), Changed)
	}
	f.wantTree(map[string]string{"a.mkv": "something else", "c.mkv": "a link"})
}

// The database may still list a file that has just gone, where another goes.
func TestMoveToWhereAFileWas(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "b.mkv", "dir/c.mkv")
	a, b, c := f.item("a.mkv"), f.item("b.mkv"), f.item("dir/c.mkv")
	f.must(os.Remove(filepath.Join(f.root, "b.mkv")))
	f.must(f.Move(t.Context(), "Jo", a, to("", "b")))
	f.wantItem("b.mkv", a)
	f.must(f.Trash(t.Context(), "Jo", c))
	f.write("dir/c.mkv", "new")
	f.rescan()
	f.must(os.Remove(filepath.Join(f.root, "dir/c.mkv")))
	f.must(f.Restore(t.Context(), "Jo", f.trash()[0].ID))
	f.wantItem("dir/c.mkv", c)
	f.unchanged(2)
	if _, _, err := f.Store.ItemFile(t.Context(), b); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the file that went is still there: %v", err)
	}
}

func TestTrashAndRestore(t *testing.T) {
	f := newFixture(t, media.Videos, append([]string{"copy.mkv"}, film...)...)
	f.write("copy.mkv", film[0]) // with the same content
	f.rescan()
	id, ctx := f.item(film[0]), t.Context()
	f.must(f.Edit(ctx, id, map[string]*string{"title": new("Better")}))
	f.must(f.Store.SetProgress(ctx, f.user.ID, id, store.Progress{Position: time.Minute}))
	list, err := f.Store.AddPlaylist(ctx, f.user.ID, "List")
	f.must(err)
	_, err = f.Store.AddToPlaylist(ctx, list, []int64{id})
	f.must(err)
	before, _, err := f.Store.ItemFile(ctx, id)
	f.must(err)
	shared := func() bool {
		_, err := f.Store.Shared().Item(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}
	count := func() store.LibraryCounts {
		c, err := f.Store.Counts(ctx, f.lib.ID)
		f.must(err)
		return c
	}
	update, err := f.Store.Shared().UpdateID(ctx)
	f.must(err)

	f.must(f.Trash(ctx, "Jo", id))
	want := map[string]string{"copy.mkv": film[0]}
	for _, name := range film {
		want["trash:"+name] = name
	}
	f.wantTree(want)
	if c := count(); shared() || c != (store.LibraryCounts{Items: 1}) {
		t.Errorf("shared: %v; counts: %+v", shared(), c)
	}
	if now, err := f.Store.Shared().UpdateID(ctx); err != nil || now == update {
		t.Errorf("devices weren't told: %v", err)
	}
	all := f.trash()
	if len(all) != 1 || all[0].Title != "Better" || all[0].ItemID != id || all[0].User != "Jo" || all[0].Moves[len(all[0].Moves)-1].From != film[0] {
		t.Fatalf("the trash has %+v", all)
	}
	f.unchanged(1)
	if err := f.Trash(ctx, "Jo", id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted twice: %v", err)
	}
	// The same content somewhere else is another file.
	f.write("again.mkv", film[0])
	if sum := f.rescan(); sum.Added != 1 {
		t.Errorf("the scan took a file from the trash: %+v", sum)
	}
	if err := f.Move(ctx, "Jo", id, to("", "x")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("moved while in the trash: %v", err)
	}

	f.must(f.Restore(ctx, "Jo", all[0].ID))
	want = same(film...)
	want["copy.mkv"], want["again.mkv"] = film[0], film[0]
	f.wantTree(want)
	f.unchanged(3)
	after, _, err := f.Store.ItemFile(ctx, id)
	f.must(err)
	if fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("it was\n%+v\nand now\n%+v", before, after)
	}
	item, err := f.Store.Item(ctx, id)
	f.must(err)
	progress, err := f.Store.Progress(ctx, f.user.ID, []int64{id})
	f.must(err)
	entries, err := f.Store.PlaylistItems(ctx, list, nil, store.Page{})
	f.must(err)
	if item.Title != "Better" || progress[id].Position != time.Minute || entries.Total != 1 || !shared() {
		t.Errorf("title %q, progress %+v, playlist %+v, shared %v", item.Title, progress[id], entries, shared())
	}
	if folders, err := os.ReadDir(filepath.Join(f.root, trashFolder)); err != nil || len(folders) != 0 {
		t.Errorf("left in the trash: %v, %v", folders, err)
	}
	if err := f.Restore(ctx, "Jo", all[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("restored twice: %v", err)
	}
}

func TestRestoreNeverReplaces(t *testing.T) {
	f := newFixture(t, media.Videos, "dir/a.mkv", "dir/a.srt")
	id := f.item("dir/a.mkv")
	f.must(f.Trash(t.Context(), "Jo", id))
	ref := f.trash()[0].ID
	f.write("dir/a.srt", "new")
	f.wantKind("restore", f.Restore(t.Context(), "Jo", ref), Taken)
	f.wantTree(map[string]string{"dir/a.srt": "new", "trash:dir/a.srt": "dir/a.srt", "trash:dir/a.mkv": "dir/a.mkv"})
	f.must(os.Remove(filepath.Join(f.root, "dir/a.srt")))
	f.must(os.Remove(filepath.Join(f.root, "dir"))) // it's made again
	f.must(f.Restore(t.Context(), "Jo", ref))
	f.wantTree(same("dir/a.mkv", "dir/a.srt"))
	f.wantItem("dir/a.mkv", id)
}

func TestEraseOnlyDeletesWhatWePutThere(t *testing.T) {
	f := newFixture(t, media.Videos, "dir/a.mkv", "dir/a.srt", "dir/cover.jpg", "b.mkv")
	ctx, id := t.Context(), f.item("dir/a.mkv")
	f.must(f.Trash(ctx, "Jo", id))
	f.must(f.Trash(ctx, "Jo", f.item("b.mkv")))
	all := f.trash()
	i := slices.IndexFunc(all, func(t store.Trashed) bool { return t.ItemID == id })
	mine := filepath.Join(f.root, trashFolder, all[i].ID, "dir", "mine.txt")
	f.must(os.WriteFile(mine, []byte("keep me"), 0o644))
	f.must(f.Erase(ctx, "Jo", all[i].ID))
	f.wantTree(map[string]string{"dir/cover.jpg": "dir/cover.jpg", "trash:dir/mine.txt": "keep me", "trash:b.mkv": "b.mkv"})
	if _, err := f.Store.Item(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the item is still known: %v", err)
	}
	if len(f.trash()) != 1 {
		t.Error("the trash has the wrong things")
	}
	if err := f.Erase(ctx, "Jo", all[i].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("erased twice: %v", err)
	}
	f.unchanged(0)

	// A record that points elsewhere, however that came to be, deletes nothing.
	f.write("precious.mkv", "precious")
	c := store.Change{LibraryID: f.lib.ID, Action: store.Erase, Ref: all[1-i].ID, Moves: []store.Move{{From: "x", To: "precious.mkv"}}}
	for _, to := range []string{"precious.mkv", trashFolder + "/" + c.Ref + "/../../../precious.mkv"} {
		c.Moves[0].To = to
		if err := f.with(ctx, f.lib.ID, func(ctx context.Context, p *place) error { return f.erase(ctx, p, c) }); err == nil {
			t.Errorf("%s was deleted", to)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "precious.mkv")); err != nil {
		t.Error(err)
	}
}

// Whatever the moment that the power goes, no file is lost, and after the next
// start everything is either as it was or as it should be.
func TestCrashes(t *testing.T) {
	files := []string{"dir/a.mkv", "dir/a.srt", "dir/a.jpg", "twin.mkv"}
	content := []string{"dir/a.jpg", "dir/a.srt", "same", "same"} // the twins can't be told apart by it
	old := map[string]string{"dir/a.mkv": "same", "dir/a.srt": "dir/a.srt", "dir/a.jpg": "dir/a.jpg", "twin.mkv": "same"}
	moved := map[string]string{"new/z.mkv": "same", "new/z.srt": "dir/a.srt", "new/z.jpg": "dir/a.jpg", "twin.mkv": "same"}
	trashed := map[string]string{"trash:dir/a.mkv": "same", "trash:dir/a.srt": "dir/a.srt", "trash:dir/a.jpg": "dir/a.jpg", "twin.mkv": "same"}
	for _, tt := range []struct {
		name          string
		prepare       func(f *fixture, id int64)
		run           func(f *fixture, id int64) error
		before, after map[string]string
		lost          bool // files may be deleted
	}{
		{name: "move", before: old, after: moved, run: func(f *fixture, id int64) error {
			return f.Move(f.t.Context(), "Jo", id, to("new", "z"))
		}},
		{name: "trash", before: old, after: trashed, run: func(f *fixture, id int64) error { return f.Trash(f.t.Context(), "Jo", id) }},
		{name: "restore", before: trashed, after: old,
			prepare: func(f *fixture, id int64) { f.must(f.Trash(f.t.Context(), "Jo", id)) },
			run:     func(f *fixture, id int64) error { return f.Restore(f.t.Context(), "Jo", f.trash()[0].ID) }},
		{name: "erase", before: trashed, after: map[string]string{"twin.mkv": "same"}, lost: true,
			prepare: func(f *fixture, id int64) { f.must(f.Trash(f.t.Context(), "Jo", id)) },
			run:     func(f *fixture, id int64) error { return f.Erase(f.t.Context(), "Jo", f.trash()[0].ID) }},
	} {
		// Pull the plug at the first step, then the second, and so on.
		for at := 1; ; at++ {
			f := newFixture(t, media.Videos, files...)
			f.write("dir/a.mkv", "same")
			f.write("twin.mkv", "same")
			f.rescan()
			id, twin := f.item("dir/a.mkv"), f.item("twin.mkv")
			f.must(f.Edit(t.Context(), id, map[string]*string{"title": new("Edited")}))
			if tt.prepare != nil {
				tt.prepare(f, id)
			}
			n, where := 0, ""
			f.crash = func(step string) bool { n++; where = step; return n == at }
			err := tt.run(f, id)
			f.crash = nil
			if !errors.Is(err, errCrash) {
				f.must(err)
				if at < 4 {
					t.Errorf("%s has only %d steps", tt.name, at-1)
				}
				break
			}
			what := fmt.Sprintf("%s, cut off at step %d (%s)", tt.name, at, where)
			if !tt.lost {
				if got := slices.Sorted(maps.Values(f.tree())); !slices.Equal(got, content) {
					t.Errorf("%s: the files that are left are %v", what, got)
				}
			}

			f.rescan()
			got := f.tree()
			switch {
			case maps.Equal(got, tt.after):
			case maps.Equal(got, tt.before) && !tt.lost:
			default:
				t.Errorf("%s: the library has\n%s", what, show(got))
			}
			if left, err := f.Store.Changes(t.Context(), f.lib.ID); err != nil || len(left) > 0 {
				t.Errorf("%s: changes left: %v, %v", what, left, err)
			}
			f.wantItem("twin.mkv", twin)
			inTrash := len(f.trash()) == 1
			if _, has := got["trash:dir/a.mkv"]; has != inTrash {
				t.Errorf("%s: in the trash: %v, and in its list: %v", what, has, inTrash)
			}
			if tt.lost {
				if _, err := f.Store.Item(t.Context(), id); !errors.Is(err, store.ErrNotFound) {
					t.Errorf("%s: the item: %v", what, err)
				}
				f.unchanged(1)
				continue
			}
			i, err := f.Store.Item(t.Context(), id)
			if f.must(err); i.Title != "Edited" {
				t.Errorf("%s: the title is %q", what, i.Title)
			}
			if !inTrash {
				file, _, err := f.Store.ItemFile(t.Context(), id)
				if err != nil || got[file.Path] != "same" || len(file.Subtitles) != 1 || file.Sidecar == "" {
					t.Errorf("%s: the file is %+v, %v", what, file, err)
				}
				f.unchanged(2)
			}
		}
	}
}

// If one of the files can't go, those that went before it come back.
func TestHalfDoneIsUndone(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "a.en.srt", "a.fr.srt", "deep/x.mkv")
	want := f.tree()
	f.crash = func(step string) bool {
		if step == "recorded" { // someone else puts a file in the way just then
			f.write("deep/z.fr.srt", "in the way")
		}
		return false
	}
	f.wantKind("move", f.Move(t.Context(), "Jo", f.item("a.mkv"), to("deep", "z")), Taken)
	want["deep/z.fr.srt"] = "in the way"
	f.wantTree(want)
	f.unchanged(2)
	if left, err := f.Store.Changes(t.Context(), f.lib.ID); err != nil || len(left) > 0 {
		t.Errorf("changes left: %v, %v", left, err)
	}
}

func TestReadOnly(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "b.mkv")
	ctx, a := t.Context(), f.item("a.mkv")
	f.must(f.Trash(ctx, "Jo", f.item("b.mkv")))
	u, err := f.Start(ctx, store.Upload{LibraryID: f.lib.ID, Name: "c.mkv", Size: 1})
	f.must(err)
	f.must(f.SetWritable(ctx, f.lib.ID, false))
	want, ref := f.tree(), f.trash()[0].ID
	f.wantKind("move", f.Move(ctx, "Jo", a, to("", "z")), ReadOnly)
	f.wantKind("trash", f.Trash(ctx, "Jo", a), ReadOnly)
	f.wantKind("restore", f.Restore(ctx, "Jo", ref), ReadOnly)
	f.wantKind("erase", f.Erase(ctx, "Jo", ref), ReadOnly)
	_, err = f.Start(ctx, store.Upload{LibraryID: f.lib.ID, Name: "d.mkv", Size: 1})
	f.wantKind("start an upload", err, ReadOnly)
	_, err = f.Receive(ctx, u.ID, part(0, "x"))
	f.wantKind("go on with an upload", err, ReadOnly)
	f.wantTree(want)
	// What's only in the database can be changed.
	f.must(f.Edit(ctx, a, map[string]*string{"title": new("New")}))

	never := newFixture(t, media.Videos, "a.mkv")
	db, err := never.Store.AddLibrary(ctx, store.Library{Name: "Never", Kind: media.Music, Root: t.TempDir()})
	never.must(err)
	_, err = never.Start(ctx, store.Upload{LibraryID: db.ID, Name: "c.mp3", Size: 1})
	never.wantKind("a library that never was writable", err, ReadOnly)
	if entries, _ := os.ReadDir(db.Root); len(entries) != 0 {
		t.Errorf("something was made in it: %v", entries)
	}
}

// An unmounted drive leaves an empty folder, or shows another one.
func TestUnmounted(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "b.mkv")
	ctx, a := t.Context(), f.item("a.mkv")
	f.must(f.Trash(ctx, "Jo", f.item("b.mkv")))
	u, err := f.Start(ctx, store.Upload{LibraryID: f.lib.ID, Name: "c.mkv", Size: 1})
	f.must(err)
	ref := f.trash()[0].ID
	away := f.root + "-away"
	f.must(os.Rename(f.root, away))
	refused := func(what string) {
		t.Helper()
		f.wantKind(what+": move", f.Move(ctx, "Jo", a, to("", "z")), Unavailable)
		f.wantKind(what+": trash", f.Trash(ctx, "Jo", a), Unavailable)
		f.wantKind(what+": restore", f.Restore(ctx, "Jo", ref), Unavailable)
		f.wantKind(what+": erase", f.Erase(ctx, "Jo", ref), Unavailable)
		_, err := f.Start(ctx, store.Upload{LibraryID: f.lib.ID, Name: "d.mkv", Size: 1})
		f.wantKind(what+": start an upload", err, Unavailable)
		_, err = f.Receive(ctx, u.ID, part(0, "x"))
		f.wantKind(what+": go on with an upload", err, Unavailable)
		f.wantKind(what+": discard an upload", f.Discard(ctx, u.ID), Unavailable)
	}
	refused("no folder")
	f.must(os.Mkdir(f.root, 0o755))
	refused("a bare folder")
	f.rescan()
	refused("a bare folder that was scanned")
	f.must(f.SetWritable(ctx, f.lib.ID, false))
	f.wantKind("make a bare folder writable", f.SetWritable(ctx, f.lib.ID, true), Unavailable)
	f.wantTree(map[string]string{})
	f.must(os.Remove(f.root)) // it's still empty
	f.must(os.Rename(away, f.root))
	f.must(f.SetWritable(ctx, f.lib.ID, true))
	f.rescan()
	f.wantItem("a.mkv", a)
	f.must(f.Restore(ctx, "Jo", ref))
	f.must(f.Discard(ctx, u.ID))
	f.wantTree(same("a.mkv", "b.mkv"))
}

// Someone may allow changes while the drive isn't there, before anything is
// known about it. As soon as something is, the bare folder isn't enough.
func TestMarkedWhileUnmounted(t *testing.T) {
	f := newFixture(t, media.Videos)
	bare := f.root + "-bare"
	f.must(os.Rename(f.root, bare))
	f.write("a.mkv", "a.mkv")
	f.rescan()
	f.wantKind("the drive has no marker", f.Trash(t.Context(), "Jo", f.item("a.mkv")), Unavailable)
	f.must(os.Rename(f.root, f.root+"-drive"))
	f.must(os.Rename(bare, f.root))
	_, err := f.Start(t.Context(), store.Upload{LibraryID: f.lib.ID, Name: "d.mkv", Size: 1})
	f.wantKind("the bare folder has one", err, Unavailable)
}

func TestInUse(t *testing.T) {
	f := newFixture(t, media.Videos, "dir/a.mkv")
	id := f.item("dir/a.mkv")
	f.Using = func(file string) []string {
		if file != filepath.Join(f.root, "dir/a.mkv") {
			t.Errorf("asked about %s", file)
		}
		return []string{"played on the TV", "converted for Jo", "played on the TV"}
	}
	for what, err := range map[string]error{
		"move": f.Move(t.Context(), "Jo", id, to("", "z")), "trash": f.Trash(t.Context(), "Jo", id),
	} {
		f.wantKind(what, err, InUse)
		if want := "It's being converted for Jo and played on the TV. Try again once that has stopped."; err.Error() != want {
			t.Errorf("%s: %s", what, err)
		}
	}
	f.wantTree(same("dir/a.mkv"))
}

// A copy that's being made of a film has to stop reading it first, as Windows
// can't move a file that's open.
func TestLetGo(t *testing.T) {
	f := newFixture(t, media.Videos, "dir/a.mkv")
	id := f.item("dir/a.mkv")
	var said []string
	f.LetGo = func(file string, staying bool) {
		name, err := filepath.Rel(f.root, file)
		if _, gone := os.Stat(file); err != nil || gone != nil {
			t.Errorf("%s: %v, %v", file, err, gone)
		}
		said = append(said, fmt.Sprint(filepath.ToSlash(name), " ", staying))
	}
	busy := true
	f.Using = func(string) []string {
		if busy {
			return []string{"played on the TV"}
		}
		return nil
	}
	f.wantKind("move", f.Move(t.Context(), "Jo", id, to("", "b")), InUse)
	if said != nil {
		t.Errorf("a move that was refused stopped the copy: %q", said)
	}
	busy = false
	f.must(f.Move(t.Context(), "Jo", id, to("", "b")))
	f.must(f.Trash(t.Context(), "Jo", id))
	if want := []string{"dir/a.mkv true", "dir/b.mkv false"}; !slices.Equal(said, want) {
		t.Errorf("got %q, want %q", said, want)
	}
}

// Two admins at once: one of them wins, and the other is told.
func TestTogether(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "a.srt", "b.mkv")
	id := f.item("a.mkv")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			if i%2 == 0 {
				errs[i] = f.Trash(t.Context(), "Jo", id)
			} else {
				errs[i] = f.Move(t.Context(), "Sam", id, to("", "b"))
			}
		})
	}
	wg.Wait()
	won := 0
	for i, err := range errs {
		if err == nil {
			won++
		} else if e, ok := errors.AsType[*Error](err); !errors.Is(err, store.ErrNotFound) && (!ok || e.Kind != Taken) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if won != 1 {
		t.Errorf("%d of them won", won)
	}
	f.wantTree(map[string]string{"b.mkv": "b.mkv", "trash:a.mkv": "a.mkv", "trash:a.srt": "a.srt"})
}

func TestEditsSurvive(t *testing.T) {
	f := newFixture(t, media.Music, "a.mp3", "b.mp3")
	ctx, a := t.Context(), f.item("a.mp3")
	edit := func(changes map[string]*string) store.Item {
		t.Helper()
		f.must(f.Edit(ctx, a, changes))
		i, err := f.Store.Item(ctx, a)
		f.must(err)
		return i
	}
	edit(map[string]*string{"title": new(" Song "), "artist": new("Björk"), "album": new("Début"), "track": new("3"), "year": new("1993")})
	check := func(when string) {
		t.Helper()
		found, err := f.Store.Search(ctx, "bjork debut", store.Page{})
		f.must(err)
		albums, err := f.Store.Containers(ctx, f.lib.ID, store.Album, store.Page{})
		f.must(err)
		device, err := f.Store.Shared().Item(ctx, a)
		f.must(err)
		if len(found) != 1 || found[0].Title != "Song" || len(albums) != 1 || albums[0].Title != "Début" || albums[0].ParentTitle != "Björk" || device.Artist != "Björk" || device.Track != 3 || device.Year != 1993 {
			t.Errorf("%s: found %+v in %+v, and devices see %+v", when, found, albums, device.Item)
		}
	}
	check("at first")
	f.must(os.Chtimes(filepath.Join(f.root, "a.mp3"), time.Now(), time.Now().Add(time.Hour))) // so it's described again
	f.rescan()
	check("after a scan")
	f.write("a.mp3", "new content")
	if sum := f.rescan(); sum.Updated != 1 {
		t.Errorf("the scan did %+v", sum)
	}
	check("with a new file")
	f.must(f.Move(ctx, "Jo", a, to("dir", "c")))
	f.rescan()
	check("after moving")

	// Correcting only the case shows too.
	edit(map[string]*string{"artist": new("BJÖRK")})
	if artists, err := f.Store.Containers(ctx, f.lib.ID, store.Artist, store.Page{}); err != nil || !slices.ContainsFunc(artists, func(c store.Container) bool { return c.Title == "BJÖRK" }) {
		t.Errorf("the artists are %+v, %v", artists, err)
	}
	i := edit(map[string]*string{"artist": nil, "year": nil})
	if i.Artist != "new content" || i.Year != 0 || i.Title != "Song" {
		t.Errorf("after undoing two: %+v", i)
	}
	if i = edit(map[string]*string{"title": nil, "album": nil, "track": nil}); i.Title != "c" {
		t.Errorf("after undoing all: %+v", i)
	}
	if left, err := f.Store.ItemEdits(ctx, a); err != nil || len(left) != 0 {
		t.Errorf("edits left: %v, %v", left, err)
	}
	for field, value := range map[string]string{
		"title": " ", "track": "-1", "year": "soon", "disc": "1e3", "series": "x", "taken": "2020-01-01T00:00", "id": "1", "album": strings.Repeat("x", 301),
	} {
		f.wantKind(field, f.Edit(ctx, a, map[string]*string{field: &value}), Invalid)
	}
}

func TestEditSeriesAndPhotos(t *testing.T) {
	f := newFixture(t, media.Videos, "Show/Show S01E02 Name.mkv", "Film.mkv")
	ctx, show, film := t.Context(), f.item("Show/Show S01E02 Name.mkv"), f.item("Film.mkv")
	f.wantKind("no episode", f.Edit(ctx, film, map[string]*string{"series": new("Show"), "season": new("0")}), Invalid)
	f.must(f.Edit(ctx, film, map[string]*string{"series": new("SHOW"), "season": new("0"), "episode": new("0")}))
	f.must(f.Edit(ctx, show, map[string]*string{"series": new("")}))
	series, err := f.Store.Containers(ctx, f.lib.ID, store.Series, store.Page{})
	f.must(err)
	if len(series) != 1 || series[0].Title != "SHOW" {
		t.Fatalf("the series are %+v", series)
	}
	if seasons, err := f.Store.Children(ctx, series[0].ID, store.Page{}); err != nil || len(seasons) != 1 || seasons[0].Title != "Specials" {
		t.Errorf("the seasons are %+v, %v", seasons, err)
	}
	values, _, err := f.Values(ctx, film)
	f.must(err)
	if got, want := fmt.Sprint(values), "[{title Film Film false} {year   false} {series SHOW  true} {season 0  true} {episode 0  true}]"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	p := newFixture(t, media.Photos, "a.jpg")
	a := p.item("a.jpg")
	p.must(p.Edit(ctx, a, map[string]*string{"taken": new("1999-12-31T23:59")}))
	p.rescan()
	if i, err := p.Store.Item(ctx, a); err != nil || i.Year != 1999 || i.Taken.Month() != 12 {
		t.Errorf("the photo is %+v, %v", i, err)
	}
	months, err := p.Store.Containers(ctx, p.lib.ID, store.Month, store.Page{})
	if err != nil || len(months) != 1 || months[0].Title != "December 1999" {
		t.Errorf("the months are %+v, %v", months, err)
	}
	p.wantKind("no date", p.Edit(ctx, a, map[string]*string{"taken": new("")}), Invalid)
}

// Some drives ignore case, where "film" is in the way of "Film" by being the
// same file. This needs a kernel that can pretend, in a namespace of its own.
// Not every system lets us have one: GitHub's don't, so it's skipped there.
func TestIgnoringCase(t *testing.T) {
	const inside = "OMGMEDIA_TEST_IGNORING_CASE"
	if os.Getenv(inside) == "" {
		dir := t.TempDir()
		const ready = "the drive is ready"
		script := `mount -t tmpfs -o casefold tmpfs "$1" && mkdir "$1/lib" && chattr +F "$1/lib" && echo "` + ready + `" || exit; shift; exec "$@"`
		cmd := exec.CommandContext(t.Context(), "unshare", "-rm", "sh", "-c", script, "sh", dir, os.Args[0], "-test.run=^TestIgnoringCase$", "-test.v")
		cmd.Env = append(os.Environ(), inside+"="+filepath.Join(dir, "lib"))
		out, err := cmd.CombinedOutput()
		if !bytes.Contains(out, []byte(ready)) {
			t.Skipf("this system can't do it: %v\n%s", err, out)
		}
		if err != nil {
			t.Errorf("%s", out)
		}
		return
	}
	f := newFixtureIn(t, os.Getenv(inside), media.Videos, "film.mkv", "film.srt", "Other.mkv")
	id := f.item("film.mkv")
	f.wantKind("another file, by another case", f.Move(t.Context(), "Jo", id, to("", "OTHER")), Taken)
	_, err := f.Start(t.Context(), store.Upload{LibraryID: f.lib.ID, Name: "FILM.mkv", Size: 1})
	f.wantKind("an upload", err, Taken)
	f.must(f.Move(t.Context(), "Jo", id, to("", "Film")))
	f.wantTree(map[string]string{"Film.mkv": "film.mkv", "Film.srt": "film.srt", "Other.mkv": "Other.mkv"})
	f.wantItem("Film.mkv", id)
	f.unchanged(2)
	n := 0
	f.crash = func(string) bool { n++; return n == 4 } // after both files have moved
	if err := f.Move(t.Context(), "Jo", id, to("", "FILM")); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.crash = nil
	f.rescan()
	f.wantItem("FILM.mkv", id)
	f.unchanged(2)

	// The power goes between the two halves of such a rename.
	f.crash = func(string) bool { return true }
	if err := f.Move(t.Context(), "Jo", id, to("", "film")); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.crash = nil
	f.must(os.Rename(filepath.Join(f.root, "FILM.mkv"), filepath.Join(f.root, parked("film.mkv"))))
	f.rescan()
	f.wantItem("FILM.mkv", id)
	f.unchanged(2)
}

func TestMayNotWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("nothing is forbidden this way")
	}
	f := newFixture(t, media.Videos, "a.mkv")
	ctx := t.Context()
	f.must(f.SetWritable(ctx, f.lib.ID, false))
	f.must(os.RemoveAll(filepath.Join(f.root, ownFolder))) // generated for this test
	f.must(os.Chmod(f.root, 0o555))
	t.Cleanup(func() { _ = os.Chmod(f.root, 0o755) })
	err := f.SetWritable(ctx, f.lib.ID, true)
	f.wantKind("write to a folder that isn't ours", err, Unavailable)
	me, unknown := user.Current()
	f.must(unknown)
	if !strings.Contains(err.Error(), "the user "+me.Username) {
		t.Errorf("it doesn't say who the server runs as: %v", err)
	}
}

package manage

import (
	"errors"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

func part(offset int64, text string) Part {
	return Part{Offset: offset, Size: int64(len(text)), Checksum: crc32.ChecksumIEEE([]byte(text)), Body: strings.NewReader(text), Stop: func() {}}
}

func (f *fixture) start(name string, size int) store.Upload {
	f.t.Helper()
	folder := ""
	if i := strings.LastIndex(name, "/"); i >= 0 {
		folder, name = name[:i], name[i+1:]
	}
	u, err := f.Start(f.t.Context(), store.Upload{LibraryID: f.lib.ID, Folder: folder, Name: name, Size: int64(size), Modified: time.Unix(1e9, 0), User: "Jo"})
	f.must(err)
	return u
}

// visible is what a scan could find.
func (f *fixture) visible() map[string]string {
	all := f.tree()
	maps.DeleteFunc(all, func(name, _ string) bool { return strings.HasPrefix(name, ownFolder) })
	return all
}

func TestUpload(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv")
	ctx := t.Context()
	u := f.start("new/deep/b.mkv", 11)
	got, err := f.Receive(ctx, u.ID, part(0, "hello "))
	if f.must(err); got.Received != 6 {
		t.Fatalf("received %d", got.Received)
	}
	if len(f.visible()) != 1 || f.rescan().Unchanged != 1 {
		t.Error("half a file is in the library")
	}
	_, err = f.Finish(ctx, "Jo", u.ID, "")
	f.wantKind("finish too soon", err, Offset)

	// None of these count.
	short := part(6, "world")
	short.Body = strings.NewReader("wor")
	wrong := part(6, "world")
	wrong.Body = strings.NewReader("w0rld")
	broken := part(6, "world")
	broken.Body = io.MultiReader(strings.NewReader("wo"), &failing{})
	for what, p := range map[string]Part{"short": short, "wrong": wrong} {
		_, err := f.Receive(ctx, u.ID, p)
		f.wantKind(what, err, Changed)
	}
	if _, err := f.Receive(ctx, u.ID, broken); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a broken connection: %v", err)
	}
	for _, offset := range []int64{0, 5, 7, -1} {
		got, err := f.Receive(ctx, u.ID, part(offset, "world"))
		if f.wantKind("at the wrong place", err, Offset); got.Received != 6 {
			t.Errorf("it should go on from %d", got.Received)
		}
	}
	_, err = f.Receive(ctx, u.ID, part(6, "world and more"))
	f.wantKind("too much", err, Invalid)

	// A crash can leave more in the file than was counted.
	partial := filepath.Join(f.root, uploadFolder, u.ID+".mkv")
	f.must(os.WriteFile(partial, []byte("hello \x00\x00\x00\x00\x00\x00\x00\x00"), 0o644))
	got, err = f.Receive(ctx, u.ID, part(6, "world"))
	if f.must(err); got.Received != 11 || got.Checksum != crc32.ChecksumIEEE([]byte("hello world")) {
		t.Errorf("at the end: %+v", got)
	}
	id, err := f.Finish(ctx, "Jo", u.ID, "")
	f.must(err)
	f.wantTree(map[string]string{"a.mkv": "a.mkv", "new/deep/b.mkv": "hello world"})
	f.wantItem("new/deep/b.mkv", id)
	f.unchanged(2)
	if file, _, err := f.Store.ItemFile(ctx, id); err != nil || file.ModTime != 1e18 {
		t.Errorf("the file is %+v, %v", file, err)
	}
	if all, err := f.Store.Uploads(ctx); err != nil || len(all) != 0 {
		t.Errorf("uploads left: %v, %v", all, err)
	}
	if _, err := f.Finish(ctx, "Jo", u.ID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("finished twice: %v", err)
	}
}

type failing struct{}

func (*failing) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestUploadIsRefused(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "a.b/x.mkv")
	f.MaxUpload = 1000
	outside := t.TempDir()
	f.must(os.Symlink(outside, filepath.Join(f.root, "out")))
	f.must(os.Symlink("a.b", filepath.Join(f.root, "inner")))
	for _, tt := range []struct {
		folder, name string
		size         int64
		kind         Kind
	}{
		{"", "a.mkv", 1, Taken}, {"", "a.exe", 1, Invalid}, {"", "a.mp3", 1, Invalid}, {"", "a.m3u8", 1, Invalid}, {"", "a", 1, Invalid},
		{"", "../b.mkv", 1, Invalid}, {"", ".b.mkv", 1, Invalid}, {"..", "b.mkv", 1, Invalid}, {".omgmedia/trash", "b.mkv", 1, Invalid},
		{"", "b.mkv", 0, Invalid}, {"", "b.mkv", -1, Invalid}, {"", "b.mkv", 1001, TooLarge}, {"", "nul.mkv", 1, Invalid},
		{"out", "b.mkv", 1, Taken}, {"out/deeper", "b.mkv", 1, Taken}, {"inner", "b.mkv", 1, Taken}, {"a.mkv", "b.mkv", 1, Taken},
	} {
		_, err := f.Start(t.Context(), store.Upload{LibraryID: f.lib.ID, Folder: tt.folder, Name: tt.name, Size: tt.size})
		f.wantKind(tt.folder+"/"+tt.name, err, tt.kind)
	}
	f.MaxUpload = 1 << 62
	_, err := f.Start(t.Context(), store.Upload{LibraryID: f.lib.ID, Name: "b.mkv", Size: 1 << 61})
	f.wantKind("no room", err, NoSpace)
	if all, err := f.Store.Uploads(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("uploads: %v, %v", all, err)
	}
}

// The folder can be swapped for a link while the file arrives.
func TestFinishingInALink(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "dir/x.mkv")
	outside := t.TempDir()
	u := f.send("dir/b.mkv", "hello")
	f.must(os.RemoveAll(filepath.Join(f.root, "dir")))
	f.must(os.Symlink(outside, filepath.Join(f.root, "dir")))
	_, err := f.Finish(t.Context(), "Jo", u.ID, "")
	f.wantKind("finish in a link", err, Taken)
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("something got out: %v", entries)
	}
}

func (f *fixture) send(name, text string) store.Upload {
	f.t.Helper()
	u := f.start(name, len(text))
	_, err := f.Receive(f.t.Context(), u.ID, part(0, text))
	f.must(err)
	return u
}

func TestFinishing(t *testing.T) {
	f := newFixture(t, media.Videos, "a.mkv", "lost.mkv")
	ctx, lost := t.Context(), f.item("lost.mkv")

	bad := f.send("c.mkv", "bad file")
	_, err := f.Finish(ctx, "Jo", bad.ID, "")
	f.wantKind("not media", err, Invalid)
	if _, err := f.Store.Upload(ctx, bad.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("it was kept: %v", err)
	}

	// Someone puts a file there while it's being sent.
	u := f.send("d.mkv", "mine")
	f.write("d.mkv", "theirs")
	_, err = f.Finish(ctx, "Jo", u.ID, "")
	f.wantKind("taken", err, Taken)
	_, err = f.Finish(ctx, "Jo", u.ID, "e.mp4")
	f.wantKind("another kind of file", err, Invalid)
	_, err = f.Finish(ctx, "Jo", u.ID, "../e.mkv")
	f.wantKind("outside", err, Invalid)
	_, err = f.Finish(ctx, "Jo", u.ID, "e.mkv")
	f.must(err)

	// Subtitles need a film.
	const srt = "1\n00:00:01,000 --> 00:00:02,000\nHello\n"
	s := f.send("a.en.srt", srt)
	if id, err := f.Finish(ctx, "Jo", s.ID, ""); err != nil || id != 0 {
		t.Errorf("subtitles: %d, %v", id, err)
	}
	s = f.send("other.srt", srt)
	_, err = f.Finish(ctx, "Jo", s.ID, "")
	f.wantKind("no film", err, Invalid)
	f.must(f.Discard(ctx, s.ID))
	s = f.send("a.fr.srt", "nothing of the kind")
	_, err = f.Finish(ctx, "Jo", s.ID, "")
	f.wantKind("not subtitles", err, Invalid)

	// A file that was lost comes back as the item that it was.
	f.must(os.Remove(filepath.Join(f.root, "lost.mkv")))
	f.rescan()
	id, err := f.Finish(ctx, "Jo", f.send("found.mkv", "lost.mkv").ID, "")
	if f.must(err); id != lost {
		t.Errorf("it's item %d, and was %d", id, lost)
	}
	f.wantTree(map[string]string{
		"a.mkv": "a.mkv", "a.en.srt": srt, "d.mkv": "theirs", "e.mkv": "mine", "found.mkv": "lost.mkv",
	})
	if file, _, err := f.Store.ItemFile(ctx, f.item("a.mkv")); err != nil || len(file.Subtitles) != 1 {
		t.Errorf("the film is %+v, %v", file, err)
	}
	f.unchanged(4)
}

func TestFinishingIsCutOff(t *testing.T) {
	for at := 1; ; at++ {
		f := newFixture(t, media.Videos, "a.mkv")
		u := f.send("b.mkv", "text")
		n := 0
		f.crash = func(string) bool { n++; return n == at }
		_, err := f.Finish(t.Context(), "Jo", u.ID, "")
		f.crash = nil
		if !errors.Is(err, errCrash) {
			if f.must(err); at < 3 {
				t.Errorf("there are only %d steps", at-1)
			}
			return
		}
		f.rescan()
		all, err := f.Store.Uploads(t.Context())
		f.must(err)
		if len(all) == 1 {
			if len(f.visible()) != 1 {
				t.Errorf("step %d: the library has %v", at, f.visible())
			}
			_, err := f.Finish(t.Context(), "Jo", u.ID, "")
			f.must(err)
		}
		f.wantTree(map[string]string{"a.mkv": "a.mkv", "b.mkv": "text"})
		if f.item("b.mkv") == 0 {
			t.Errorf("step %d: the file isn't known", at)
		}
		f.unchanged(2)
	}
}

// Someone who lost their connection comes back before we've noticed.
func TestReceivingTakesOver(t *testing.T) {
	f := newFixture(t, media.Videos)
	u := f.start("a.mkv", 5)
	r, w := io.Pipe()
	first := part(0, "hello")
	first.Body, first.Stop = r, func() { r.CloseWithError(errors.New("stopped")) }
	result := make(chan error)
	go func() {
		_, err := f.Receive(t.Context(), u.ID, first)
		result <- err
	}()
	if _, err := w.Write([]byte("he")); err != nil { // so it has begun
		t.Fatal(err)
	}
	got, err := f.Receive(t.Context(), u.ID, part(0, "hello"))
	if f.must(err); got.Received != 5 {
		t.Errorf("received %d", got.Received)
	}
	if err := <-result; err == nil {
		t.Error("the first one thinks it succeeded")
	}
	_, err = f.Finish(t.Context(), "Jo", u.ID, "")
	f.must(err)
	f.wantTree(map[string]string{"a.mkv": "hello"})
}

func TestAbandonedUploads(t *testing.T) {
	f := newFixture(t, media.Videos)
	old, recent := f.send("old.mkv", "x"), f.send("new.mkv", "y")
	old.Received, old.Updated = 1, time.Now().Add(-abandonedAfter-time.Hour)
	f.must(f.Store.SaveUpload(t.Context(), old))
	f.sweep(t.Context(), func(u store.Upload) bool { return time.Since(u.Updated) > abandonedAfter })
	all, err := f.Store.Uploads(t.Context())
	if err != nil || len(all) != 1 || all[0].ID != recent.ID {
		t.Errorf("left: %+v, %v", all, err)
	}
	f.wantTree(map[string]string{uploadFolder + "/" + recent.ID + ".mkv": "y"})
	f.Forget(t.Context(), f.lib.ID)
	f.wantTree(map[string]string{})
}

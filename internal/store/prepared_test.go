package store

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func film(path, fingerprint string) ScannedFile {
	return ScannedFile{
		File:        File{Path: path, Size: 1000, ModTime: 1, Fingerprint: fingerprint},
		Info:        &media.Info{Format: "matroska,webm", Duration: time.Minute, Streams: []media.Stream{{Type: media.VideoStream, Codec: "hevc"}}},
		Description: &Description{Item: Item{Kind: media.Video, Title: path, SortTitle: path}},
	}
}

// ready records a copy of a file.
func ready(t *testing.T, s *Store, fileID int64, name string, at time.Time) Prepared {
	t.Helper()
	if _, err := s.WantCopy(t.Context(), fileID, ByAsking, at); err != nil {
		t.Fatal(err)
	}
	p, err := s.Prepared(t.Context(), fileID)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.File(t.Context(), fileID)
	if err != nil {
		t.Fatal(err)
	}
	c := Copy{Folder: "/copies/\xff", Name: name, Size: 500, Info: &media.Info{Duration: time.Minute}, Sound: 1, PictureKept: true, Made: at}
	if err := s.CopyIsReady(t.Context(), p.ID, f.Fingerprint, c); err != nil {
		t.Fatal(err)
	}
	if p, err = s.Prepared(t.Context(), fileID); err != nil {
		t.Fatal(err)
	}
	return p
}

func fileCalled(t *testing.T, s *Store, path string) (f File) {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM files WHERE path = ?`, path).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f, err := s.File(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCopyBelongsToContent(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/films", media.Videos)
	save(t, s, lib, film("a.mkv", "1"))
	f := fileCalled(t, s, "a.mkv")
	last, err := s.Shared().UpdateID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	told := func(what string, want bool) {
		t.Helper()
		id, err := s.Shared().UpdateID(t.Context())
		if err != nil || (id != last) != want {
			t.Errorf("%s: went from %d to %d, %v", what, last, id, err)
		}
		last = id
	}

	if news, err := s.WantCopy(t.Context(), f.ID, ByLibrary, time.Now()); !news || err != nil {
		t.Error(news, err)
	}
	told("a copy that's only wanted", false)
	now := time.Unix(1_700_000_000, 0)
	p := ready(t, s, f.ID, "x.mp4", now)
	told("a copy that's ready", true)
	shared := func() *Copy {
		t.Helper()
		_, f, _, err := s.Shared().ItemFile(t.Context(), f.ItemID)
		if err != nil {
			t.Fatal(err)
		}
		i, err := s.Shared().Item(t.Context(), f.ItemID)
		if err != nil || (i.Copy == nil) != (f.Copy == nil) {
			t.Fatal(i.Copy, f.Copy, err)
		}
		return f.Copy
	}
	c := shared()
	if c == nil || c.ID != p.ID || c.Folder != "/copies/\xff" || c.Name != "x.mp4" || c.Size != 500 || c.Sound != 1 || !c.PictureKept || c.Info.Duration != time.Minute || !c.Made.Equal(now) || !c.Played.IsZero() {
		t.Fatalf("got %+v", c)
	}

	// Private libraries keep theirs to themselves.
	lib.DLNAVisible = false
	if err := s.UpdateLibrary(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Shared().ItemFile(t.Context(), f.ItemID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a private film: %v", err)
	}
	lib.DLNAVisible = true
	if err := s.UpdateLibrary(t.Context(), lib); err != nil {
		t.Fatal(err)
	}

	// While it's missing, the copy stays.
	spare := func() int {
		t.Helper()
		all, err := s.SpareCopies(t.Context(), "/copies/\xff")
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	if err := s.Reconcile(t.Context(), lib.ID, Reconcile{Missing: []int64{f.ID}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := spare(); n != 0 {
		t.Errorf("a missing file: %d spare", n)
	}
	if p, err := s.PreparedOf(t.Context(), f.ItemID); err != nil || p.FileID != f.ID || p.State != CopyReady {
		t.Errorf("the copy of a missing file: %+v, %v", p, err)
	}
	again := func(fingerprint string) {
		t.Helper()
		scanned := film("a.mkv", fingerprint)
		scanned.File.ID, scanned.File.ItemID = f.ID, f.ItemID
		save(t, s, lib, scanned)
	}
	again("1")
	if shared() == nil || spare() != 0 {
		t.Error("the file came back, but not its copy")
	}

	// With other content, it's of no use.
	again("2")
	if shared() != nil || spare() != 1 {
		t.Error("a copy of what the file used to be is still used")
	}
	if _, err := s.Prepared(t.Context(), f.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if err := s.ForgetCopy(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if news, err := s.WantCopy(t.Context(), f.ID, ByPlaying, now); !news || err != nil {
		t.Error("another couldn't be asked for", err)
	}
	p = ready(t, s, f.ID, "y.mp4", now)
	if err := s.CopyIsReady(t.Context(), p.ID, "2", Copy{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("the same one twice: %v", err)
	}

	// Nothing is left of a library, but the copy is still on record.
	if err := s.DeleteLibrary(t.Context(), lib.ID); err != nil {
		t.Fatal(err)
	}
	all, err := s.SpareCopies(t.Context(), "/copies/\xff")
	if err != nil || len(all) != 1 || all[0].Name != "y.mp4" || all[0].FileID != 0 {
		t.Errorf("got %+v, %v", all, err)
	}
}

func TestWantCopy(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/films", media.Videos)
	now := time.Now()
	for _, tt := range []struct {
		name string
		to   func(id int64) error
		news [3]bool // by library, by playing, by asking
	}{
		{"nothing", func(int64) error { return nil }, [3]bool{true, true, true}},
		{"waiting", nil, [3]bool{false, true, true}},
		{"failed", func(id int64) error { return s.CopyCantBeMade(t.Context(), id, "why") }, [3]bool{false, false, true}},
		{"deleted", func(id int64) error { return s.CopyNotWanted(t.Context(), id) }, [3]bool{false, true, true}},
		{"ready", func(id int64) error { return s.CopyIsReady(t.Context(), id, "f", Copy{Name: "n", Info: &media.Info{}}) }, [3]bool{}},
	} {
		save(t, s, lib, film(tt.name, "f"))
		f := fileCalled(t, s, tt.name)
		for why, news := range tt.news {
			if tt.name != "nothing" {
				if _, err := s.WantCopy(t.Context(), f.ID, ByLibrary, now); err != nil {
					t.Fatal(err)
				}
				if p, err := s.Prepared(t.Context(), f.ID); err != nil {
					t.Fatal(err)
				} else if tt.to != nil {
					if err := tt.to(p.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got, err := s.WantCopy(t.Context(), f.ID, Wanted(why), now); got != news || err != nil {
				t.Errorf("%s, wanted %d: news is %v, %v", tt.name, why, got, err)
			}
			if _, err := s.db.Exec(`DELETE FROM prepared`); err != nil {
				t.Fatal(err)
			}
		}
	}
	if news, err := s.WantCopy(t.Context(), 12345, ByAsking, now); news || err != nil {
		t.Errorf("a file that isn't there: %v, %v", news, err)
	}
}

func TestCopiesInTurn(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/films", media.Videos)
	if lib.Prepare != PreparePlayed {
		t.Errorf("a new library prepares %q", lib.Prepare)
	}
	ids := map[string]int64{}
	for i, name := range []string{"library", "tried", "played", "asked", "gone"} {
		save(t, s, lib, film(name, name))
		ids[name] = fileCalled(t, s, name).ID
		why := map[string]Wanted{"played": ByPlaying, "asked": ByAsking, "tried": ByAsking}[name]
		if _, err := s.WantCopy(t.Context(), ids[name], why, time.Unix(int64(i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	tried, err := s.Prepared(t.Context(), ids["tried"])
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TryingCopy(t.Context(), tried.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(t.Context(), lib.ID, Reconcile{Missing: []int64{ids["gone"]}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	names := func() (all []string) {
		t.Helper()
		list, err := s.WaitingCopies(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			all = append(all, p.Title)
		}
		return all
	}
	expect := func(want ...string) {
		t.Helper()
		if got := names(); len(got) != len(want) {
			t.Errorf("got %v, want %v", got, want)
		} else {
			for i := range got {
				if got[i] != want[i] {
					t.Errorf("got %v, want %v", got, want)
				}
			}
		}
	}
	expect("asked", "played", "library", "tried")
	if err := s.PutOffCopy(t.Context(), tried.ID); err != nil {
		t.Fatal(err)
	}
	expect("tried", "asked", "played", "library")

	drop := func(mode PrepareMode) {
		t.Helper()
		if err := s.SetPrepare(t.Context(), lib.ID, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DropUnwanted(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	drop(PrepareAll)
	expect("tried", "asked", "played", "library")
	drop(PreparePlayed)
	expect("tried", "asked", "played")
	drop(PrepareOff)
	expect("tried", "asked")

	// Those that someone deleted come back only if everything's prepared anew.
	if ok, err := s.CancelCopy(t.Context(), tried.ID); !ok || err != nil {
		t.Error(ok, err)
	}
	drop(PrepareAll)
	candidates := func() int {
		t.Helper()
		all, err := s.CopyCandidates(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	if n := candidates(); n != 3 { // library, tried and played
		t.Errorf("%d candidates", n)
	}
	if err := s.CancelCopies(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect()
	drop(PrepareAll) // which it was already
	if n := candidates(); n != 3 {
		t.Errorf("%d candidates after deleting one", n)
	}
	if err := s.SetPrepare(t.Context(), lib.ID, "sometimes"); err == nil {
		t.Error("a library can be set to nonsense")
	}
}

func TestLeastPlayed(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/films", media.Videos)
	at := func(n int64) time.Time { return time.Unix(1_700_000_000+n, 0) }
	for i, name := range []string{"a", "b", "c"} {
		save(t, s, lib, film(name, name))
		ready(t, s, fileCalled(t, s, name).ID, name+".mp4", at(int64(i)))
	}
	a, err := s.Prepared(t.Context(), fileCalled(t, s, "a").ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CopyWasPlayed(t.Context(), a.ID, at(1)); err != nil {
		t.Fatal(err)
	}
	all, err := s.LeastPlayed(t.Context(), "/copies/\xff")
	if err != nil || len(all) != 3 || all[0].Title != "a" || all[1].Title != "b" || all[2].Title != "c" {
		t.Errorf("got %+v, %v", all, err)
	}
	if err := s.CopyWasPlayed(t.Context(), a.ID, at(9)); err != nil {
		t.Fatal(err)
	}
	if all, err = s.LeastPlayed(t.Context(), "/copies/\xff"); err != nil || all[2].Title != "a" {
		t.Errorf("got %+v, %v", all, err)
	}
	if size, n, err := s.CopySize(t.Context()); size != 1500 || n != 3 || err != nil {
		t.Error(size, n, err)
	}
	if all, err := s.SpareCopies(t.Context(), "/elsewhere"); err != nil || len(all) != 3 {
		t.Errorf("the folder has changed, but %d are spare, %v", len(all), err)
	}
	if has, err := s.HasCopies(t.Context(), "/elsewhere"); has || err != nil {
		t.Error(has, err)
	}
	list, total, err := s.PreparedIn(t.Context(), CopyReady, Page{Limit: 2})
	if err != nil || total != 3 || len(list) != 2 || list[0].Title != "c" {
		t.Errorf("got %+v, %d, %v", list, total, err)
	}
}

// TestUpgradeToPrepared starts from a database of the version before copies.
func TestUpgradeToPrepared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	names, err := fs.Glob(embedded, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, name := range names[:9] {
		data, err := fs.ReadFile(embedded, name)
		if err != nil {
			t.Fatal(err)
		}
		before[filepath.Base(name)] = &fstest.MapFile{Data: data}
	}
	db, err := open(t.Context(), path, before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO libraries (name, kind, root, dlna_visible) VALUES ('Films', 'videos', '/films', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s := openStore(t, path)
	libs, err := s.Libraries(t.Context())
	if err != nil || len(libs) != 1 || libs[0].Prepare != PreparePlayed || !libs[0].DLNAVisible {
		t.Fatalf("got %+v, %v", libs, err)
	}
	save(t, s, libs[0], film("a.mkv", "1"))
	ready(t, s, fileCalled(t, s, "a.mkv").ID, "a.mp4", time.Now())
}

package store

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// record is a song in a folder as well as an album.
func record(path, title, artist, album string, track, year int) ScannedFile {
	f := song(0, path, title, artist, album)
	f.Description.Track, f.Description.Year = track, year
	f.Description.Memberships[0].Position = track
	if artist == "" {
		f.Description.Memberships = nil
	}
	f.Description.Memberships = append(f.Description.Memberships, Membership{Path: []ContainerRef{{Kind: Folder, Title: "Folders"}}})
	return f
}

func save(t *testing.T, s *Store, lib Library, files ...ScannedFile) {
	t.Helper()
	if err := s.SaveScanned(t.Context(), lib.ID, files, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// describe lists containers in brackets, then items.
func (l SharedListing) describe() string {
	var all []string
	for _, c := range l.Containers {
		all = append(all, fmt.Sprintf("[%s %d]", c.Title, c.Children))
	}
	for _, i := range l.Items {
		all = append(all, i.Title)
	}
	return fmt.Sprint(all, l.Total)
}

func TestSharedHidesPrivateLibraries(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	shared := s.Shared()
	lib := addLibrary(t, s, "/open", media.Music)
	other := addLibrary(t, s, "/other", media.Music)
	save(t, s, lib, record("a", "Open", "Artist", "Album", 1, 2001))
	save(t, s, other, record("b", "Secret", "Artist", "Album", 1, 2001))

	// seen counts what can be reached in the second library, by every route.
	seen := func() (n int) {
		t.Helper()
		check := func(found int, err error) {
			t.Helper()
			if err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			if err == nil {
				n += found
			}
		}
		_, err := shared.Library(t.Context(), other.ID)
		check(1, err)
		libs, err := shared.Libraries(t.Context())
		check(len(libs)-1, err)
		o, err := shared.Overview(t.Context(), other.ID)
		check(o.Items+len(o.Containers), err)
		_, err = shared.Item(t.Context(), 2)
		check(1, err)
		_, _, _, err = shared.ItemFile(t.Context(), 2)
		check(1, err)
		containers, err := s.Containers(t.Context(), other.ID, Album, Page{})
		if err != nil || len(containers) != 1 {
			t.Fatal(containers, err)
		}
		album := containers[0].ID
		_, err = shared.Container(t.Context(), album)
		check(1, err)
		ids, err := shared.Representatives(t.Context(), album)
		check(len(ids), err)
		for _, q := range []Query{{In: album}, {Within: album}, {LibraryID: other.ID}, {LibraryID: other.ID, Kind: Artist}, {Where: Compare{ByTitle, Contains, "secret"}}} {
			l, err := shared.List(t.Context(), q)
			check(l.Total+len(l.Containers)+len(l.Items), err)
		}
		all, err := shared.List(t.Context(), Query{})
		check(all.Total-4, err) // the other library's song and three containers
		return n
	}
	if n := seen(); n < 13 {
		t.Fatalf("only %d of the ways in work, so this proves little", n)
	}
	other.DLNAVisible = false
	if err := s.UpdateLibrary(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if n := seen(); n != 0 {
		t.Errorf("a private library was seen in %d ways", n)
	}
}

func TestSharedList(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/music", media.Music)
	save(t, s, lib,
		record("1", "Jóga", "Björk", "Homogenic", 2, 1997), record("2", "Hunter", "Björk", "Homogenic", 1, 1997),
		record("3", "Human Behaviour", "Björk", "Debut", 1, 1993), record("4", "100%", "Sonic Youth", "Dirty", 1, 1992),
		record("5", "No date", "", "", 0, 0))
	missing := record("6", "Gone", "Nobody", "Nothing", 1, 2000)
	save(t, s, lib, missing)
	if err := s.Reconcile(t.Context(), lib.ID, Reconcile{Missing: []int64{6}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	artists, err := s.Containers(t.Context(), lib.ID, Artist, Page{})
	if err != nil {
		t.Fatal(err)
	}
	bjork := artists[slices.IndexFunc(artists, func(c Container) bool { return c.Title == "Björk" })].ID
	albums, err := s.Children(t.Context(), bjork, Page{})
	if err != nil {
		t.Fatal(err)
	}
	homogenic := albums[1].ID

	for _, tt := range []struct {
		name string
		q    Query
		want string
	}{
		{"artist", Query{In: bjork}, "[[Debut 1] [Homogenic 2]] 2"},
		{"album, by track", Query{In: homogenic}, "[Hunter Jóga] 2"},
		{"within", Query{Within: bjork}, "[[Debut 1] [Homogenic 2] Human Behaviour Hunter Jóga] 5"},
		{"kind", Query{LibraryID: lib.ID, Kind: Album}, "[[Debut 1] [Dirty 1] [Homogenic 2]] 3"},
		{"page across both", Query{Within: bjork, Page: Page{Offset: 1, Limit: 2}}, "[[Homogenic 2] Human Behaviour] 5"},
		{"past the end", Query{Within: bjork, Page: Page{Offset: 9, Limit: 2}}, "[] 5"},
		{"sorted", Query{ItemsOnly: true, Sort: []Order{{ByDate, true}, {ByTitle, false}}}, "[Hunter Jóga Human Behaviour 100% No date] 5"},

		{"case and accents", Query{ItemsOnly: true, Where: Compare{ByArtist, Equal, "BJÖRK"}}, "[Human Behaviour Hunter Jóga] 3"},
		{"no wildcards", Query{Where: Compare{ByTitle, Contains, "%"}}, "[100%] 1"},
		{"container's artist", Query{Kind: Album, Where: Compare{ByArtist, Equal, "björk"}}, "[[Debut 1] [Homogenic 2]] 2"},
		{"absent isn't unequal", Query{ItemsOnly: true, Where: Compare{ByArtist, NotEqual, "björk"}}, "[100%] 1"},
		{"missing", Query{ItemsOnly: true, Where: Compare{Field: ByAlbum, Op: Missing}}, "[No date] 1"},
		{"present", Query{ItemsOnly: true, Where: Compare{Field: ByDate, Op: Present}}, "[100% Human Behaviour Hunter Jóga] 4"},
		{"numbers", Query{ItemsOnly: true, Where: Compare{ByTrack, Less, "10"}}, "[100% Human Behaviour Hunter Jóga] 4"},
		{"not a number", Query{ItemsOnly: true, Where: Compare{ByTrack, Equal, "two"}}, "[] 0"},
		{"dates", Query{ItemsOnly: true, Where: Compare{ByDate, Less, "1995"}}, "[100% Human Behaviour] 2"},
		{"and, or", Query{ItemsOnly: true, Where: All{KindIn{"audio"}, Any{Compare{ByTitle, Equal, "hunter"}, Compare{ByAlbum, Equal, "dirty"}, Always(false)}}}, "[100% Hunter] 2"},
		{"no kinds", Query{Where: KindIn{}}, "[] 0"},
		{"containers by kind", Query{Where: KindIn{"artist"}}, "[[Björk 2] [Sonic Youth 1]] 2"},
	} {
		got, err := s.Shared().List(t.Context(), tt.q)
		if err != nil || got.describe() != tt.want {
			t.Errorf("%s: got %s, %v; want %s", tt.name, got.describe(), err, tt.want)
		}
	}

	if _, err := s.Shared().List(t.Context(), Query{In: 999}); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such container: got %v", err)
	}

	i, err := s.Shared().Item(t.Context(), 1)
	if err != nil || i.Path != "1" || i.Info.Format != "mp3" || i.FolderID == 0 || i.Date() != "1997-01-01" {
		t.Errorf("got %+v, %v", i, err)
	}
}

func TestUpdateIDFollowsSharedChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := openStore(t, path)
	last, err := s.Shared().UpdateID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	expect := func(what string, change bool) {
		t.Helper()
		id, err := s.Shared().UpdateID(t.Context())
		if err != nil || (id != last) != change {
			t.Errorf("%s: went from %d to %d, %v", what, last, id, err)
		}
		last = id
	}
	lib := addLibrary(t, s, "/a", media.Music)
	expect("a new library", true)
	save(t, s, lib, record("1", "A", "B", "C", 1, 0))
	expect("a new file", true)
	if err := s.Prune(t.Context(), lib.ID); err != nil {
		t.Fatal(err)
	}
	expect("nothing to prune", false)
	if err := s.Reconcile(t.Context(), lib.ID, Reconcile{Missing: []int64{1}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	expect("a missing file", true)
	lib.DLNAVisible = false
	if err := s.UpdateLibrary(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	expect("made private", true)
	save(t, s, lib, record("2", "D", "E", "F", 1, 0))
	lib.Name = "secret"
	if err := s.UpdateLibrary(t.Context(), lib); err != nil {
		t.Fatal(err)
	}
	expect("private changes", false)
	if err := s.DeleteLibrary(t.Context(), lib.ID); err != nil {
		t.Fatal(err)
	}
	expect("deleted a private library", false)

	if _, err := s.db.Exec(`UPDATE server_state SET value = '4294967295' WHERE key = 'system_update_id'`); err != nil {
		t.Fatal(err)
	}
	addLibrary(t, s, "/b", media.Music)
	if id, err := s.Shared().UpdateID(t.Context()); err != nil || id != 0 {
		t.Errorf("wrapped to %d, %v", id, err)
	}
	last = 0
	s.Close()
	s = openStore(t, path)
	expect("restarting", false)
}

func TestDeviceUUIDIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := openStore(t, path)
	first, err := s.DeviceUUID(t.Context())
	if err != nil || len(first) != 36 {
		t.Fatal(first, err)
	}
	s.Close()
	s = openStore(t, path)
	if again, err := s.DeviceUUID(t.Context()); err != nil || again != first {
		t.Errorf("went from %s to %s, %v", first, again, err)
	}
}

func TestSigningKeyIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := openStore(t, path)
	first, err := s.SigningKey(t.Context())
	if err != nil || len(first) != 32 {
		t.Fatal(len(first), err)
	}
	s.Close()
	s = openStore(t, path)
	if again, err := s.SigningKey(t.Context()); err != nil || !bytes.Equal(again, first) {
		t.Errorf("it changed, %v", err)
	}
	if other, err := openStore(t, filepath.Join(t.TempDir(), "other.db")).SigningKey(t.Context()); err != nil || bytes.Equal(other, first) {
		t.Errorf("two servers have the same key, %v", err)
	}
}

func TestProgress(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/m", media.Music)
	if err := s.SaveScanned(t.Context(), lib.ID, []ScannedFile{song(0, "1", "a", "b", "c")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	u, err := s.AddUser(t.Context(), User{Name: "jo", PasswordHash: "x", Role: Admin}, true)
	if err != nil {
		t.Fatal(err)
	}
	want := Progress{Position: time.Minute, Completed: true}
	if err := s.SetProgress(t.Context(), u.ID, 1, want); err != nil {
		t.Fatal(err)
	}
	if all, err := s.Progress(t.Context(), u.ID, []int64{1, 2}); err != nil || len(all) != 1 || all[1] != want {
		t.Errorf("got %v, %v", all, err)
	}
	for _, ids := range [][2]int64{{u.ID, 99}, {99, 1}} { // an item, or a user, that has gone
		if err := s.SetProgress(t.Context(), ids[0], ids[1], want); !errors.Is(err, ErrNotFound) {
			t.Errorf("%v: %v", ids, err)
		}
	}

	for _, tt := range []struct {
		before           Progress
		position, length time.Duration
		want             Progress
	}{
		{Progress{}, time.Minute, time.Hour, Progress{Position: time.Minute}},
		{Progress{Completed: true}, time.Minute, time.Hour, Progress{Position: time.Minute, Completed: true}}, // watching again
		{Progress{Position: time.Minute}, 57 * time.Minute, time.Hour, Progress{Completed: true}},
		{Progress{}, 99 * time.Hour, 0, Progress{Position: 99 * time.Hour}}, // the length isn't known
	} {
		if got := tt.before.At(tt.position, tt.length); got != tt.want {
			t.Errorf("%+v at %s of %s: %+v", tt.before, tt.position, tt.length, got)
		}
	}
}

func BenchmarkSharedList(b *testing.B) {
	s, err := Open(b.Context(), filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	lib, err := s.AddLibrary(b.Context(), Library{Kind: media.Music, Root: "/m", DLNAVisible: true})
	if err != nil {
		b.Fatal(err)
	}
	var files []ScannedFile
	for i := range 50_000 {
		files = append(files, record(fmt.Sprint(i), fmt.Sprintf("Song %05d", i), fmt.Sprint("Artist ", i/100), fmt.Sprint("Album ", i/10), i%10, 2000))
	}
	if err := s.SaveScanned(b.Context(), lib.ID, files, time.Now()); err != nil {
		b.Fatal(err)
	}
	for name, q := range map[string]Query{
		"page":    {LibraryID: lib.ID, ItemsOnly: true, Page: Page{Offset: 40_000, Limit: 100}},
		"folder":  {In: 3, Page: Page{Offset: 40_000, Limit: 100}},
		"artists": {LibraryID: lib.ID, Kind: Artist, Page: Page{Limit: 100}},
		"search":  {Where: All{KindIn{"audio"}, Compare{ByTitle, Contains, "9999"}}, Page: Page{Limit: 100}},
		"sorted":  {In: 3, Sort: []Order{{ByArtist, true}}, Page: Page{Limit: 100}},
		"5000":    {In: 3, Page: Page{Limit: 5000}},
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if l, err := s.Shared().List(b.Context(), q); err != nil || l.Total == 0 {
					b.Fatal(l.Total, err)
				}
			}
		})
	}
}

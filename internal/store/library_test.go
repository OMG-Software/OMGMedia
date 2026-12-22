package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func addLibrary(t *testing.T, s *Store, root string, kind media.LibraryKind) Library {
	t.Helper()
	l, err := s.AddLibrary(t.Context(), Library{Name: root, Kind: kind, Root: root, DLNAVisible: true})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func song(id int64, path, title, artist, album string) ScannedFile {
	d := &Description{Item: Item{Kind: media.Audio, Title: title, SortTitle: title, Artist: artist, Album: album}}
	d.Memberships = []Membership{{Path: []ContainerRef{
		{Kind: Artist, Key: artist, Title: artist}, {Kind: Album, Key: artist + "/" + album, Title: album},
	}}}
	return ScannedFile{File: File{ID: id, Path: path, Fingerprint: path}, Info: &media.Info{Format: "mp3"}, Description: d}
}

func titles(items []Item) []string {
	var all []string
	for _, i := range items {
		all = append(all, i.Title)
	}
	return all
}

func TestLibraries(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	a := addLibrary(t, s, "/media", media.Videos)
	b := addLibrary(t, s, "/media", media.Photos) // the same folder may hold both
	if _, err := s.AddLibrary(t.Context(), Library{Name: "again", Root: "/media", Kind: media.Videos}); err == nil {
		t.Error("the same library was added twice")
	}
	got, err := s.Libraries(t.Context())
	if err != nil || !slices.Equal(got, []Library{a, b}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestSearch(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/music", media.Music)
	files := []ScannedFile{
		song(0, "1", "Jóga", "Björk", "Homogenic"),
		song(0, "2", "Human Behaviour", "Björk", "Debut"),
		song(0, "3", "Björk", "Someone Else", "Covers"),
		song(0, "4", "Hunter AND NOT", "Dido", "No Angel"),
	}
	for i := range 20 {
		files = append(files, song(0, fmt.Sprint("t", i), "Same Title", "Band", "Record"))
	}
	if err := s.SaveScanned(t.Context(), lib.ID, files, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"bjork", []string{"Björk", "Jóga", "Human Behaviour"}}, // a title match first
		{"BJORK deb", []string{"Human Behaviour"}},              // words from different fields
		{"homo", []string{"Jóga"}},                              // by album
		{"and not", []string{"Hunter AND NOT"}},                 // not operators
		{`"`, nil}, {"", nil}, {"*", nil}, {"title:x", nil}, {"NEAR(", nil}, {"a\x00b", nil},
	} {
		got, err := s.Search(t.Context(), tt.text, Page{})
		if g := titles(got); err != nil || !slices.Equal(g, tt.want) {
			t.Errorf("search %q: got %v, %v; want %v", tt.text, g, err, tt.want)
		}
	}

	// Equal matches keep their order across pages.
	seen := map[int64]bool{}
	for offset := 0; offset < 20; offset += 7 {
		page, err := s.Search(t.Context(), "same", Page{Offset: offset, Limit: 7})
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range page {
			seen[i.ID] = true
		}
	}
	if len(seen) != 20 {
		t.Errorf("paging showed %d of 20 items", len(seen))
	}
}

func TestContainersFollowTheirItems(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/music", media.Music)
	now := time.Now()
	list := func(kind ContainerKind) []Container {
		t.Helper()
		c, err := s.Containers(t.Context(), lib.ID, kind, Page{})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	save := func(f ScannedFile) {
		t.Helper()
		if err := s.SaveScanned(t.Context(), lib.ID, []ScannedFile{f}, now); err != nil {
			t.Fatal(err)
		}
		if err := s.Prune(t.Context(), lib.ID); err != nil {
			t.Fatal(err)
		}
	}
	save(song(0, "1", "Song", "Artist", "First"))
	artist, first := list(Artist)[0], list(Album)[0]
	if first.ParentID != artist.ID {
		t.Errorf("album %+v isn't inside artist %+v", first, artist)
	}
	if kids, err := s.Children(t.Context(), artist.ID, Page{}); err != nil || !slices.Equal(kids, []Container{first}) {
		t.Errorf("children are %v, %v", kids, err)
	}

	files, err := s.Files(t.Context(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := song(files[0].ID, "1", "Song", "Artist", "Second") // retagged
	f.ItemID = files[0].ItemID
	save(f)
	albums := list(Album)
	if len(albums) != 1 || albums[0].Title != "Second" || albums[0].ID == first.ID {
		t.Errorf("albums are %v; the old one was %v", albums, first)
	}
	if got := list(Artist); !slices.Equal(got, []Container{artist}) {
		t.Errorf("the artist changed from %v to %v", artist, got)
	}
	if _, err := s.Item(t.Context(), 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestItemRoundTrip(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/v", media.Videos)
	zero, four := 0, 4
	want := Item{Kind: media.Video, Title: "T", SortTitle: "t", Series: "S", Season: &zero, Episode: &four, Year: 2001,
		Taken: time.Date(2024, 7, 14, 18, 30, 5, 0, time.UTC), Duration: 1500 * time.Millisecond}
	info := &media.Info{Format: "avi", Duration: time.Second, Tags: map[string]string{"a": "b"}, Streams: []media.Stream{{Codec: "h264"}}}
	err := s.SaveScanned(t.Context(), lib.ID, []ScannedFile{{File: File{Path: "bad\xff.avi"}, Info: info, Description: &Description{Item: want}}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f, gotInfo, err := s.ItemFile(t.Context(), 1)
	if err != nil || f.Path != "bad\xff.avi" || fmt.Sprintf("%+v", gotInfo) != fmt.Sprintf("%+v", info) {
		t.Errorf("got %+v, %+v, %v", f, gotInfo, err)
	}
	got, err := s.Item(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if *got.Season != 0 || *got.Episode != 4 {
		t.Errorf("season %d, episode %d", *got.Season, *got.Episode)
	}
	got.Season, got.Episode, want.Season, want.Episode = nil, nil, nil, nil
	want.ID, want.LibraryID = 1, lib.ID
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

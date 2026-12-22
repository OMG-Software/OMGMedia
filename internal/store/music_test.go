package store

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func tagged(f ScannedFile, genre string, length time.Duration) ScannedFile {
	f.Info.Tags = map[string]string{"genre": genre}
	f.Description.Duration = length
	return f
}

func TestMusic(t *testing.T) {
	s, ctx := openStore(t, filepath.Join(t.TempDir(), "test.db")), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lib := addLibrary(t, s, "/a", media.Music)
	films := addLibrary(t, s, "/b", media.Videos)
	loose := tagged(record("d/loose.mp3", "Loose", "Björk", "", 0, 0), "", time.Second)
	loose.Description.Memberships[0].Path = loose.Description.Memberships[0].Path[:1]
	save(t, s, lib,
		tagged(record("a/1.mp3", "Jóga", "Björk", "Homogenic", 2, 1997), "Electronic; Pop", time.Minute),
		tagged(record("a/2.mp3", "Hunter", "Björk", "Homogenic", 1, 1997), "electronic", 2*time.Minute),
		tagged(record("b/1.mp3", "Venus as a Boy", "Björk", "Debut", 1, 1993), "Pop", time.Minute),
		tagged(record("c/1.mp3", "Thank You", "Dido", "No Angel", 1, 1999), "Trip Hop", time.Minute),
		loose)
	film := record("film.mp4", "Film", "", "", 0, 1997)
	film.Description.Kind = media.Video
	save(t, s, films, film)
	jo, err := s.AddUser(ctx, User{Name: "jo", PasswordHash: "x", Role: Admin}, true)
	must(err)
	sam, err := s.AddUser(ctx, User{Name: "sam", PasswordHash: "x", Role: Viewer}, false)
	must(err)

	names := func(songs []Song, err error) string {
		t.Helper()
		must(err)
		var all []string
		for _, s := range songs {
			all = append(all, s.Title)
		}
		return strings.Join(all, ", ")
	}
	id := func(title string) int64 {
		t.Helper()
		all, err := s.Songs(ctx, jo.ID, SongQuery{})
		must(err)
		i := slices.IndexFunc(all, func(s Song) bool { return s.Title == title })
		if i < 0 {
			t.Fatalf("no song %q", title)
		}
		return all[i].ID
	}
	albums := func(q AlbumQuery) string {
		t.Helper()
		found, err := s.Albums(ctx, jo.ID, q)
		must(err)
		var all []string
		for _, a := range found {
			all = append(all, a.Title)
		}
		return strings.Join(all, ", ")
	}
	artists := func(q ArtistQuery) string {
		t.Helper()
		found, err := s.Artists(ctx, jo.ID, q)
		must(err)
		var all []string
		for _, a := range found {
			all = append(all, a.Title)
		}
		return strings.Join(all, ", ")
	}
	expect := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %s; want %s", what, got, want)
		}
	}

	joga, hunter := id("Jóga"), id("Hunter")
	must(s.AddPlay(ctx, jo.ID, joga, time.Unix(1000, 0)))
	must(s.AddPlay(ctx, jo.ID, joga, time.Unix(900, 0)))
	must(s.AddPlay(ctx, jo.ID, id("Thank You"), time.Unix(2000, 0)))
	if err := s.AddPlay(ctx, jo.ID, 999, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("played what isn't there: %v", err)
	}

	song, err := s.Song(ctx, jo.ID, joga)
	must(err)
	if song.AlbumID == 0 || song.ArtistID == 0 || song.FolderID == 0 || song.AlbumArtist != "Björk" || song.Plays != 2 || song.Played.Unix() != 1000 ||
		song.Info.Tags["genre"] != "Electronic; Pop" || song.Path != "a/1.mp3" || !song.Starred.IsZero() {
		t.Errorf("got %+v", song)
	}
	if song, err = s.Song(ctx, sam.ID, joga); err != nil || song.Plays != 0 {
		t.Errorf("sam sees %+v, %v", song, err)
	}
	if song, err := s.Song(ctx, jo.ID, id("Loose")); err != nil || song.AlbumID != 0 || song.ArtistID == 0 {
		t.Errorf("got %+v, %v", song, err)
	}
	expect("in an album", names(s.SongsIn(ctx, jo.ID, song.AlbumID)), "Hunter, Jóga")
	expect("loose in an artist", names(s.SongsIn(ctx, jo.ID, song.ArtistID)), "Loose")

	expect("all", names(s.Songs(ctx, jo.ID, SongQuery{})), "Jóga, Hunter, Venus as a Boy, Thank You, Loose")
	expect("quotes", names(s.Songs(ctx, jo.ID, SongQuery{Text: `""`, Page: Page{Offset: 1, Limit: 2}})), "Hunter, Venus as a Boy")
	expect("search", names(s.Songs(ctx, jo.ID, SongQuery{Text: "joga"})), "Jóga")
	expect("nothing to look for", names(s.Songs(ctx, jo.ID, SongQuery{Text: "*"})), "")
	expect("genre", names(s.Songs(ctx, jo.ID, SongQuery{Genre: "ELECTRONIC"})), "Jóga, Hunter")
	expect("years", names(s.Songs(ctx, jo.ID, SongQuery{From: 1994, To: 1998})), "Jóga, Hunter")
	expect("other library", names(s.Songs(ctx, jo.ID, SongQuery{Library: films.ID})), "")
	random, err := s.Songs(ctx, jo.ID, SongQuery{InRandom: true, Genre: "pop", Page: Page{Limit: 10}})
	if must(err); len(random) != 2 {
		t.Errorf("got %+v", random)
	}

	expect("by title", albums(AlbumQuery{}), "Debut, Homogenic, No Angel")
	expect("by artist", albums(AlbumQuery{Order: AlbumsByArtist}), "Debut, Homogenic, No Angel")
	expect("by year", albums(AlbumQuery{Order: AlbumsByYearDown, From: 1990, To: 1998}), "Homogenic, Debut")
	expect("most played", albums(AlbumQuery{Order: MostPlayedAlbums}), "Homogenic, No Angel")
	expect("last played", albums(AlbumQuery{Order: LastPlayedAlbums}), "No Angel, Homogenic")
	expect("of a genre", albums(AlbumQuery{Genre: "Pop"}), "Debut, Homogenic")
	expect("search", albums(AlbumQuery{Text: "bjork homo"}), "Homogenic")
	expect("of an artist", albums(AlbumQuery{Artist: song.ArtistID}), "Debut, Homogenic")
	expect("page", albums(AlbumQuery{Page: Page{Offset: 1, Limit: 1}}), "Homogenic")
	for _, o := range []AlbumOrder{NewestAlbums, RandomAlbums} {
		if n := len(strings.Split(albums(AlbumQuery{Order: o}), ", ")); n != 3 {
			t.Errorf("order %d gives %d albums", o, n)
		}
	}
	album, err := one(s.Albums(ctx, jo.ID, AlbumQuery{ID: song.AlbumID}))
	if err != nil || album.Songs != 2 || album.Duration != 3*time.Minute || album.Year != 1997 || !slices.Equal(album.Genres, []string{"Electronic", "Pop"}) ||
		album.Plays != 2 || album.ParentTitle != "Björk" {
		t.Errorf("got %+v, %v", album, err)
	}
	expect("artists", artists(ArtistQuery{}), "Björk, Dido")
	expect("artists called", artists(ArtistQuery{Text: "BJO"}), "Björk")

	genres, err := s.Genres(ctx)
	if want := []Genre{{"Electronic", 2, 1}, {"Pop", 2, 2}, {"Trip Hop", 1, 1}}; err != nil || !slices.Equal(genres, want) {
		t.Errorf("got %v, %v", genres, err)
	}

	// Stars.
	must(s.SetStars(ctx, jo.ID, []int64{hunter}, []int64{song.AlbumID, song.ArtistID}, true))
	must(s.SetStars(ctx, jo.ID, []int64{hunter}, nil, true))
	if err := s.SetStars(ctx, jo.ID, []int64{joga, 999}, nil, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	expect("starred songs", names(s.Songs(ctx, jo.ID, SongQuery{Starred: true})), "Hunter")
	expect("starred by sam", names(s.Songs(ctx, sam.ID, SongQuery{Starred: true})), "")
	expect("starred albums", albums(AlbumQuery{Order: StarredAlbums}), "Homogenic")
	expect("starred artists", artists(ArtistQuery{Starred: true}), "Björk")
	if got, err := s.StarredItems(ctx, jo.ID, []int64{hunter, joga}); err != nil || !got[hunter] || got[joga] {
		t.Errorf("got %v, %v", got, err)
	}
	must(s.SetStars(ctx, jo.ID, nil, []int64{song.AlbumID}, false))
	if starred, err := s.ContainerStarred(ctx, jo.ID, song.AlbumID); err != nil || starred {
		t.Errorf("starred is %v, %v", starred, err)
	}

	// The queue follows the song that was playing.
	if _, err := s.PlayQueue(ctx, jo.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	must(s.SavePlayQueue(ctx, jo.ID, []int64{999, hunter, joga, hunter}, 2, 1500*time.Millisecond, "Test"))
	queue, err := s.PlayQueue(ctx, jo.ID)
	expect("queue", names(queue.Songs, err), "Hunter, Jóga, Hunter")
	if queue.Current != 1 || queue.Position != 1500*time.Millisecond || queue.By != "Test" {
		t.Errorf("got %+v", queue)
	}
	must(s.SavePlayQueue(ctx, jo.ID, []int64{hunter, 999}, 1, time.Second, "Test"))
	if queue, err := s.PlayQueue(ctx, jo.ID); err != nil || queue.Current != 0 || queue.Position != 0 {
		t.Errorf("got %+v, %v", queue, err)
	}
	must(s.SavePlayQueue(ctx, jo.ID, nil, 0, 0, "Test"))
	if _, err := s.PlayQueue(ctx, jo.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}

	// Playlists, where an app doesn't see the film.
	list, err := s.MakePlaylist(ctx, jo.ID, "List", []int64{joga, 999, hunter})
	must(err)
	filmID, _, err := s.Items(ctx, films.ID, Page{})
	must(err)
	_, err = s.AddToPlaylist(ctx, list, []int64{filmID[0].ID, joga})
	must(err)
	all := func() string {
		t.Helper()
		l, err := s.PlaylistItems(ctx, list, nil, Page{})
		must(err)
		return strings.Join(titles(l.Items), ", ")
	}
	expect("the playlist", all(), "Jóga, Hunter, Film, Jóga")
	expect("as an app sees it", names(s.PlaylistSongs(ctx, jo.ID, list)), "Jóga, Hunter, Jóga")
	if totals, err := s.PlaylistTotals(ctx); err != nil || totals[list] != (SongTotal{3, 4 * time.Minute}) {
		t.Errorf("got %v, %v", totals, err)
	}
	must(s.EditPlaylist(ctx, jo.ID, list, PlaylistEdit{Remove: []int{2, 0, 9}, Add: []int64{id("Loose")}}))
	expect("removed and added", all(), "Hunter, Film, Loose")
	name, shared := "New", true
	must(s.EditPlaylist(ctx, jo.ID, list, PlaylistEdit{Name: &name, Shared: &shared, Replace: true, Add: []int64{joga, joga, hunter}}))
	expect("replaced", all(), "Jóga, Film, Jóga, Hunter")
	if p, err := s.Playlist(ctx, sam.ID, list); err != nil || p.Name != "New" || p.Created.IsZero() || p.Changed.Before(p.Created) {
		t.Errorf("got %+v, %v", p, err)
	}
	if err := s.EditPlaylist(ctx, sam.ID, list, PlaylistEdit{Replace: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("sam changed it: %v", err)
	}
	expect("after that", all(), "Jóga, Film, Jóga, Hunter")
	if _, err := s.MakePlaylist(ctx, jo.ID, "Big", slices.Repeat([]int64{joga}, MaxEntries+1)); !errors.Is(err, ErrFull) {
		t.Errorf("got %v", err)
	}
	if lists, err := s.Playlists(ctx, jo.ID); err != nil || len(lists) != 1 {
		t.Errorf("got %+v, %v", lists, err)
	}

	// Whatever goes missing disappears everywhere.
	must(s.DeleteLibrary(ctx, lib.ID))
	expect("no library", albums(AlbumQuery{})+names(s.Songs(ctx, jo.ID, SongQuery{}))+artists(ArtistQuery{}), "")
}

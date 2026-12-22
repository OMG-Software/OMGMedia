package subsonic

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

var update = flag.Bool("update", false, "write the golden files again")

// TestGolden keeps the form of the answers, which apps depend on.
func TestGolden(t *testing.T) {
	day := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	song := store.Song{
		Item: store.Item{
			ID: 7, Title: "Jóga <live> & \"more\"", SortTitle: "jóga", Artist: "Björk", Album: "Homogenic", Track: 2, Disc: 1, Year: 1997, Duration: 305 * time.Second,
		},
		Added: day, Path: "a/b.FLAC", Size: 1234, AlbumID: 3, ArtistID: 2, FolderID: 9, AlbumArtist: "Björk",
		Starred: day.Add(time.Hour), Plays: 4, Played: day.Add(2 * time.Hour),
		Info: &media.Info{BitRate: 912_345, Tags: map[string]string{"genre": "Electronic; Pop"}, Streams: []media.Stream{
			{Type: media.AudioStream, Codec: "flac", Channels: 2, SampleRate: 44_100, BitDepth: 16},
		}},
	}
	loose := store.Song{Item: store.Item{ID: 8, Title: "a/b", Artist: "Guest"}, Path: "x.mp3", ArtistID: 2, AlbumArtist: "Björk", Info: &media.Info{}}
	disc := store.MusicAlbum{
		Container: store.Container{ID: 3, ParentID: 2, Title: "Homogenic", ParentTitle: "Björk"}, Songs: 1, Duration: 305 * time.Second, Year: 1997, Added: day,
		Genres: []string{"Electronic", "Pop"},
	}
	someone := store.MusicArtist{Container: store.Container{ID: 2, Title: "Björk"}, Albums: 1, Loose: true}
	albumWithSongs, one := toAlbum(disc), 1
	albumWithSongs.Song = each([]store.Song{song, loose}, toSong)
	s := &Server{Version: "test"}
	for name, a := range map[string]*response{
		"empty":      {},
		"error":      {Error: &apiError{codeWrongLogin, "Wrong \"login\"."}},
		"extensions": s.extensions(),
		"album":      {Album: &albumWithSongs},
		"artists":    {Artists: &artists{"The A An", byLetter([]artist{toArtist(someone), {ID: "c5", Name: "The Beatles"}, {ID: "c6", Name: "2raumwohnung"}})}},
		"search":     {SearchResult3: &found2{each([]store.MusicArtist{someone}, toArtist), each([]store.MusicAlbum{disc}, toAlbum), []child{}}},
		"queue": {PlayQueueByIndex: &playQueue{
			CurrentIndex: &one, Position: 1500, Username: "jo", Changed: at(day), ChangedBy: "Test", Entry: []child{},
		}},
		"genres": {Genres: &genres{[]genre{{2, 1, "R&B"}}}},
	} {
		s.finish(a)
		for extension, encode := range map[string]func(*response) ([]byte, error){".xml": toXML, ".json": toJSON} {
			got, err := encode(a)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", name+extension)
			if *update {
				if err := os.WriteFile(path, append(got, '\n'), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != strings.TrimSpace(strings.ReplaceAll(string(want), "\r\n", "\n")) {
				t.Errorf("%s has changed:\n%s", path, got)
			}
			if strings.Contains(string(got), "null") {
				t.Errorf("%s has null in it", path)
			}
		}
	}
}

// Everything in an answer that's a list has to be one in JSON, and never null.
func TestListsAreNeverNull(t *testing.T) {
	r := &request{Request: httptest.NewRequest("GET", "/", nil), params: url.Values{}}
	s := testServer(t)
	r.User = store.User{ID: 1, Name: "jo"}
	r.params = url.Values{"query": {""}, "type": {"random"}, "genre": {"x"}, "id": {"i1"}, "name": {"x"}}
	for name, do := range methods {
		a, err := do(s, httptest.NewRecorder(), r)
		if err != nil || a == nil {
			continue
		}
		data, err := toJSON(s.finish(a))
		if err != nil || strings.Contains(string(data), "null") {
			t.Errorf("%s: %s, %v", name, data, err)
		}
	}
}

func testServer(t testing.TB) *Server {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.AddUser(t.Context(), store.User{Name: "jo", PasswordHash: "x", Role: store.Admin}, true); err != nil {
		t.Fatal(err)
	}
	apps, err := auth.NewApps(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Store: db, Apps: apps, Log: slog.New(slog.DiscardHandler)}
}

func TestSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{}
		r := &request{Request: httptest.NewRequest("GET", "/", nil), App: auth.App{PasswordID: 1}}
		first, leave, err := s.slot(r)
		if err != nil {
			t.Fatal(err)
		}
		second, _, err := s.slot(r)
		if err != nil || first == second {
			t.Fatalf("got %d and %d, %v", first, second, err)
		}
		before := time.Now()
		if _, _, err := s.slot(r); !errors.Is(err, transcode.ErrBusy) || time.Since(before) != slotWait {
			t.Errorf("got %v after %s", err, time.Since(before))
		}
		other := &request{Request: r.Request, App: auth.App{PasswordID: 2}}
		if _, _, err := s.slot(other); err != nil {
			t.Errorf("another app: %v", err)
		}
		time.AfterFunc(time.Second, leave)
		if n, _, err := s.slot(r); err != nil || n != first {
			t.Errorf("got %d, %v", n, err)
		}
	})
}

func FuzzID(f *testing.F) {
	for _, seed := range []string{"i1", "c22", "p3", "s4", "i0", "i-1", "i+1", "i01", "x1", "", "i", "i99999999999999999999", "7"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if id, ok := parseID(text); ok && id.String() != text {
			t.Errorf("%q became %q", text, id)
		}
	})
}

// FuzzRequest sends anything at all, first without a login and then with one.
func FuzzRequest(f *testing.F) {
	for _, seed := range [][3]string{
		{"ping.view", "u=jo&p=enc:6a6f&v=1.16.1&c=x", ""}, {"ping", "u=jo&t=00&s=x&v=1&c=x&f=json", ""}, {"getAlbumList2", "type=byYear&fromYear=2000&toYear=1990", ""},
		{"search3", "query=%22%22&songCount=5&songOffset=-1", ""}, {"stream", "id=i1&maxBitRate=320&format=mp3&timeOffset=9", ""}, {"createPlaylist", "", "name=x&songId=i1&songId=i2"},
		{"savePlayQueue", "id=i1&current=i1&position=99999999999", ""}, {"star", "id=i1&albumId=c1", ""}, {"scrobble", "id=i1&time=-1", ""}, {"getCoverArt", "id=p1&size=x", ""},
		{"getOpenSubsonicExtensions", "f=jsonp&callback=alert(1)", ""}, {"%zz", "%zz;=&&==", "%zz"}, {"getMusicDirectory", "id=1", ""}, {"updatePlaylist", "playlistId=p1&songIndexToRemove=0", ""},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}
	s := testServer(f)
	password, _, err := s.Apps.Add(f.Context(), 1, "fuzz")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, name, query, body string) {
		for _, login := range []string{"", "&v=1.16.1&c=fuzz&apiKey=" + password} {
			r := &http.Request{Method: "POST", URL: &url.URL{Path: Prefix + name, RawQuery: query + login}, Header: http.Header{}, RemoteAddr: "192.0.2.1:9"}
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Body = io.NopCloser(strings.NewReader(body))
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r.WithContext(t.Context()))
			if strings.Contains(w.Body.String(), password) {
				t.Errorf("the answer has the password in it: %s", w.Body)
			}
			var err error
			switch w.Header().Get("Content-Type") {
			case "application/json":
				err = json.Unmarshal(w.Body.Bytes(), new(any))
			default:
				err = xml.Unmarshal(w.Body.Bytes(), new(struct{}))
			}
			if err != nil {
				t.Errorf("%v: %s", err, w.Body)
			}
		}
	})
}

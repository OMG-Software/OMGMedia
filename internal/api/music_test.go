package api

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
)

// app is a music app that uses /rest/.
type app struct {
	*client
	user, password string
	id             int64
}

// app makes an app password for whoever has logged in.
func (c *client) app(user string) *app {
	c.Helper()
	var made struct {
		ID       int64
		Password string
	}
	c.want(201, "POST", "/api/v1/me/apps", `{"name":"Phone"}`, &made)
	return &app{c.client(), user, made.Password, made.ID}
}

// song is what the tests look at of songs, albums and so on.
type song struct {
	ID, Title, Name, Album, Artist, AlbumID, ArtistID, Parent, CoverArt, Suffix, ContentType, Path, Starred string
	IsDir                                                                                                   bool
	Track, Year, Duration, PlayCount, SongCount, SamplingRate                                               int
	Song                                                                                                    []song
}

type answer struct {
	Status, Version, Type string
	OpenSubsonic          bool
	Error                 *struct {
		Code    int
		Message string
	}
	OpenSubsonicExtensions []struct{ Name string }
	TokenInfo              struct{ Username string }
	User                   struct{ Username string }
	MusicFolders           struct {
		MusicFolder []struct {
			ID   int64
			Name string
		}
	}
	Indexes struct {
		Index []struct{ Artist []song }
		Child []song
	}
	Directory struct {
		ID, Parent, Name string
		Child            []song
	}
	Artists struct {
		Index []struct {
			Name   string
			Artist []song
		}
	}
	Artist struct {
		Name  string
		Album []song
	}
	Album         song
	Song          song
	AlbumList2    struct{ Album []song }
	Genres        struct{ Genre []struct{ Value string } }
	RandomSongs   struct{ Song []song }
	SearchResult3 struct{ Artist, Album, Song []song }
	Starred2      struct{ Artist, Album, Song []song }
	Playlists     struct{ Playlist []song }
	Playlist      struct {
		ID, Name, Owner string
		Public          bool
		SongCount       int
		Entry           []song
	}
	PlayQueue struct {
		Current  string
		Position int64
		Entry    []song
	}
	PlayQueueByIndex struct{ CurrentIndex *int }
	NowPlaying       struct {
		Entry []struct{ Title, Username, PlayerName string }
	}
	ScanStatus struct{ Count int }
}

func values(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	return v
}

func (a *app) login() url.Values {
	return values("u", a.user, "p", a.password, "v", "1.16.1", "c", "Test App", "f", "json")
}

// raw makes a request with a login.
func (a *app) raw(method, name string, kv ...string) *httptest.ResponseRecorder {
	a.Helper()
	q := a.login()
	for name, all := range values(kv...) {
		q[name] = all
	}
	return a.do(method, "/rest/"+name+"?"+q.Encode(), "")
}

func (f *fixture) decode(w *httptest.ResponseRecorder) (out answer) {
	f.Helper()
	var body map[string]answer
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		f.Fatalf("status %d: %v: %s", w.Code, err, w.Body)
	}
	return body["subsonic-response"]
}

// ask makes a request that has to work.
func (a *app) ask(name string, kv ...string) answer {
	a.Helper()
	out := a.decode(a.raw("GET", name, kv...))
	if out.Status != "ok" || out.Error != nil {
		a.Fatalf("%s %v: %+v", name, kv, out.Error)
	}
	return out
}

// refused makes a request that has to fail with a code.
func (a *app) refused(code int, name string, kv ...string) {
	a.Helper()
	if out := a.decode(a.raw("GET", name, kv...)); out.Error == nil || out.Status != "failed" || out.Error.Code != code {
		a.Errorf("%s %v: got %s, %+v; want %d", name, kv, out.Status, out.Error, code)
	}
}

func (a *app) find(title string) song {
	a.Helper()
	for _, s := range a.ask("search3", "query", "").SearchResult3.Song {
		if s.Title == title {
			return s
		}
	}
	a.Fatalf("there's no song %q", title)
	return song{}
}

func ids(songs []song) string {
	var all []string
	for _, s := range songs {
		all = append(all, s.ID)
	}
	return strings.Join(all, " ")
}

func hashed(password, salt string) string {
	sum := md5.Sum([]byte(password + salt))
	return hex.EncodeToString(sum[:])
}

func TestAppLogin(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	a := admin.app("jo")
	rest := values("v", "1.16.1", "c", "Test", "f", "json")
	with := func(kv ...string) string {
		q := values(kv...)
		for name, all := range rest {
			if !q.Has(name) {
				q[name] = all
			}
		}
		return q.Encode()
	}
	for name, tt := range map[string]struct {
		query string
		code  int // -1 if it works
	}{
		"password":           {with("u", "jo", "p", a.password), -1},
		"encoded":            {with("u", "jo", "p", "enc:"+hex.EncodeToString([]byte(a.password))), -1},
		"token":              {with("u", "jo", "t", hashed(a.password, "s4lt"), "s", "s4lt"), -1},
		"key":                {with("apiKey", a.password), -1},
		"wrong password":     {with("u", "jo", "p", "nonsense"), 40},
		"their own password": {with("u", "jo", "p", "password1"), 40},
		"token of their own": {with("u", "jo", "t", hashed("password1", "s4lt"), "s", "s4lt"), 40},
		"wrong user":         {with("u", "sam", "p", a.password), 40},
		"wrong key":          {with("apiKey", "password1"), 44},
		"two kinds":          {with("u", "jo", "apiKey", a.password), 43},
		"two others":         {with("u", "jo", "p", a.password, "t", "x", "s", "y"), 43},
		"no login":           {with(), 10},
		"no password":        {with("u", "jo"), 10},
		"no salt":            {with("u", "jo", "t", hashed(a.password, "s4lt")), 10},
		"no client":          {with("u", "jo", "p", a.password, "c", ""), 10},
		"no version":         {with("u", "jo", "p", a.password, "v", ""), 10},
		"too new":            {with("u", "jo", "p", a.password, "v", "2.0.0"), 30},
		"too old":            {with("u", "jo", "p", a.password, "v", "0.9"), 20},
	} {
		c := f.client()
		c.from = fmt.Sprintf("192.168.1.%d:5000", 30+len(name))
		for _, how := range []struct{ method, path, body, kind string }{
			{"GET", "/rest/ping.view?" + tt.query, "", ""}, {"GET", "/rest/ping?" + tt.query, "", ""}, {"GET", "//rest/ping?" + tt.query, "", ""},
			{"POST", "/rest/ping.view", tt.query, "application/x-www-form-urlencoded"},
		} {
			w := c.do(how.method, how.path, how.body, "Content-Type", how.kind)
			out := f.decode(w)
			if tt.code < 0 {
				if out.Status != "ok" || !out.OpenSubsonic || out.Version != "1.16.1" {
					t.Errorf("%s, %s: got %s", name, how.method, w.Body)
				}
			} else if w.Code != 200 || out.Error == nil || out.Error.Code != tt.code {
				t.Errorf("%s, %s: got %d, %s", name, how.method, w.Code, w.Body)
			}
		}
	}

	// What an app has works nowhere else, and what a browser has not here.
	c := f.client()
	for _, password := range []string{a.password, "enc:" + a.password} {
		c.want(401, "POST", "/api/v1/login", fmt.Sprintf(`{"name":"jo","password":%q}`, password), nil)
	}
	for _, path := range []string{"/api/v1/me", "/api/v1/items/1/stream", "/api/v1/libraries"} {
		c.want(401, "GET", path+"?"+a.login().Encode(), "", nil)
	}
	c.cookie = &http.Cookie{Name: cookieName, Value: a.password}
	c.want(401, "GET", "/api/v1/me", "", nil)
	if out := f.decode(admin.do("GET", "/rest/ping?"+rest.Encode(), "")); out.Error == nil || out.Error.Code != 10 {
		t.Errorf("a cookie opens /rest/: %+v", out)
	}

	// Without a login there's only one thing to see, which is XML by default.
	c = f.client()
	if w := c.do("GET", "/rest/getOpenSubsonicExtensions", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `<openSubsonicExtensions name="formPost">`) ||
		strings.Contains(w.Body.String(), "transcodeOffset") || w.Header().Get("Content-Type") != "text/xml; charset=utf-8" {
		t.Errorf("got %d %v: %s", w.Code, w.Header(), w.Body)
	}
	if w := a.raw("GET", "startScan"); w.Code != 404 || f.decode(w).Error == nil {
		t.Errorf("got %d: %s", w.Code, w.Body)
	}

	// It shows when it was last used, and by what.
	var list struct {
		Apps      []appJSON
		Addresses []string
	}
	admin.want(200, "GET", "/api/v1/me/apps", "", &list)
	if len(list.Apps) != 1 || list.Apps[0].Used == 0 || list.Apps[0].UsedBy != "Test" || !list.Apps[0].Works || list.Addresses == nil {
		t.Errorf("got %+v", list)
	}
	if w := admin.do("GET", "/api/v1/me/apps", ""); strings.Contains(w.Body.String(), a.password) {
		t.Error("the password can be read again")
	}

	// Others can't see or remove it. Once it's removed, it's no use at once.
	sam := f.viewer(admin)
	sam.want(200, "GET", "/api/v1/me/apps", "", &list)
	if len(list.Apps) != 0 {
		t.Errorf("sam sees %+v", list)
	}
	path := fmt.Sprintf("/api/v1/me/apps/%d", a.id)
	sam.want(404, "DELETE", path, "", nil)
	a.ask("ping")
	admin.want(204, "DELETE", path, "", nil)
	a.refused(40, "ping")

	// Nor is that of a user who's gone.
	b := sam.app("sam")
	b.ask("ping")
	me, err := f.server.Store.UserByName(t.Context(), "sam")
	if err != nil {
		t.Fatal(err)
	}
	admin.want(204, "DELETE", fmt.Sprintf("/api/v1/users/%d", me.ID), "", nil)
	b.refused(40, "ping")
}

func TestAppLoginThrottled(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	a := admin.app("jo")
	bad := *a
	bad.password = "wrong"
	for range 10 {
		bad.refused(40, "ping")
	}
	bad.refused(0, "ping")
	if w := a.raw("GET", "ping"); w.Header().Get("Retry-After") == "" || f.decode(w).Error == nil {
		t.Errorf("the right password gets in: %s", w.Body)
	}
	// Someone else isn't kept out, and nor is the web interface.
	b := *a
	b.client = f.client()
	b.from = "192.168.1.99:5000"
	b.ask("ping")
	f.client().want(200, "POST", "/api/v1/login", `{"name":"jo","password":"password1"}`, nil)
}

func TestAppsFromOtherWebsites(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	a := admin.app("jo")
	elsewhere := []string{"Origin", "http://player.example", "Sec-Fetch-Site", "cross-site"}
	path := "/rest/ping?" + a.login().Encode()
	for _, method := range []string{"GET", "POST"} {
		if w := a.do(method, path, "", elsewhere...); w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" ||
			w.Header().Get("Access-Control-Allow-Credentials") != "" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", method, w.Code, w.Header())
		}
	}
	if w := a.do("OPTIONS", path, "", elsewhere...); w.Code != 204 || w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("asking first: %d %v", w.Code, w.Header())
	}
	if w := a.do("DELETE", path, ""); w.Code != 405 {
		t.Errorf("got %d", w.Code)
	}
	if w := a.do("GET", path, "", "Host", "evil.example"); w.Code != 421 {
		t.Errorf("under another name: %d", w.Code)
	}
	// None of that helps with the rest, however it's written.
	for _, path := range []string{"/api/v1/me/apps", "/rest/../api/v1/me/apps", "/rest/%2e%2e/api/v1/me/apps", "//rest//api/v1/me/apps", "/rest/api/v1/me/apps"} {
		w := admin.do("POST", path, `{"name":"evil"}`, elsewhere...)
		if w.Code == 201 || strings.Contains(w.Body.String(), "password\":") {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if w := admin.do("GET", "/api/v1/me", "", elsewhere...); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("other websites can read the API")
	}
}

// secrets collects what's logged.
type secrets struct {
	mu sync.Mutex
	bytes.Buffer
}

func (s *secrets) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Buffer.Write(p)
}

func TestAppLoginIsNeverShown(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	_, root := admin.addSamples("music", "tone.flac")
	a := admin.app("jo")
	var logged secrets
	log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.server.Log, f.server.Music.Log = log, log
	a.handler = f.server.Handler()
	f.converting()

	flac := a.find("Test Tone & Friends")
	token := hashed(a.password, "s4lty")
	shown := []string{a.password, "wr0ng-one", "s4lty", token, "password1", hex.EncodeToString([]byte(a.password))}
	var paths []string
	for _, login := range []url.Values{
		a.login(), values("u", "jo", "p", "enc:"+shown[5], "v", "1.16.1", "c", "x"), values("u", "jo", "t", token, "s", "s4lty", "v", "1.16.1", "c", "x"),
		values("apiKey", a.password, "v", "1.16.1", "c", "x"), values("u", "jo", "p", "wr0ng-one", "v", "1.16.1", "c", "x"),
		values("apiKey", "wr0ng-one", "v", "1.16.1", "c", "x"), values("u", "jo", "p", "password1", "v", "1.16.1", "c", "x"),
	} {
		q := login.Encode()
		for _, name := range []string{
			"ping", "stream?id=" + flac.ID, "stream?format=mp3&id=" + flac.ID, "stream?id=i999", "getCoverArt?id=" + flac.ID, "getSong?id=x", "nothing",
			"ping&" + q, "ping.view/" + a.password, "getAlbumList2?type=" + a.password, "ping?%zz=" + a.password + ";x",
		} {
			path := "/rest/" + name
			if strings.Contains(name, "?") {
				path += "&" + q
			} else {
				path += "?" + q
			}
			paths = append(paths, path)
		}
	}
	check := func(what, text string) {
		t.Helper()
		for i, secret := range shown {
			if strings.Contains(text, secret) {
				t.Errorf("%s has secret %d in it: %s", what, i, text)
			}
		}
	}
	for i, path := range paths {
		if i%20 == 0 { // or it would only see that it has to wait
			a.from = fmt.Sprintf("192.168.2.%d:5000", i/20+1)
		}
		w := a.do("GET", strings.ReplaceAll(path, "%zz", "%2z%zz"), "")
		if strings.HasPrefix(w.Header().Get("Content-Type"), "text/") {
			check("an answer", w.Body.String())
		}
		check("a header", fmt.Sprint(w.Header()))
	}
	// Something that goes wrong on our side.
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	check("an answer", a.raw("GET", "stream", "id", flac.ID, "format", "mp3").Body.String())
	f.server.Store.Close()
	a.from = "192.168.3.1:5000"
	check("an answer", a.raw("GET", "getSong", "id", flac.ID).Body.String())
	check("the log", logged.String())
	if !strings.Contains(logged.String(), "path=/rest/ping") || !strings.Contains(logged.String(), "path=/rest/(unknown)") {
		t.Errorf("the log is %s", logged.String())
	}
}

func TestMusicApp(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	library, root := admin.addSamples("music", "tone.flac", "tone.mp3", "tone.m4a", "Loose.opus=tone.opus")
	a := admin.app("jo")
	sub := f.server.Events.Subscribe(1)
	defer sub.Close()
	expect := func(kind string) {
		t.Helper()
		for {
			select {
			case e := <-sub.C:
				if e.Type == kind {
					return
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no news of %s", kind)
			}
		}
	}

	folders := a.ask("getMusicFolders").MusicFolders.MusicFolder
	if len(folders) != 1 || folders[0].ID != library {
		t.Fatalf("got %+v", folders)
	}
	artists := a.ask("getArtists").Artists.Index
	if len(artists) != 1 || artists[0].Name != "B" || artists[0].Artist[0].Name != "Björk Example" {
		t.Fatalf("got %+v", artists)
	}
	artist := a.ask("getArtist", "id", artists[0].Artist[0].ID).Artist
	if len(artist.Album) != 1 || artist.Album[0].Name != "Samples" {
		t.Fatalf("got %+v", artist)
	}
	album := a.ask("getAlbum", "id", artist.Album[0].ID).Album
	if len(album.Song) != 2 || album.SongCount != 2 || album.Year != 2026 {
		t.Fatalf("got %+v", album)
	}
	flac := album.Song[slices.IndexFunc(album.Song, func(s song) bool { return s.Suffix == "flac" })]
	mp3 := album.Song[slices.IndexFunc(album.Song, func(s song) bool { return s.Suffix == "mp3" })]
	if flac.Title != "Test Tone & Friends" || flac.AlbumID != album.ID || flac.ContentType != "audio/flac" || flac.Path != "Björk Example/Samples/01 - Test Tone & Friends.flac" {
		t.Errorf("got %+v", flac)
	}
	if got := a.ask("getSong", "id", flac.ID).Song; got.ID != flac.ID {
		t.Errorf("got %+v", got)
	}
	root2 := a.ask("getMusicDirectory", "id", fmt.Sprint(library)).Directory
	if len(root2.Child) != 4 {
		t.Errorf("the folder has %+v", root2)
	}
	if again := a.ask("getMusicDirectory", "id", root2.ID).Directory; len(again.Child) != 4 {
		t.Errorf("the folder has %+v", again)
	}
	if got := a.ask("getIndexes").Indexes; len(got.Child) != 4 {
		t.Errorf("got %+v", got)
	}
	if got := a.ask("getAlbumList2", "type", "newest").AlbumList2.Album; len(got) != 1 {
		t.Errorf("got %+v", got)
	}
	if got := a.ask("search3", "query", "bjork").SearchResult3; len(got.Artist) != 1 || len(got.Album) != 1 || len(got.Song) != 2 {
		t.Errorf("got %+v", got)
	}
	if got := a.ask("search3", "query", `""`, "songCount", "3", "songOffset", "2").SearchResult3; len(got.Song) != 2 {
		t.Errorf("got %+v", got)
	}
	if got := a.ask("getScanStatus").ScanStatus; got.Count != 4 {
		t.Errorf("got %+v", got)
	}
	for _, name := range []string{
		"getLicense", "tokenInfo", "getUser", "getGenres", "getRandomSongs", "getBookmarks", "getPodcasts", "getInternetRadioStations", "getStarred", "getPlayQueue",
		"getPlayQueueByIndex", "getNowPlaying", "getVideos", "getShares",
	} {
		a.ask(name)
	}
	a.refused(70, "getSong", "id", "i999")
	a.refused(70, "getSong", "id", "c1")
	a.refused(70, "getAlbum", "id", "7")
	a.refused(10, "getSong")
	a.refused(10, "getAlbumList2")
	a.refused(10, "getAlbumList2", "type", "newest", "size", "x")
	a.refused(50, "getUser", "username", "sam")

	// Pictures.
	for _, id := range []string{flac.CoverArt, album.CoverArt, artists[0].Artist[0].CoverArt} {
		if w := a.raw("GET", "getCoverArt", "id", id, "size", "300"); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.Len() < 100 {
			t.Errorf("%s: %d %v", id, w.Code, w.Header())
		}
	}
	a.refused(70, "getCoverArt", "id", a.find("tone").CoverArt)

	// The file, whole and in part.
	file, err := os.ReadFile(filepath.Join(root, "tone.flac"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stream", "stream.view", "download"} {
		w := a.raw("GET", name, "id", flac.ID)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), file) || w.Header().Get("Content-Type") != "audio/flac" || w.Header().Get("Accept-Ranges") != "bytes" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	q := a.login()
	q.Set("id", flac.ID)
	if w := a.do("GET", "/rest/stream?"+q.Encode(), "", "Range", "bytes=100-199"); w.Code != 206 || !bytes.Equal(w.Body.Bytes(), file[100:200]) {
		t.Errorf("a part: %d %v", w.Code, w.Header())
	}
	if w := a.raw("HEAD", "stream", "id", flac.ID, "format", "raw", "maxBitRate", "32", "timeOffset", "1"); w.Code != 200 || w.Header().Get("Content-Length") != fmt.Sprint(len(file)) {
		t.Errorf("raw: %d %v", w.Code, w.Header())
	}
	a.refused(70, "stream", "id", "i999")

	// Being sent something isn't playing it.
	if got := a.ask("getSong", "id", flac.ID).Song; got.PlayCount != 0 {
		t.Errorf("played %d times", got.PlayCount)
	}
	a.ask("scrobble", "id", flac.ID, "submission", "false")
	if got := a.ask("getNowPlaying").NowPlaying.Entry; len(got) != 1 || got[0].Username != "jo" || got[0].PlayerName != "Test App" {
		t.Errorf("got %+v", got)
	}
	if got := f.server.Uses.Of(filepath.Join(root, "tone.flac")); !slices.Contains(got, "played by jo") {
		t.Errorf("the file is %v", got)
	}
	a.ask("scrobble", "id", flac.ID, "time", "1700000000000")
	expect("progress")
	if got := a.ask("getSong", "id", flac.ID).Song; got.PlayCount != 1 {
		t.Errorf("played %d times", got.PlayCount)
	}
	if got := a.ask("getAlbumList2", "type", "frequent").AlbumList2.Album; len(got) != 1 || got[0].PlayCount != 1 {
		t.Errorf("got %+v", got)
	}

	// Stars go both ways.
	a.ask("star", "id", flac.ID, "albumId", album.ID)
	expect("stars")
	var item itemJSON
	number := strings.TrimPrefix(flac.ID, "i")
	admin.want(200, "GET", "/api/v1/items/"+number, "", &item)
	if !item.Starred {
		t.Error("the star doesn't show")
	}
	var c struct{ Starred bool }
	admin.want(200, "GET", "/api/v1/containers/"+strings.TrimPrefix(album.ID, "c"), "", &c)
	if !c.Starred {
		t.Error("the album's star doesn't show")
	}
	admin.want(204, "PUT", "/api/v1/items/"+number+"/star", `{"starred":false}`, nil)
	expect("stars")
	if got := a.ask("getStarred2").Starred2; len(got.Song) != 0 || len(got.Album) != 1 {
		t.Errorf("got %+v", got)
	}
	admin.want(404, "PUT", "/api/v1/containers/999/star", `{"starred":true}`, nil)
	a.refused(70, "star", "id", "p1")
	a.refused(10, "star")

	// So do playlists.
	list := a.ask("createPlaylist", "name", "From the app", "songId", mp3.ID).Playlist
	expect("playlist")
	if list.SongCount != 1 || list.Owner != "jo" {
		t.Errorf("got %+v", list)
	}
	var lists struct{ Playlists []playlistJSON }
	admin.want(200, "GET", "/api/v1/playlists", "", &lists)
	if len(lists.Playlists) != 1 || lists.Playlists[0].Name != "From the app" || lists.Playlists[0].Items != 1 {
		t.Fatalf("got %+v", lists)
	}
	path := fmt.Sprintf("/api/v1/playlists/%d", lists.Playlists[0].ID)
	admin.want(200, "POST", path+"/items", `{"item_ids":[`+number+`]}`, nil)
	if got := a.ask("getPlaylist", "id", list.ID).Playlist; ids(got.Entry) != mp3.ID+" "+flac.ID {
		t.Errorf("got %+v", got)
	}
	a.ask("updatePlaylist", "playlistId", list.ID, "songIndexToRemove", "0", "public", "true", "name", "Ours")
	expect("playlist")
	admin.want(200, "GET", "/api/v1/playlists", "", &lists)
	if p := lists.Playlists[0]; p.Name != "Ours" || !p.Shared || p.Items != 1 {
		t.Errorf("got %+v", p)
	}

	// Another user sees what's shared, and can't change it.
	sam := f.viewer(admin)
	b := sam.app("sam")
	if got := b.ask("getPlaylists").Playlists.Playlist; len(got) != 1 {
		t.Errorf("got %+v", got)
	}
	b.refused(50, "deletePlaylist", "id", list.ID)
	b.refused(50, "createPlaylist", "playlistId", list.ID, "songId", mp3.ID)
	admin.want(200, "PATCH", path, `{"shared":false}`, nil)
	for _, name := range []string{"getPlaylist", "getCoverArt", "deletePlaylist"} {
		b.refused(70, name, "id", list.ID)
	}
	b.refused(70, "updatePlaylist", "playlistId", list.ID, "name", "Mine")
	if got := b.ask("getStarred2").Starred2; len(got.Album) != 0 {
		t.Errorf("sam sees jo's stars: %+v", got)
	}
	a.ask("deletePlaylist", "id", list.ID)
	admin.want(404, "GET", path, "", nil)

	// The queue.
	a.ask("savePlayQueue", "id", flac.ID, "id", mp3.ID, "current", mp3.ID, "position", "1500")
	if got := a.ask("getPlayQueue").PlayQueue; ids(got.Entry) == "" || got.Current != mp3.ID || got.Position != 1500 {
		t.Errorf("got %+v", got)
	}
	if got := b.ask("getPlayQueue").PlayQueue; len(got.Entry) != 0 {
		t.Errorf("sam has %+v", got)
	}
	a.refused(10, "savePlayQueue", "id", flac.ID, "current", mp3.ID)
	a.refused(10, "savePlayQueueByIndex", "id", flac.ID, "currentIndex", "1")
	a.ask("savePlayQueueByIndex", "id", flac.ID, "currentIndex", "0")
	if got := a.ask("getPlayQueueByIndex").PlayQueueByIndex; got.CurrentIndex == nil || *got.CurrentIndex != 0 {
		t.Errorf("got %+v", got)
	}

	// IDs stay when a file is renamed.
	if err := os.Rename(filepath.Join(root, "tone.flac"), filepath.Join(root, "renamed.flac")); err != nil {
		t.Fatal(err)
	}
	admin.rescan(library)
	if got := a.ask("getSong", "id", flac.ID).Song; got.AlbumID != album.ID || got.ArtistID != flac.ArtistID {
		t.Errorf("got %+v", got)
	}
	if w := a.raw("GET", "stream", "id", flac.ID); !bytes.Equal(w.Body.Bytes(), file) {
		t.Errorf("got %d", w.Code)
	}
	// And what's missing isn't shown.
	if err := os.Remove(filepath.Join(root, "renamed.flac")); err != nil {
		t.Fatal(err)
	}
	admin.rescan(library)
	a.refused(70, "getSong", "id", flac.ID)
	a.refused(70, "stream", "id", flac.ID)
	a.refused(70, "getCoverArt", "id", flac.ID)
}

func (c *client) rescan(library int64) {
	c.Helper()
	sub := c.server.Events.Subscribe(1)
	defer sub.Close()
	c.want(202, "POST", fmt.Sprintf("/api/v1/libraries/%d/scan", library), "", nil)
	c.waitForScan(sub, library)
}

// Apps only get to see music.
func TestAppsDontSeeFilms(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	library, _ := admin.addSamples("videos", "Plain Film.mp4=h264-aac.mp4")
	a := admin.app("jo")
	if got := a.ask("getMusicFolders").MusicFolders.MusicFolder; len(got) != 0 {
		t.Errorf("got %+v", got)
	}
	if got := a.ask("search3", "query", "").SearchResult3; len(got.Song)+len(got.Album)+len(got.Artist) != 0 {
		t.Errorf("got %+v", got)
	}
	item := fmt.Sprintf("i%d", admin.item("plain"))
	for _, name := range []string{"getSong", "stream", "download", "getCoverArt", "star", "scrobble"} {
		a.refused(70, name, "id", item)
	}
	a.refused(70, "getMusicDirectory", "id", fmt.Sprint(library))
	for i := range 5 {
		for _, name := range []string{"getMusicDirectory", "getCoverArt", "star"} {
			a.refused(70, name, "id", fmt.Sprintf("c%d", i+1))
		}
	}
	if got := a.ask("createPlaylist", "name", "x", "songId", item).Playlist; got.SongCount != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestConvertedForApps(t *testing.T) {
	f := newFixture(t)
	f.converting()
	admin := f.admin()
	admin.addSamples("music", "tone.flac", "tone.opus")
	a := admin.app("jo")
	if got := a.ask("getOpenSubsonicExtensions").OpenSubsonicExtensions; len(got) != 4 {
		t.Errorf("got %+v", got)
	}
	flac, opus := a.find("Test Tone & Friends"), a.find("tone") // the first is only one second long
	prober := probe.Prober{Program: "ffprobe"}
	length := func(of song, kv ...string) (string, time.Duration) {
		t.Helper()
		w := a.raw("GET", "stream", append(kv, "id", of.ID)...)
		if w.Code != 200 || w.Header().Get("Content-Length") != "" || w.Header().Get("Accept-Ranges") != "none" {
			t.Fatalf("%v: %d %v: %.200s", kv, w.Code, w.Header(), w.Body)
		}
		path := filepath.Join(t.TempDir(), "song")
		if err := os.WriteFile(path, w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := prober.Probe(t.Context(), path, media.Audio)
		if err != nil {
			t.Fatal(err)
		}
		return w.Header().Get("Content-Type") + " " + info.Streams[0].Codec, info.Duration
	}
	near := func(got, want time.Duration) bool {
		return got > want-200*time.Millisecond && got < want+200*time.Millisecond
	}
	whole := 2 * time.Second
	kind, all := length(opus, "format", "mp3", "maxBitRate", "128")
	if kind != "audio/mpeg mp3" || !near(all, whole) {
		t.Errorf("got %s, %s", kind, all)
	}
	if kind, rest := length(opus, "format", "aac", "timeOffset", "1"); kind != "audio/aac aac" || !near(rest, whole-time.Second) {
		t.Errorf("got %s, %s", kind, rest)
	}
	if kind, rest := length(opus, "timeOffset", "1"); kind != "audio/mpeg mp3" || !near(rest, whole-time.Second) {
		t.Errorf("got %s, %s", kind, rest)
	}
	if kind, all := length(flac, "maxBitRate", "64"); kind != "audio/mpeg mp3" || !near(all, time.Second) {
		t.Errorf("got %s, %s", kind, all)
	}
	a.refused(0, "stream", "id", flac.ID, "timeOffset", "100")
	if w := a.raw("HEAD", "stream", "id", flac.ID, "format", "mp3"); w.Code != 200 || w.Header().Get("Content-Type") != "audio/mpeg" {
		t.Errorf("got %d %v", w.Code, w.Header())
	}
	if jobs := f.server.Convert.List(); len(jobs) != 0 {
		t.Errorf("still converting %+v", jobs)
	}
}

// bigSong makes a song too large to be sent at once.
func (c *client) bigSong(root string, library int64) {
	c.Helper()
	path := filepath.Join(root, "tone.mp3")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		c.Fatal(err)
	}
	_, err = file.Write(make([]byte, 64<<20))
	if err := file.Close(); err != nil {
		c.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		c.Fatal(err)
	}
	if err != nil {
		c.Fatal(err)
	}
	c.rescan(library)
}

func TestRemovingAPasswordEndsStreams(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	library, root := admin.addSamples("music", "tone.mp3")
	admin.bigSong(root, library)
	server := httptest.NewServer(f.handler)
	defer server.Close()
	sam := f.viewer(admin)
	me, err := f.server.Store.UserByName(t.Context(), "sam")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		app    *app
		remove func(a *app)
	}{
		"revoked": {admin.app("jo"), func(a *app) { admin.want(204, "DELETE", fmt.Sprintf("/api/v1/me/apps/%d", a.id), "", nil) }},
		"no user": {sam.app("sam"), func(*app) { admin.want(204, "DELETE", fmt.Sprintf("/api/v1/users/%d", me.ID), "", nil) }},
	} {
		song := tt.app.ask("search3", "query", "").SearchResult3.Song[0]
		q := tt.app.login()
		q.Set("id", song.ID)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		r, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/rest/stream?"+q.Encode(), nil)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(answer.Body, make([]byte, 1000)); err != nil {
			t.Fatal(err)
		}
		tt.remove(tt.app)
		n, err := io.Copy(io.Discard, answer.Body)
		answer.Body.Close()
		if err == nil || ctx.Err() != nil || n >= 60<<20 {
			t.Errorf("%s: it went on for %d bytes, %v", name, n, err)
		}
	}
}

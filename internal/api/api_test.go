package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/manage"
	"github.com/OMG-Software/OMGMedia/internal/online"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subsonic"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

const (
	thisMachine = "127.0.0.1:5000"
	elsewhere   = "192.168.1.20:5000"
)

type fixture struct {
	*testing.T
	server  *Server
	handler http.Handler
	path    string // the database

	turnedAway []netip.Addr // by casting
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{T: t, path: filepath.Join(t.TempDir(), "test.db")}
	f.open()
	return f
}

// open starts a server on the database, as a restart would.
func (f *fixture) open() {
	f.Helper()
	db, err := store.Open(f.Context(), f.path)
	if err != nil {
		f.Fatal(err)
	}
	cache, err := artwork.OpenCache(f.TempDir(), 10<<20, "ffmpeg")
	if err != nil {
		f.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	manager := &library.Manager{Interval: time.Hour, Scanner: &library.Scanner{
		Store: db, Prober: probe.Prober{Program: "ffprobe"}, Log: log,
	}}
	uses := &stream.Uses{}
	files := &manage.Manager{
		Store: db, Libraries: manager, Prober: manager.Scanner.Prober, Artwork: cache, Log: log, MaxUpload: 1 << 30, Using: uses.Of,
	}
	f.server = &Server{
		Store: db, Auth: auth.New(db), Libraries: manager, Artwork: cache, Events: &events.Hub{},
		// Nothing runs it, so it never asks anyone anything.
		Online: online.New(online.Config{Store: db, Artwork: cache, KeyFile: filepath.Join(f.TempDir(), "tmdb.key"), Log: log}),
		Manage: files, Uses: uses, Log: log, Hosts: []string{"media.example"},
	}
	cache.Online = artwork.Folder(f.TempDir())
	apps, err := auth.NewApps(db, make([]byte, 32))
	if err != nil {
		f.Fatal(err)
	}
	f.server.Apps = apps
	f.server.Music = &subsonic.Server{
		Store: db, Apps: apps, Artwork: cache, Uses: uses, Version: "test", Log: log,
		Progress: f.server.PublishProgress, Playlist: f.server.PublishPlaylist, Stars: f.server.PublishStars, Used: f.server.PublishApps,
	}
	f.server.Online.Changed = f.server.PublishOnline
	manager.Changed, manager.Prepare, files.Changed = f.server.PublishScan, files.Prepare, f.server.PublishItems
	f.handler = f.server.Handler()

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := manager.Run(ctx); err != nil {
			f.Error(err)
		}
	})
	f.Cleanup(func() { cancel(); wg.Wait(); db.Close() })
}

// client is someone using the API, with or without a login.
type client struct {
	*fixture
	from   string
	cookie *http.Cookie
}

func (f *fixture) client() *client { return &client{fixture: f, from: elsewhere} }

func (c *client) do(method, path, body string, header ...string) *httptest.ResponseRecorder {
	c.Helper()
	r := httptest.NewRequest(method, "http://192.168.1.5:8080"+path, strings.NewReader(body))
	r.RemoteAddr = c.from
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			r.Host = header[i+1]
		} else {
			r.Header.Set(header[i], header[i+1])
		}
	}
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, r)
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == cookieName {
			c.cookie = cookie
		}
	}
	return w
}

// want makes a request, checks its status and decodes the answer.
func (c *client) want(status int, method, path, body string, into any) {
	c.Helper()
	w := c.do(method, path, body)
	if w.Code != status {
		c.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			c.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
}

func (f *fixture) admin() *client {
	f.Helper()
	c := f.client()
	c.from = thisMachine
	c.want(201, "POST", "/api/v1/setup", `{"name":"jo","password":"password1"}`, nil)
	return c
}

func (f *fixture) viewer(admin *client) *client {
	f.Helper()
	admin.want(201, "POST", "/api/v1/users", `{"name":"sam","password":"password2","role":"viewer"}`, nil)
	c := f.client()
	c.want(200, "POST", "/api/v1/login", `{"name":"sam","password":"password2"}`, nil)
	return c
}

func TestSetup(t *testing.T) {
	f := newFixture(t)
	c := f.client()
	var state struct{ Needed, Guests bool }
	c.want(200, "GET", "/api/v1/setup", "", &state)
	if !state.Needed || state.Guests {
		t.Errorf("got %+v", state)
	}
	// From any machine, and without a code.
	const account = `{"name":"jo","password":"password1"}`
	c.want(201, "POST", "/api/v1/setup", account, nil)
	if c.cookie == nil || !c.cookie.HttpOnly || c.cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie is %+v", c.cookie)
	}
	c.want(200, "GET", "/api/v1/me", "", nil)
	c.want(409, "POST", "/api/v1/setup", account, nil)

	old := *c.cookie
	c.want(204, "POST", "/api/v1/logout", "", nil)
	c.cookie = &old
	c.want(401, "GET", "/api/v1/me", "", nil)
}

func TestWhoMayDoWhat(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	viewer := f.viewer(admin)
	nobody := f.client()
	forAdmins := []string{
		"GET /guests", "PUT /guests", "GET /users", "GET /folders", "POST /users", "PATCH /users/1", "DELETE /users/1", "POST /libraries",
		"GET /transcodes", "DELETE /transcodes/x", "GET /devices", "PATCH /devices/x", "DELETE /devices/x", "POST /devices/x/recording",
		"GET /profiles", "POST /profiles/reload", "POST /recording/stop", "GET /recording/bundle", "DELETE /recording",
		"PATCH /libraries/1", "DELETE /libraries/1", "POST /libraries/1/scan",
		"GET /libraries/1/folders", "GET /items/1/edits", "PATCH /items/1", "PUT /items/1/artwork", "DELETE /items/1/artwork",
		"POST /items/1/move", "DELETE /items/1", "POST /items/bulk", "GET /trash", "POST /trash/restore", "POST /trash/delete",
		"GET /prepared", "GET /prepared/ready", "DELETE /prepared", "POST /items/1/prepared", "DELETE /items/1/prepared",
		"GET /online", "PUT /online/key", "DELETE /online/key", "POST /libraries/1/online", "GET /items/1/online", "DELETE /items/1/online",
		"POST /items/1/online", "GET /containers/1/online", "DELETE /containers/1/online", "POST /containers/1/online",
		"GET /uploads", "POST /uploads", "GET /uploads/x", "PUT /uploads/x", "POST /uploads/x/finish", "DELETE /uploads/x",
	}
	forAll := []string{
		"GET /me", "PUT /me/password", "GET /me/apps", "POST /me/apps", "DELETE /me/apps/1", "PUT /items/1/star", "PUT /containers/1/star", "GET /libraries", "GET /libraries/1/items", "GET /libraries/1/containers",
		"GET /containers/1", "GET /containers/1/children", "GET /containers/1/artwork", "GET /search", "GET /items/1", "GET /items/1/artwork",
		"GET /items/1/stream", "HEAD /items/1/stream", "GET /items/1/prepared/1", "HEAD /items/1/prepared/1", "POST /items/1/playback", "PUT /items/1/progress", "GET /events",
		"GET /items/1/subtitles/e1", "PUT /me/subtitles", "PUT /me/sound", "GET /streams/x/index.m3u8", "GET /streams/x/0.m4s", "DELETE /players/x", "PATCH /renderers/x",
		"GET /renderers", "GET /cast/sessions", "POST /cast/sessions", "GET /cast/sessions/1", "POST /cast/sessions/1/commands",
		"PUT /items/1/playing", "GET /playlists", "POST /playlists", "GET /playlists/1", "PATCH /playlists/1", "DELETE /playlists/1",
		"GET /playlists/1/artwork", "GET /playlists/1/items", "POST /playlists/1/items", "POST /playlists/1/remove", "POST /playlists/1/move", "POST /logout",
	}
	for _, route := range append(slices.Clone(forAdmins), forAll...) {
		method, path, _ := strings.Cut(route, " ")
		if w := nobody.do(method, "/api/v1"+path, ""); w.Code != 401 {
			t.Errorf("%s without a login: %d", route, w.Code)
		}
	}
	// Guest access only opens some of them, and never to a private library.
	admin.want(200, "PUT", "/api/v1/guests", `{"enabled":true}`, nil)
	forGuests := map[string]int{
		"GET /me": 200, "GET /libraries": 200, "GET /search": 200, "GET /events": 0, // which doesn't end
		"DELETE /players/x":      204,
		"GET /libraries/1/items": 404, "GET /libraries/1/containers": 404, "GET /containers/1": 404, "GET /containers/1/children": 404,
		"GET /containers/1/artwork": 404, "GET /items/1": 404, "GET /items/1/artwork": 404, "GET /items/1/stream": 404, "HEAD /items/1/stream": 404,
		"GET /items/1/prepared/1": 404, "HEAD /items/1/prepared/1": 404, "GET /items/1/subtitles/e1": 404, "POST /items/1/playback": 404,
		"PUT /items/1/playing": 404, "GET /streams/x/index.m3u8": 404, "GET /streams/x/0.m4s": 404,
	}
	for _, route := range append(slices.Clone(forAdmins), forAll...) {
		want, open := forGuests[route]
		if !open {
			want = 401
		}
		if want == 0 {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		if w := nobody.do(method, "/api/v1"+path, ""); w.Code != want {
			t.Errorf("%s as a guest: %d, want %d", route, w.Code, want)
		}
	}
	admin.want(200, "PUT", "/api/v1/guests", `{"enabled":false}`, nil)
	nobody.want(401, "GET", "/api/v1/me", "", nil)
	for _, route := range forAdmins {
		method, path, _ := strings.Cut(route, " ")
		if w := viewer.do(method, "/api/v1"+path, ""); w.Code != 403 {
			t.Errorf("%s as a viewer: %d", route, w.Code)
		}
	}
	nobody.want(200, "GET", "/healthz", "", nil)
	nobody.want(404, "GET", "/api/v1/nothing", "", nil)

	// Removing a user logs them out.
	var list struct{ Users []userJSON }
	admin.want(200, "GET", "/api/v1/users", "", &list)
	if len(list.Users) != 2 {
		t.Fatalf("users are %+v", list.Users)
	}
	admin.want(204, "DELETE", fmt.Sprintf("/api/v1/users/%d", list.Users[1].ID), "", nil)
	viewer.want(401, "GET", "/api/v1/me", "", nil)
	admin.want(409, "DELETE", fmt.Sprintf("/api/v1/users/%d", list.Users[0].ID), "", nil)
}

func TestLoginThrottled(t *testing.T) {
	f := newFixture(t)
	f.admin()
	c := f.client()
	var w *httptest.ResponseRecorder
	for range 11 {
		w = c.do("POST", "/api/v1/login", `{"name":"jo","password":"a guess"}`)
	}
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("status %d, headers %v", w.Code, w.Header())
	}
	c.from = "192.168.1.21:5000"
	c.want(200, "POST", "/api/v1/login", `{"name":"jo","password":"password1"}`, nil)
}

func TestProtection(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	for host, want := range map[string]int{
		"192.168.1.5:8080": 200, "[fd00::5]:8080": 200, "localhost:8080": 200, "Media.Example": 200, "media.example.:8080": 200,
		"evil.example:8080": 421, "media.example.evil.example": 421, "192.168.1.5.evil.example": 421, "": 421,
	} {
		if w := c.do("GET", "/api/v1/me", "", "Host", host); w.Code != want {
			t.Errorf("host %q: %d, want %d", host, w.Code, want)
		}
	}
	library := `{"kind":"videos","root":"/nowhere","dlna_visible":false}`
	for name, header := range map[string][]string{
		"cross-site":    {"Sec-Fetch-Site", "cross-site"},
		"same-site":     {"Sec-Fetch-Site", "same-site"},
		"other origin":  {"Origin", "http://evil.example"},
		"other port":    {"Origin", "http://192.168.1.5:9999"},
		"opaque origin": {"Origin", "null"},
	} {
		if w := c.do("POST", "/api/v1/libraries", library, header...); w.Code != 403 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := c.do("POST", "/api/v1/libraries", library, "Origin", "http://192.168.1.5:8080"); w.Code != 400 {
		t.Errorf("same origin: %d", w.Code) // refused only because there's no such folder
	}
	if w := c.do("POST", "/api/v1/libraries", library, "Content-Type", "text/plain"); w.Code != 415 {
		t.Errorf("not JSON: %d", w.Code)
	}
	c.want(413, "POST", "/api/v1/libraries", `{"name":"`+strings.Repeat("x", maxBody)+`"}`, nil)
	c.want(400, "POST", "/api/v1/libraries", `{"nmae":"x"}`, nil)
	c.want(400, "POST", "/api/v1/libraries", `{} {}`, nil)
}

// addSamples adds a library of samples and waits until it has been scanned.
// Each is the name of a sample, or "new name=sample".
func (c *client) addSamples(kind string, names ...string) (id int64, root string) {
	c.Helper()
	dir := testmedia.Dir(c.T)
	root = filepath.Join(c.TempDir(), "Media")
	if err := os.Mkdir(root, 0o755); err != nil {
		c.Fatal(err)
	}
	old := time.Now().Add(-time.Hour) // so it isn't taken for a file still being copied
	for _, name := range names {
		name, sample, renamed := strings.Cut(name, "=")
		if !renamed {
			sample = name
		}
		data, err := os.ReadFile(filepath.Join(dir, sample))
		if err != nil {
			c.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			c.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			c.Fatal(err)
		}
	}
	me, err := c.server.Store.UserByName(c.Context(), "jo")
	if err != nil {
		c.Fatal(err)
	}
	sub := c.server.Events.Subscribe(me.ID)
	defer sub.Close()
	var lib libraryJSON
	c.want(201, "POST", "/api/v1/libraries", fmt.Sprintf(`{"kind":%q,"root":%q,"dlna_visible":false}`, kind, root), &lib)
	c.waitForScan(sub, lib.ID)
	return lib.ID, root
}

func (c *client) waitForScan(sub *events.Subscription, id int64) {
	c.Helper()
	for {
		select {
		case e := <-sub.C:
			if s, ok := e.Data.(scanJSON); ok && s.LibraryID == id && !s.Scanning {
				if s.Failed || s.Unavailable {
					c.Fatalf("scan ended with %+v", s)
				}
				return
			}
		case <-time.After(30 * time.Second):
			c.Fatal("the scan didn't finish")
		}
	}
}

func TestBrowseAndPlay(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, root := admin.addSamples("videos", "Plain Film.mp4=h264-aac.mp4", "Loud Film.mkv=h264-dts.mkv", "Bright Film.mp4=hevc-hdr10-aac.mp4")
	c := f.viewer(admin)

	var libs struct{ Libraries []libraryJSON }
	c.want(200, "GET", "/api/v1/libraries", "", &libs)
	if len(libs.Libraries) != 1 || libs.Libraries[0].Items != 3 || libs.Libraries[0].Name != "Media" || libs.Libraries[0].Root != "" {
		t.Errorf("a viewer sees %+v", libs)
	}
	admin.want(200, "GET", "/api/v1/libraries", "", &libs)
	if libs.Libraries[0].Root != root {
		t.Errorf("an admin sees %+v", libs)
	}

	// Paging gives each item once.
	var all []int64
	for offset := range 4 {
		var list listJSON
		c.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/items?limit=1&offset=%d", id, offset), "", &list)
		if list.Total != 3 {
			t.Errorf("total is %d", list.Total)
		}
		for _, item := range list.Items {
			all = append(all, item.ID)
		}
	}
	slices.Sort(all)
	if len(slices.Compact(all)) != 3 {
		t.Errorf("pages held %v", all)
	}
	for _, bad := range []string{"limit=0", "limit=501", "limit=x", "offset=-1"} {
		c.want(400, "GET", "/api/v1/search?q=a&"+bad, "", nil)
	}

	// Folders lead to the same items.
	var top, inside listJSON
	c.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/containers?kind=folder", id), "", &top)
	if len(top.Containers) != 1 || top.Total != 1 {
		t.Fatalf("folders are %+v", top)
	}
	c.want(200, "GET", fmt.Sprintf("/api/v1/containers/%d/children", top.Containers[0].ID), "", &inside)
	if len(inside.Items) != 3 || inside.Total != 3 {
		t.Errorf("the folder holds %+v", inside)
	}
	c.want(400, "GET", fmt.Sprintf("/api/v1/libraries/%d/containers?kind=shoe", id), "", nil)
	c.want(404, "GET", "/api/v1/containers/999/children", "", nil)

	find := func(q string) itemJSON {
		t.Helper()
		var list listJSON
		c.want(200, "GET", "/api/v1/search?q="+q, "", &list)
		if len(list.Items) != 1 || list.Total != 1 {
			t.Fatalf("searching for %s found %+v", q, list)
		}
		return list.Items[0]
	}
	type decision struct {
		Method, URL string
		MIMEType    string `json:"mime_type"`
		Reasons     []string
		Position    float64
	}
	ask := func(item itemJSON, body string) (d decision) {
		t.Helper()
		c.want(200, "POST", fmt.Sprintf("/api/v1/items/%d/playback", item.ID), body, &d)
		return d
	}
	film := find("plain+film")
	d := ask(film, `{}`)
	if d.Method != "direct" || d.MIMEType != "video/mp4" || len(d.Reasons) != 0 {
		t.Fatalf("got %+v", d)
	}
	if d := ask(find("loud"), `{}`); d.Method != "none" || d.URL != "" || len(d.Reasons) != 2 {
		t.Errorf("got %+v", d)
	}
	hdr := find("bright")
	if d := ask(hdr, `{}`); d.Method != "none" {
		t.Errorf("got %+v", d)
	}
	if d := ask(hdr, `{"capabilities":{"containers":[{"name":"mp4","video":["hevc"],"audio":["aac"]}],"hdr":["hdr10"]}}`); d.Method != "direct" {
		t.Errorf("got %+v", d)
	}

	data, err := os.ReadFile(filepath.Join(root, "Plain Film.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.do("GET", d.URL, ""); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Errorf("whole file: %d, %d bytes", w.Code, w.Body.Len())
	}
	w := c.do("GET", d.URL, "", "Range", "bytes=100-199")
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[100:200]) || w.Header().Get("Cache-Control") == "no-store" {
		t.Errorf("range: %d, %d bytes, %v", w.Code, w.Body.Len(), w.Header())
	}

	picture := fmt.Sprintf("/api/v1/items/%d/artwork", film.ID)
	w = c.do("GET", picture+"?size=thumbnail", "")
	if w.Code != 200 {
		t.Fatalf("artwork: %d %s", w.Code, w.Body)
	}
	if size, err := jpeg.DecodeConfig(w.Body); err != nil || size.Width > 160 || size.Height > 160 {
		t.Errorf("artwork is %+v, %v", size, err)
	}
	if w := c.do("GET", picture+"?size=thumbnail", "", "If-None-Match", w.Header().Get("ETag")); w.Code != 304 {
		t.Errorf("unchanged artwork: %d", w.Code)
	}
	c.want(400, "GET", picture+"?size=huge", "", nil)
	if w := c.do("GET", fmt.Sprintf("/api/v1/containers/%d/artwork", top.Containers[0].ID), ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("folder artwork: %d %v", w.Code, w.Header())
	}
	c.want(404, "GET", "/api/v1/containers/999/artwork", "", nil)

	// Only admins are told where files are.
	var full struct{ File fileJSON }
	c.want(200, "GET", fmt.Sprintf("/api/v1/items/%d", film.ID), "", &full)
	if full.File.Path != "" || full.File.Container != "mp4" || len(full.File.Streams) != 2 {
		t.Errorf("a viewer sees %+v", full)
	}

	// The file has gone, but the database doesn't know yet.
	if err := os.Remove(filepath.Join(root, "Plain Film.mp4")); err != nil {
		t.Fatal(err)
	}
	c.want(404, "GET", d.URL, "", nil)

	admin.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", id), `{"name":"Films"}`, nil)
	admin.want(202, "POST", fmt.Sprintf("/api/v1/libraries/%d/scan", id), "", nil)
	admin.want(204, "DELETE", fmt.Sprintf("/api/v1/libraries/%d", id), "", nil)
	c.want(404, "GET", fmt.Sprintf("/api/v1/items/%d", hdr.ID), "", nil)
	if _, err := os.Stat(filepath.Join(root, "Loud Film.mkv")); err != nil {
		t.Errorf("removing a library touched its files: %v", err)
	}
}

func TestContainerDetails(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	id, root := c.addSamples("music", "tone.mp3")
	var albums listJSON
	c.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/containers?kind=album", id), "", &albums)
	if len(albums.Containers) != 1 || albums.Containers[0].ParentTitle == "" {
		t.Fatalf("albums are %+v", albums)
	}
	var album struct {
		Title     string
		Ancestors []containerJSON
	}
	c.want(200, "GET", fmt.Sprintf("/api/v1/containers/%d", albums.Containers[0].ID), "", &album)
	if len(album.Ancestors) != 1 || album.Ancestors[0].Kind != store.Artist || album.Ancestors[0].Title != albums.Containers[0].ParentTitle {
		t.Errorf("got %+v", album)
	}

	var folders struct {
		Path, Parent string
		Folders      []struct{ Name, Path string }
	}
	c.want(200, "GET", "/api/v1/folders?path="+url.QueryEscape(filepath.Dir(root)), "", &folders)
	if len(folders.Folders) != 1 || folders.Folders[0].Path != root || folders.Parent == "" {
		t.Errorf("got %+v", folders)
	}
	c.want(400, "GET", "/api/v1/folders?path=nowhere", "", nil)
}

func TestInterface(t *testing.T) {
	f := newFixture(t)
	f.server.UI = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "page") })
	f.handler = f.server.Handler()
	c := f.client()
	if w := c.do("GET", "/library/1", ""); w.Body.String() != "page" {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	if w := c.do("GET", "/api/v2/me", ""); w.Code != 404 || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	if w := c.do("GET", "/", "", "Host", "evil.example"); w.Code != 421 {
		t.Errorf("foreign host: %d", w.Code)
	}
}

func TestProgress(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	id, _ := jo.addSamples("music", "tone.mp3")
	sam := f.viewer(jo)
	var list listJSON
	jo.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/items", id), "", &list)
	item := list.Items[0]
	path := fmt.Sprintf("/api/v1/items/%d", item.ID)
	saved := func(c *client) *progressJSON {
		t.Helper()
		var got itemJSON
		c.want(200, "GET", path, "", &got)
		return got.Progress
	}
	if saved(jo) != nil {
		t.Error("progress before playing")
	}
	jo.want(200, "PUT", path+"/progress", `{"position":0.5}`, nil)
	if saved(sam) != nil {
		t.Error("someone else's progress is showing")
	}

	f.open() // a restart
	if p := saved(jo); p == nil || *p != (progressJSON{Position: 0.5}) {
		t.Errorf("after a restart: %+v", p)
	}
	var d struct{ Position float64 }
	jo.want(200, "POST", path+"/playback", `{}`, &d)
	if d.Position != 0.5 {
		t.Errorf("resuming from %v", d.Position)
	}
	for body, want := range map[string]progressJSON{
		fmt.Sprintf(`{"position":%f}`, item.Duration*0.97): {Completed: true}, // near enough the end
		`{"completed":true}`:                 {Completed: true},
		`{"completed":false}`:                {},
		`{"position":0.25,"completed":true}`: {Position: 0.25, Completed: true},
	} {
		var got progressJSON
		jo.want(200, "PUT", path+"/progress", body, &got)
		if p := saved(jo); got != want || p == nil || *p != want {
			t.Errorf("%s: answered %+v and saved %+v, want %+v", body, got, p, want)
		}
	}
	for _, bad := range []string{`{}`, `{"position":-1}`, `{"position":1e300}`, `{"position":"x"}`} {
		jo.want(400, "PUT", path+"/progress", bad, nil)
	}
	jo.want(404, "PUT", "/api/v1/items/999/progress", `{"position":1}`, nil)
}

func TestEvents(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	id, _ := jo.addSamples("music", "tone.mp3")
	stop := make(chan struct{})
	f.server.Stopping = stop
	server := httptest.NewServer(f.handler)
	defer server.Close()

	// listen returns a function that reads the next event.
	listen := func(c *client) func() (kind, data string) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/v1/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(c.cookie)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("status %d, headers %v", resp.StatusCode, resp.Header)
		}
		lines := bufio.NewScanner(resp.Body)
		return func() (kind, data string) {
			for lines.Scan() {
				key, value, _ := strings.Cut(lines.Text(), ": ")
				switch {
				case key == "event":
					kind = value
				case key == "data":
					data = value
				case key == "" && kind != "":
					return kind, data
				}
			}
			return "", ""
		}
	}
	next := listen(jo)
	kind, data := next()
	var state struct{ Scans []scanJSON }
	if err := json.Unmarshal([]byte(data), &state); err != nil || kind != "state" || len(state.Scans) != 1 || state.Scans[0].LastScan == "" {
		t.Errorf("first event is %s %s (%v)", kind, data, err)
	}
	var list listJSON
	jo.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/items", id), "", &list)
	sam := f.viewer(jo)
	nextSam := listen(sam)
	nextSam()

	jo.want(200, "PUT", fmt.Sprintf("/api/v1/items/%d/progress", list.Items[0].ID), `{"position":0.5}`, nil)
	if kind, data := next(); kind != "progress" || !strings.Contains(data, `"position":0.5`) {
		t.Errorf("got %s %s", kind, data)
	}
	jo.want(202, "POST", fmt.Sprintf("/api/v1/libraries/%d/scan", id), "", nil)
	for name, next := range map[string]func() (string, string){"jo": next, "sam": nextSam} {
		if kind, data := next(); kind != "scan" || !strings.Contains(data, `"scanning":true`) {
			t.Errorf("%s got %s %s", name, kind, data)
		}
	}

	close(stop)
	for { // whatever was on its way, then the end
		if kind, _ := next(); kind == "" {
			break
		}
	}
}

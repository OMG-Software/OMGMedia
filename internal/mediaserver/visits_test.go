package mediaserver

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/diagnostics"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

var self = netip.MustParseAddr("127.0.0.1")

// choose changes what's chosen for whatever visits from this machine.
func (f *fixture) choose(change func(*store.Device)) {
	f.Helper()
	f.book.Visit(self, http.Header{}, device.Asking)
	if _, err := f.book.Change(f.Context(), "addr:"+self.String(), change); err != nil {
		f.Fatal(err)
	}
}

func TestBlockedDevices(t *testing.T) {
	f := newFixture(t)
	token := strings.Repeat("t", 40)
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Pilot")
	f.prepare(film)
	c := f.server.Config
	c.Cast = func(_ context.Context, got string) (Cast, error) {
		if got != token {
			return Cast{}, store.ErrNotFound
		}
		items, _, err := f.db.Items(f.Context(), f.videos.ID, store.Page{})
		for _, i := range items {
			if file, info, err := f.db.ItemFile(f.Context(), i.ID); err == nil && strings.HasSuffix(file.Path, ".mkv") {
				return Cast{ID: "1", Device: "TV", Item: i, Library: f.videos, File: file, Info: info}, nil
			}
		}
		return Cast{}, err
	}
	c.Notify = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	f.server = New(c)
	f.http.Close()
	f.http = httptest.NewServer(f.server.Handler())
	t.Cleanup(f.http.Close)

	path := func(address string) string {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		return u.Path
	}
	routes := []string{
		"GET " + upnp.DescriptionPath, "GET /icons/120.png", "GET " + path(film.original()), "HEAD " + path(film.original()),
		"GET /prepared/" + film.ID + ".mp4", "HEAD /prepared/" + film.ID + ".mp4", "GET " + path(film.Res[1].URL), "HEAD " + path(film.Res[1].URL), "GET /cast/" + token + "/media.mkv", "OPTIONS /cast/" + token + "/media.mkv", "GET /art/thumb/" + film.ID + ".jpg", "NOTIFY /notify/x",
	}
	for _, r := range film.Res {
		if strings.Contains(r.URL, subtitlePath) {
			routes = append(routes, "GET "+path(r.URL))
		}
	}
	for _, service := range []string{"ContentDirectory", "ConnectionManager", "MediaReceiverRegistrar"} {
		routes = append(routes, "GET /"+service+"/description.xml", "POST /"+service+"/control")
	}
	routes = append(routes, "SUBSCRIBE /ContentDirectory/events", "UNSUBSCRIBE /ConnectionManager/events")
	status := func(route string) int {
		method, path, _ := strings.Cut(route, " ")
		resp, _ := f.do(method, path, "")
		return resp.StatusCode
	}
	for _, route := range routes {
		if s := status(route); s == 403 || (s == 404 && !strings.Contains(route, "/art/")) || s == 405 {
			t.Errorf("%s: status %d before it's blocked", route, s)
		}
	}
	f.choose(func(d *store.Device) { d.Blocked = true })
	for _, route := range append(routes, "GET /nothing") {
		if s := status(route); s != 403 {
			t.Errorf("%s: status %d", route, s)
		}
	}
	f.choose(func(d *store.Device) { d.Blocked = false })
	if s := status(routes[0]); s != 200 {
		t.Errorf("status %d when it isn't blocked any more", s)
	}
}

// TestTurnAway checks that blocking a device ends what it's being sent, even
// if it has paused and isn't reading, and its subscriptions.
func TestTurnAway(t *testing.T) {
	f := newFixture(t)
	big := filepath.Join(f.videos.Root, friends+" (2019).mp4")
	if err := os.Truncate(big, 200<<20); err != nil { // far more than any buffer holds
		t.Fatal(err)
	}
	var film object
	f.walk("0", func(o object) {
		if strings.HasPrefix(o.Title, "Film") && len(o.Res) > 0 {
			film = o
		}
	})
	u, err := url.Parse(film.original())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET "+u.Path+" HTTP/1.1\r\nHost: "+u.Host+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	in := bufio.NewReader(conn)
	resp, err := http.ReadResponse(in, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%+v, %v", resp, err)
	}
	defer resp.Body.Close()
	f.server.TurnAway(netip.MustParseAddr("192.168.1.9")) // another, which is nothing to it
	if _, err := io.CopyN(io.Discard, resp.Body, 1<<20); err != nil {
		t.Fatal(err)
	}
	f.choose(func(d *store.Device) { d.Blocked = true })
	f.server.TurnAway(self)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("it got the other %d bytes too", n)
	}
	f.server.visits.mu.Lock()
	defer f.server.visits.mu.Unlock()
	if len(f.server.visits.all) > 1 {
		t.Errorf("still busy with %v", f.server.visits.all)
	}
}

// TestProfilesWhenBrowsing checks each rule that a profile can have, by what a
// device sees.
func TestProfilesWhenBrowsing(t *testing.T) {
	f := newFixture(t)
	copyFile(t, filepath.Join(samples(t), "mpeg4-mp3.avi"), filepath.Join(f.videos.Root, "Old.avi"))
	f.scan(f.videos)
	list := func(agent string) result {
		t.Helper()
		f.agent = agent
		return f.children(objectID{'l', f.videos.ID, everything}.String())
	}
	get := func(agent, title string) object { t.Helper(); return list(agent).get(t, title) }
	mimeOf := func(o object) (listed, sent string) {
		for _, r := range o.Res {
			if r.URL == o.original() {
				listed = strings.Split(r.ProtocolInfo, ":")[2]
			}
		}
		resp, _ := f.do("HEAD", o.original(), "")
		return listed, resp.Header.Get("Content-Type")
	}
	for _, tt := range []struct{ agent, title, want string }{
		{"Something/1.0", "Pilot", "video/x-matroska"}, {"Something/1.0", "Old", "video/x-msvideo"},
		{"DLNADOC/1.50 SEC_HHP_[TV]UE40/1.0", "Pilot", "video/x-mkv"}, {"DLNADOC/1.50 SEC_HHP_BD-D5100/1.0", "Pilot", "video/x-mkv"},
		{"DLNADOC/1.50 SEC_HHP_[PC]LPC001/1.0", "Pilot", "video/x-matroska"},
		{"SamsungWiselinkPro/1.0", "Pilot", "video/x-mkv"}, {"SamsungWiselinkPro/1.0", "Old", "video/mpeg"},
		{"Xbox/2.0", "Old", "video/avi"}, {"PLAYSTATION 3", "Old", "video/avi"},
	} {
		if listed, sent := mimeOf(get(tt.agent, tt.title)); listed != tt.want || sent != tt.want {
			t.Errorf("%s: %s is listed as %s and sent as %s, not %s", tt.agent, tt.title, listed, sent, tt.want)
		}
		out, _ := f.call("ConnectionManager", "GetProtocolInfo")
		if !slices.Contains(strings.Split(out["Source"], ","), "http-get:*:"+tt.want+":*") {
			t.Errorf("%s: %s isn't among the formats", tt.agent, tt.want)
		}
	}

	// Which address comes first. An unknown device can't play HEVC.
	converted := func(o object) bool { return strings.Contains(o.Res[0].URL, "/converted/") }
	if !converted(get("x", "Episode 2")) || converted(get("Lavf/63", "Episode 2")) || converted(get("x", "Pilot")) {
		t.Error("the wrong address comes first")
	}
	own := t.TempDir()
	for name, text := range map[string]string{
		"first.toml": "name = 'First'\nfirst = 'converted'\n", "last.toml": "name = 'Last'\nfirst = 'original'\n",
		"plays.toml": "name = 'Plays'\n[[plays]]\ncontainer = 'mkv'\nvideo = ['hevc']\naudio = ['eac3']\n[[plays]]\ncontainer = 'mp4'\nvideo = ['h264']\naudio = ['aac']\n",
	} {
		if err := os.WriteFile(filepath.Join(own, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.book.Profiles = device.LoadProfiles(own, f.server.Log)
	for profile, want := range map[string][2]bool{"first": {true, true}, "last": {false, false}, "plays": {true, false}, "": {false, true}} {
		f.choose(func(d *store.Device) { d.Profile = profile })
		if got := [2]bool{converted(get("x", "Pilot")), converted(get("x", "Episode 2"))}; got != want {
			t.Errorf("%q: converted first: %v, want %v", profile, got, want)
		}
	}
}

// replayed are answers that a request may get here, though it got what it asked
// for when it was recorded: what it's about isn't in the library.
var replayed = []string{"<errorCode>701</errorCode>", "<errorCode>710</errorCode>"}

// replay sends what a device once said, and checks that it's still answered as
// well as it was then. The devices' folders in testdata are bundles from the
// devices page, unpacked. Each is named after the profile that it has to get.
func (f *fixture) replay(all []diagnostics.Exchange, profile string) {
	f.Helper()
	asked := 0
	for _, x := range all {
		if x.FromUs || x.Response == nil || x.Request.Method == "NOTIFY" || strings.HasPrefix(x.Request.URL.Path, CastPath) {
			continue
		}
		asked++
		body, err := io.ReadAll(x.Request.Body)
		if err != nil {
			f.Fatal(err)
		}
		var header []string
		for name, values := range x.Request.Header {
			if name != "Content-Length" && name != "Connection" && !strings.EqualFold(name, "callback") {
				header = append(header, name, values[0])
			}
		}
		if p := f.book.Profiles.ForHeaders(x.Request.Header); profile != device.DefaultID && (p == nil || p.ID != profile) && purpose(x.Request) == device.Asking {
			f.Errorf("%s: the profile is %+v, not %s", x.Name, p, profile)
		}
		resp, answer := f.do(x.Request.Method, x.Request.URL.RequestURI(), string(body), header...)
		// The test's library has other files, which may be missing or shorter.
		missing := resp.StatusCode == 404 || resp.StatusCode == 416 || slices.ContainsFunc(replayed, func(s string) bool { return strings.Contains(answer, s) })
		if x.Response.StatusCode < 400 && resp.StatusCode >= 400 && !missing && x.Request.Method != "SUBSCRIBE" {
			f.Errorf("%s: %s %s: status %d, but it was %d: %s", x.Name, x.Request.Method, x.Request.URL, resp.StatusCode, x.Response.StatusCode, answer)
		}
	}
	if asked == 0 {
		f.Error("the device asks for nothing")
	}
}

func TestRecordedDevices(t *testing.T) {
	f := newFixture(t)
	folders, err := filepath.Glob(filepath.Join("testdata", "devices", "*"))
	if err != nil || len(folders) == 0 {
		t.Fatalf("%v, %v", folders, err)
	}
	for _, folder := range folders {
		names, err := filepath.Glob(filepath.Join(folder, "*.http"))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{}
		for _, name := range names {
			if files[filepath.Base(name)], err = os.ReadFile(name); err != nil {
				t.Fatal(err)
			}
		}
		all, err := diagnostics.Read(files)
		if err != nil {
			t.Fatalf("%s: %v", folder, err)
		}
		f.replay(all, filepath.Base(folder))
	}
}

// TestRecording records a visit, and replays the bundle.
func TestRecording(t *testing.T) {
	f := newFixture(t)
	recorder := &diagnostics.Recorder{}
	c := f.server.Config
	c.Record = recorder.Handler
	f.http.Close()
	f.http = httptest.NewServer(New(c).Handler())
	t.Cleanup(f.http.Close)
	recorder.Start("tv", self)

	f.agent = "DLNADOC/1.50 SEC_HHP_[TV] Jo's telly/1.0"
	f.do("GET", upnp.DescriptionPath, "")
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Pilot")
	resp, body := f.do("GET", film.original(), "", "Range", "bytes=0-99")
	if resp.StatusCode != 206 || len(body) != 100 {
		t.Errorf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	f.search("0", `dc:title contains "Pilot"`)

	var out bytes.Buffer
	if err := recorder.Bundle(&out, diagnostics.Private{Names: []string{"Test & server"}}); err != nil {
		t.Fatal(err)
	}
	recorder.Discard()
	files := unzip(t, out.Bytes())
	for name, data := range files {
		for _, private := range []string{"Pilot", "Friends", "telly", "Test &", testUUID, "Show"} {
			if strings.Contains(string(data), private) {
				t.Errorf("%q is in %s: %s", private, name, data)
			}
		}
	}
	all, err := diagnostics.Read(files)
	if err != nil || len(all) != 4 {
		t.Fatalf("%d exchanges, %v", len(all), err)
	}
	f.agent = ""
	f.replay(all, "samsung")
}

func TestVideoTypesInProfiles(t *testing.T) {
	// A profile can only rename types that we send.
	for _, p := range device.LoadProfiles("", nil).List() {
		for _, usual := range media.MIMETypes() {
			if strings.Split(p.MIMEType(usual), "/")[0] != strings.Split(usual, "/")[0] {
				t.Errorf("%s: %s becomes %s", p.ID, usual, p.MIMEType(usual))
			}
		}
	}
}

func unzip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if files[f.Name], err = io.ReadAll(in); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

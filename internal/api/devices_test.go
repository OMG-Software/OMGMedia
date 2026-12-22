package api

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/device"
)

type devicesJSON struct {
	Available bool
	Devices   []deviceJSON
	Recording *recordingJSON
}

func TestDevices(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	id, _ := c.addSamples("videos", "Film.mp4=h264-aac.mp4")
	_ = id
	var list devicesJSON
	c.want(200, "GET", "/api/v1/devices", "", &list)
	if list.Available || list.Devices == nil {
		t.Errorf("with DLNA off: %+v", list)
	}
	c.want(200, "GET", "/api/v1/profiles", "", nil)
	c.want(200, "POST", "/api/v1/profiles/reload", "", nil)
	for _, r := range []string{"PATCH /devices/x", "DELETE /devices/x", "POST /devices/x/recording", "POST /recording/stop", "GET /recording/bundle"} {
		method, path, _ := strings.Cut(r, " ")
		c.want(404, method, "/api/v1"+path, `{}`, nil)
	}
	c.want(204, "DELETE", "/api/v1/recording", "", nil)

	f.casting()
	other := netip.MustParseAddr("192.168.1.30")
	f.server.Devices.Visit(other, http.Header{"User-Agent": {"LGE_DLNA_SDK/1.5"}}, device.Asking)
	c.want(200, "GET", "/api/v1/devices", "", &list)
	if len(list.Devices) != 2 || !list.Devices[0].Renderer || !list.Devices[0].Here || list.Devices[0].Using != "default" ||
		list.Devices[1].Address != other.String() || list.Devices[1].Using != "lg" || list.Devices[1].Name != "A device at 192.168.1.30" || list.Devices[1].Seen == nil {
		t.Fatalf("devices are %+v", list.Devices)
	}
	room, lg := "/api/v1/devices/"+url.PathEscape(list.Devices[0].ID), "/api/v1/devices/"+url.PathEscape(list.Devices[1].ID)

	var got deviceJSON
	c.want(200, "PATCH", lg, `{"label":"  Den ","profile":"samsung","quality":"720p","draw_subtitles":true}`, &got)
	if got.Name != "Den" || got.Label != "Den" || got.Profile != "samsung" || got.Using != "samsung" || got.Quality != "720p" || !got.DrawSubtitles || got.Blocked {
		t.Errorf("got %+v", got)
	}
	if v := f.server.Devices.Visit(other, nil, device.Fetching); v.Profile.ID != "samsung" || v.Name != "Den" {
		t.Errorf("the next request gets %+v", v)
	}
	c.want(200, "PATCH", lg, `{"profile":"","label":""}`, &got)
	if got.Using != "lg" || got.Name != "A device at 192.168.1.30" || got.Quality != "720p" {
		t.Errorf("got %+v", got)
	}
	for _, body := range []string{`{"profile":"none such"}`, `{"quality":"9p"}`, `{"label":"` + strings.Repeat("x", 61) + `"}`, `{"label":"a\nb"}`, `{"x":1}`, `{"blocked":1}`} {
		c.want(400, "PATCH", lg, body, nil)
	}
	c.want(404, "PATCH", "/api/v1/devices/addr:1.2.3.4", `{"label":"x"}`, nil)

	// A name goes everywhere, and a blocked device can't be chosen.
	var renderers struct{ Renderers []rendererJSON }
	c.want(200, "PATCH", room, `{"label":"Upstairs"}`, nil)
	c.want(200, "GET", "/api/v1/renderers", "", &renderers)
	if len(renderers.Renderers) != 1 || renderers.Renderers[0].Name != "Upstairs" {
		t.Errorf("renderers are %+v", renderers)
	}
	film := c.item("Film")
	start := `{"renderer_id":"Living room","item_id":` + number(film) + `}`
	var cast castJSON
	for w := c.do("POST", "/api/v1/cast/sessions", start); w.Code == 503; { // it has only just started
		w = c.do("POST", "/api/v1/cast/sessions", start)
	}
	c.want(201, "POST", "/api/v1/cast/sessions", start, &cast)
	if cast.Renderer.Name != "Upstairs" {
		t.Errorf("playing on %+v", cast.Renderer)
	}
	c.want(200, "PATCH", room, `{"blocked":true}`, &got)
	c.want(404, "GET", "/api/v1/cast/sessions/"+cast.ID, "", nil)
	c.want(200, "GET", "/api/v1/renderers", "", &renderers)
	if len(renderers.Renderers) != 0 || len(f.turnedAway) != 1 || f.turnedAway[0].String() != "192.168.1.20" {
		t.Errorf("renderers are %+v, and turned away %v", renderers, f.turnedAway)
	}
	if w := c.do("POST", "/api/v1/cast/sessions", start); w.Code != 409 || !strings.Contains(w.Body.String(), "blocked") {
		t.Errorf("casting to it: %d %s", w.Code, w.Body)
	}
	c.want(200, "PATCH", room, `{"blocked":false}`, nil)
	c.want(201, "POST", "/api/v1/cast/sessions", start, nil)

	c.want(204, "DELETE", lg, "", nil)
	c.want(404, "DELETE", lg, "", nil)
	c.want(204, "DELETE", room, "", nil) // and it's back, as new
	c.want(200, "GET", "/api/v1/devices", "", &list)
	if len(list.Devices) != 1 || list.Devices[0].Label != "" || !list.Devices[0].Here {
		t.Errorf("devices are %+v", list.Devices)
	}
}

func TestProfiles(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	dir := filepath.Join(filepath.Dir(f.path), "profiles")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.casting()
	var list struct {
		Profiles []profileJSON
		Problems []problemJSON
	}
	c.want(200, "GET", "/api/v1/profiles", "", &list)
	n := len(list.Profiles)
	if n < 5 || list.Profiles[0].ID != "default" || list.Profiles[0].Tested || list.Problems == nil || len(list.Problems) != 0 {
		t.Errorf("got %+v", list)
	}
	for name, text := range map[string]string{"mine.toml": "name = 'Mine'", "broken.toml": "nmae = 'x'"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c.want(200, "POST", "/api/v1/profiles/reload", "", &list)
	if len(list.Profiles) != n+1 || len(list.Problems) != 1 || list.Problems[0].File != "broken.toml" || !strings.Contains(list.Problems[0].Error, "nmae") {
		t.Errorf("got %+v", list)
	}
}

func TestRecording(t *testing.T) {
	f := newFixture(t)
	c := f.admin()
	c.addSamples("videos", "Film.mp4=h264-aac.mp4")
	f.casting()
	f.server.Names = []string{"basement"}
	c.want(404, "GET", "/api/v1/recording/bundle", "", nil)
	c.want(404, "POST", "/api/v1/devices/unknown/recording", "", nil)
	var state recordingJSON
	c.want(201, "POST", "/api/v1/devices/Living%20room/recording", "", &state)
	if !state.Running || state.Device != "Living room" || !state.Ends.After(state.Started) {
		t.Errorf("got %+v", state)
	}
	r, err := http.NewRequest("GET", "/description.xml", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.RemoteAddr = "192.168.1.20:1234"
	r.Header.Set("User-Agent", "TV in the Living room of jo at basement")
	f.server.Recorder.Handler(http.NotFoundHandler()).ServeHTTP(discard{http.Header{}}, r)
	var list devicesJSON
	c.want(200, "GET", "/api/v1/devices", "", &list)
	if list.Recording == nil || list.Recording.Exchanges != 1 {
		t.Errorf("got %+v", list.Recording)
	}
	c.want(200, "POST", "/api/v1/recording/stop", "", &state)
	if state.Running {
		t.Errorf("got %+v", state)
	}
	w := c.do("GET", "/api/v1/recording/bundle", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" || !strings.Contains(w.Header().Get("Content-Disposition"), ".zip") {
		t.Fatalf("status %d, headers %v", w.Code, w.Header())
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range z.File {
		in, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"Living", "basement", "192.168."} {
			if strings.Contains(string(data), private) {
				t.Errorf("%q is in %s: %s", private, file.Name, data)
			}
		}
	}
	c.want(204, "DELETE", "/api/v1/recording", "", nil)
	c.want(404, "GET", "/api/v1/recording/bundle", "", nil)
}

type discard struct{ header http.Header }

func (d discard) Header() http.Header         { return d.header }
func (d discard) Write(p []byte) (int, error) { return len(p), nil }
func (d discard) WriteHeader(int)             {}

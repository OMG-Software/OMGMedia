package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

func TestGuests(t *testing.T) {
	f := newFixture(t)
	f.converting()
	jo := f.admin()
	open, _ := jo.addSamples("videos", "Open Film.mp4=h264-aac.mp4", "Open Loud.mkv=h264-dts.mkv")
	private, _ := jo.addSamples("music", "tone.flac")
	var song listJSON
	jo.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/items", private), "", &song)
	var folders listJSON
	jo.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/containers?kind=folder", private), "", &folders)
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", open), `{"public":true}`, nil)
	guest := f.client()

	// Being public isn't enough: guest access has to be on.
	film := fmt.Sprintf("/api/v1/items/%d", jo.item("Open%20Film"))
	guest.want(401, "GET", film, "", nil)
	guest.want(401, "POST", "/api/v1/guest", "", nil)
	jo.want(200, "PUT", "/api/v1/guests", `{"enabled":true}`, nil)
	jo.want(400, "PUT", "/api/v1/guests", `{}`, nil)

	var me userJSON
	guest.want(200, "GET", "/api/v1/me", "", &me)
	if me.ID != 0 || me.Role != "guest" {
		t.Errorf("a guest is %+v", me)
	}
	var libraries struct{ Libraries []libraryJSON }
	guest.want(200, "GET", "/api/v1/libraries", "", &libraries)
	if l := libraries.Libraries; len(l) != 1 || l[0].ID != open || l[0].Root != "" {
		t.Errorf("a guest sees %+v", l)
	}
	var found listJSON
	guest.want(200, "GET", "/api/v1/search?q=open", "", &found)
	if found.Total != 2 || len(found.Items) != 2 {
		t.Errorf("found %+v", found)
	}
	title := song.Items[0].Title
	jo.want(200, "GET", "/api/v1/search?q="+url.QueryEscape(title), "", &found)
	if found.Total != 1 {
		t.Fatalf("an admin finds %d of %s", found.Total, title)
	}
	guest.want(200, "GET", "/api/v1/search?q="+url.QueryEscape(title), "", &found)
	if found.Total != 0 || len(found.Items) != 0 {
		t.Errorf("a guest finds %+v", found)
	}
	var item struct{ File fileJSON }
	guest.want(200, "GET", film, "", &item)
	if item.File.Path != "" {
		t.Errorf("a guest learns where the file is: %s", item.File.Path)
	}
	guest.want(200, "GET", film+"/stream", "", nil)
	guest.want(200, "GET", film+"/artwork", "", nil)
	guest.want(204, "PUT", film+"/playing", `{"playing":true}`, nil)
	guest.want(401, "PUT", film+"/progress", `{"position":1}`, nil)
	guest.want(401, "PATCH", film, `{"title":"Mine"}`, nil)

	// Knowing an ID doesn't help with what's private.
	secret := fmt.Sprintf("/api/v1/items/%d", song.Items[0].ID)
	for _, path := range []string{
		secret, secret + "/stream", secret + "/artwork", fmt.Sprintf("/api/v1/libraries/%d/items", private),
		fmt.Sprintf("/api/v1/containers/%d", folders.Containers[0].ID), fmt.Sprintf("/api/v1/containers/%d/children", folders.Containers[0].ID),
		fmt.Sprintf("/api/v1/containers/%d/artwork", folders.Containers[0].ID),
	} {
		guest.want(404, "GET", path, "", nil)
	}
	guest.want(404, "POST", secret+"/playback", `{}`, nil)

	// What's converted for a guest stops being theirs with the library.
	var d decision
	guest.want(200, "POST", fmt.Sprintf("/api/v1/items/%d/playback", jo.item("Open%20Loud")), `{"player":"p"}`, &d)
	if d.Method != playback.Transcode {
		t.Fatalf("got %+v", d)
	}
	guest.want(200, "GET", d.URL, "", nil)
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", open), `{"public":false}`, nil)
	guest.want(404, "GET", d.URL, "", nil)
	jo.want(200, "GET", d.URL, "", nil)
	guest.want(404, "GET", film+"/stream", "", nil)
	// Changing something else leaves it as it is.
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", open), `{"public":true}`, nil)
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", open), `{"name":"Films"}`, nil)
	guest.want(200, "GET", film, "", nil)

	// A login that has run out doesn't quietly make someone a guest.
	was := f.client()
	was.cookie = &http.Cookie{Name: cookieName, Value: "gone"}
	was.want(401, "GET", "/api/v1/me", "", nil)
	was.want(200, "POST", "/api/v1/guest", "", nil)
	if was.cookie != nil && was.cookie.Value != "" {
		t.Errorf("the old login is still there: %+v", was.cookie)
	}

	jo.want(200, "PUT", "/api/v1/guests", `{"enabled":false}`, nil)
	guest.want(401, "GET", film+"/stream", "", nil)
	jo.want(200, "PUT", "/api/v1/guests", `{"enabled":true}`, nil)
	f.open() // it's remembered
	guest.fixture = f
	guest.want(200, "GET", "/api/v1/me", "", nil)
}

// Nobody can be given the role of a guest, as an account would then get to skip
// checks that are meant for people without one.
func TestNoGuestAccounts(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	jo.want(400, "POST", "/api/v1/users", `{"name":"sam","password":"password2","role":"guest"}`, nil)
	jo.want(400, "PATCH", "/api/v1/users/1", `{"role":"guest"}`, nil)
}

// Guests only hear about public libraries, and never what others are playing.
func TestGuestNews(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	open, _ := jo.addSamples("videos", "Film.mp4=h264-aac.mp4")
	private, _ := jo.addSamples("music", "tone.mp3")
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", open), `{"public":true}`, nil)
	jo.want(200, "PUT", "/api/v1/guests", `{"enabled":true}`, nil)
	stop := make(chan struct{})
	f.server.Stopping = stop
	server := httptest.NewServer(f.handler)
	defer server.Close()
	defer close(stop)

	client := http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(server.URL + "/api/v1/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	next := func() (kind, data string) {
		for lines.Scan() {
			key, value, _ := strings.Cut(lines.Text(), ": ")
			switch {
			case key == "event":
				kind = value
			case key == "data":
				return kind, value
			}
		}
		t.Fatal("the news ended")
		return "", ""
	}
	_, data := next()
	var state struct {
		Scans     []scanJSON
		Casts     []castJSON
		Renderers renderersJSON
	}
	if err := json.Unmarshal([]byte(data), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Scans) != 1 || state.Scans[0].LibraryID != open || len(state.Casts) != 0 || state.Renderers.Available {
		t.Errorf("a guest is told %s", data)
	}
	f.server.PublishCasts()
	f.server.PublishRenderers()
	f.server.PublishScan(jo.server.Libraries.Status()[1])
	f.server.PublishProgress(1, 1, store.Progress{})
	f.server.PublishScan(jo.server.Libraries.Status()[0])
	if kind, data := next(); kind != "scan" || !strings.Contains(data, fmt.Sprintf(`"library_id":%d,`, open)) {
		t.Errorf("a guest heard %s %s, with %d private", kind, data, private)
	}
	f.server.PublishItems()
	if kind, _ := next(); kind != "items" {
		t.Errorf("then came %s", kind)
	}
}

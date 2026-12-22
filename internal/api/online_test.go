package api

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// plainJPEG is a picture that's one colour all over.
func plainJPEG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 100, 150))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// find plays the part of the online package, whose own tests do the rest: it
// keeps a picture for whatever has none.
func (f *fixture) find(kind store.OnlineKind, c color.Color) store.OnlineQuestion {
	f.Helper()
	ctx := f.Context()
	subjects, err := f.server.Store.OnlineSubjects(ctx)
	if err != nil {
		f.Fatal(err)
	}
	for _, o := range subjects {
		if o.Kind != kind || o.HasOwn {
			continue
		}
		if err := f.server.Store.LinkOnline(ctx, []store.OnlineLink{{Subject: o, Key: "a key"}}); err != nil {
			f.Fatal(err)
		}
		q, err := f.server.Store.OnlineQuestionOf(ctx, o.ItemID, o.ContainerID)
		if err != nil {
			f.Fatal(err)
		}
		hash, err := f.server.Artwork.Online.Save(plainJPEG(f.T, c))
		if err != nil {
			f.Fatal(err)
		}
		if ok, err := f.server.Store.AnswerOnline(ctx, q.ID, store.OnlineAnswer{State: store.OnlineFound, Hash: hash}, time.Now()); !ok || err != nil {
			f.Fatal(ok, err)
		}
		return q
	}
	f.Fatalf("no %s without a picture: %+v", kind, subjects)
	return store.OnlineQuestion{}
}

// red reports whether an address has a picture that's mostly red.
func (c *client) red(path string) bool {
	c.Helper()
	w := c.do("GET", path, "")
	if w.Code != 200 {
		c.Fatalf("%s: %d", path, w.Code)
	}
	img, err := jpeg.Decode(w.Body)
	if err != nil {
		c.Fatal(err)
	}
	r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	return r > 0xc000 && g < 0x4000 && b < 0x4000
}

func TestOnlinePictures(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	films, _ := jo.addSamples("videos", "Open Film (2001).mp4=h264-aac.mp4", "Harbour S01E01.mp4=h264-aac.mp4")
	library := fmt.Sprintf("/api/v1/libraries/%d", films)
	film := fmt.Sprintf("/api/v1/items/%d", jo.item("Open%20Film"))

	var l libraryJSON
	jo.want(200, "PATCH", library, `{"name":"Films"}`, &l)
	if l.OnlinePictures {
		t.Fatal("it's on without anyone having asked")
	}
	if jo.red(film + "/artwork") {
		t.Fatal("the frame is red")
	}
	if subjects, err := f.server.Store.OnlineSubjects(t.Context()); err != nil || len(subjects) > 0 {
		t.Fatalf("got %+v, %v", subjects, err)
	}
	jo.want(200, "PATCH", library, `{"online_pictures":true}`, &l)
	if !l.OnlinePictures {
		t.Fatal("it isn't on")
	}
	red := color.RGBA{255, 0, 0, 255}
	f.find(store.OnlineFilm, red)
	f.find(store.OnlineSeries, red)
	if !jo.red(film + "/artwork") {
		t.Error("the film doesn't have its poster")
	}
	var series, seasons listJSON
	jo.want(200, "GET", library+"/containers?kind=series", "", &series)
	poster := fmt.Sprintf("/api/v1/containers/%d", series.Containers[0].ID)
	jo.want(200, "GET", poster+"/children", "", &seasons)
	season := fmt.Sprintf("/api/v1/containers/%d", seasons.Containers[0].ID)
	if !jo.red(poster+"/artwork") || !jo.red(season+"/artwork?size=thumbnail") {
		t.Error("the series or its season doesn't have the poster")
	}
	if jo.red(fmt.Sprintf("/api/v1/items/%d/artwork", jo.item("Harbour"))) {
		t.Error("an episode has the poster")
	}

	// Guests see them in public libraries, and nowhere else.
	jo.want(200, "PUT", "/api/v1/guests", `{"enabled":true}`, nil)
	guest := f.client()
	guest.want(404, "GET", film+"/artwork", "", nil)
	guest.want(404, "GET", poster+"/artwork", "", nil)
	jo.want(200, "PATCH", library, `{"public":true}`, &l)
	if !l.OnlinePictures || !guest.red(film+"/artwork") || !guest.red(poster+"/artwork") {
		t.Error("guests don't get the posters")
	}
	guest.want(401, "DELETE", film+"/online", "", nil)

	var about struct {
		State   string
		Kind    string
		Picture bool
		NeedKey bool `json:"need_key"`
	}
	jo.want(200, "GET", film+"/online", "", &about)
	if about.State != "found" || about.Kind != "film" || !about.Picture || !about.NeedKey {
		t.Errorf("got %+v", about)
	}
	jo.want(200, "GET", season+"/online", "", &about)
	if about.State != "" {
		t.Errorf("got %+v", about)
	}
	jo.want(404, "DELETE", season+"/online", "", nil)

	jo.want(204, "DELETE", film+"/online", "", nil)
	if jo.red(film + "/artwork") {
		t.Error("a wrong poster is still there")
	}
	jo.want(204, "POST", library+"/online", "", nil)
	jo.want(200, "GET", film+"/online", "", &about)
	if about.State != "refused" || about.Picture {
		t.Errorf("got %+v", about)
	}
	jo.want(204, "POST", film+"/online", "", nil)
	var status struct {
		Key       bool
		Problems  []string
		Libraries []onlineCountsJSON
	}
	jo.want(200, "GET", "/api/v1/online", "", &status)
	if len(status.Libraries) != 1 || status.Libraries[0] != (onlineCountsJSON{ID: films, Found: 1, NeedKey: 1}) || status.Key || status.Problems == nil {
		t.Errorf("got %+v", status)
	}

	jo.want(200, "PATCH", library, `{"online_pictures":false}`, nil)
	if jo.red(poster + "/artwork") {
		t.Error("the poster is still there")
	}
	jo.want(200, "GET", "/api/v1/online", "", &status)
	if len(status.Libraries) != 0 {
		t.Errorf("got %+v", status)
	}
}

// Music apps get album covers, for the album and for its songs.
func TestOnlineCoversInMusicApps(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	music, _ := jo.addSamples("music", "One.m4a=tone.m4a") // which has no tags, and no cover
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/items/%d", jo.item("One")), `{"fields":{"artist":"The Testers","album":"First Album"}}`, nil)
	jo.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", music), `{"online_pictures":true}`, nil)
	a := jo.app("jo")
	albums := f.decode(a.raw("GET", "getAlbumList2", "type", "newest")).AlbumList2.Album
	if len(albums) != 1 {
		t.Fatalf("got %+v", albums)
	}
	f.find(store.OnlineAlbum, color.RGBA{255, 0, 0, 255})
	for _, id := range []string{albums[0].CoverArt, albums[0].ArtistID, f.decode(a.raw("GET", "getAlbum", "id", albums[0].ID)).Album.Song[0].CoverArt} {
		q := a.login()
		q.Set("id", id)
		if !a.red("/rest/getCoverArt?" + q.Encode()) {
			t.Errorf("%s doesn't have the cover", id)
		}
	}
}

func TestOnlineSettings(t *testing.T) {
	f := newFixture(t)
	jo := f.admin()
	folder := strings.ReplaceAll(t.TempDir(), `\`, `\\`)
	jo.want(400, "POST", "/api/v1/libraries", fmt.Sprintf(`{"kind":"photos","root":%q,"dlna_visible":false,"online_pictures":true}`, folder), nil)
	var l libraryJSON
	jo.want(201, "POST", "/api/v1/libraries", fmt.Sprintf(`{"kind":"photos","root":%q,"dlna_visible":false}`, folder), &l)
	jo.want(400, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", l.ID), `{"online_pictures":true}`, nil)
	jo.want(201, "POST", "/api/v1/libraries", fmt.Sprintf(`{"kind":"music","root":%q,"dlna_visible":false,"online_pictures":true}`, folder), &l)
	if !l.OnlinePictures {
		t.Error("it isn't on")
	}
	// It's refused before anyone is asked, and isn't repeated.
	w := jo.do("PUT", "/api/v1/online/key", `{"key":"not a key at all"}`)
	if w.Code != 400 || strings.Contains(w.Body.String(), "not a key at all") || !strings.Contains(w.Body.String(), "isn't a key from TMDB") {
		t.Errorf("%d: %s", w.Code, w.Body)
	}
	jo.want(204, "DELETE", "/api/v1/online/key", "", nil)
}

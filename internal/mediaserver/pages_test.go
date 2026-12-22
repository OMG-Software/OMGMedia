package mediaserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// castTo has a server cast one film under two tokens: FILM as it is, and
// CONVERTED as HLS from one second in.
func (f *fixture) castTo() {
	f.Helper()
	items, _, err := f.db.Items(f.Context(), f.videos.ID, store.Page{})
	if err != nil {
		f.Fatal(err)
	}
	var film Cast
	for _, i := range items {
		if file, info, err := f.db.ItemFile(f.Context(), i.ID); err == nil && strings.HasPrefix(file.Path, "Show/Season 1/Show S01E01") {
			track, _ := media.SubtitleNamed(file.Subtitles, file.Subtitles[0].ID)
			film = Cast{ID: "1", Device: "TV", Item: i, Library: f.videos, File: file, Info: info, Subtitle: &track}
		}
	}
	converted := film
	plan := playback.Decide(playback.Media{Kind: media.Video, Container: media.Matroska, Info: film.Info}, playback.Browser,
		playback.Preferences{Outputs: []string{media.HLS}, Failed: true})
	converted.Plan, converted.Start = &plan, time.Second
	job, err := f.server.Convert.Open(f.Context(), converted.Request())
	if err != nil {
		f.Fatal(err)
	}
	converted.Job, converted.Start = job.ID, job.Start

	c := f.server.Config
	c.Log = slog.New(slog.DiscardHandler)
	c.Cast = func(_ context.Context, token string) (Cast, error) {
		if known, ok := map[string]Cast{"FILM": film, "CONVERTED": converted}[token]; ok {
			return known, nil
		}
		return Cast{}, store.ErrNotFound
	}
	f.server = New(c)
	f.http.Close()
	f.http = httptest.NewServer(f.server.Handler())
	f.Cleanup(f.http.Close)
}

func TestCastingHLS(t *testing.T) {
	f := newFixture(t)
	f.castTo()
	resp, list := f.do("GET", "/cast/CONVERTED/index.m3u8", "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/vnd.apple.mpegurl" || !strings.HasPrefix(list, "#EXTM3U\n") || !strings.Contains(list, "\n0.m4s\n") {
		t.Fatalf("status %d, %v: %s", resp.StatusCode, resp.Header, list)
	}
	resp, start := f.do("GET", "/cast/CONVERTED/start-0.mp4", "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp4" {
		t.Errorf("the start: status %d, %v", resp.StatusCode, resp.Header)
	}
	_, part := f.do("GET", "/cast/CONVERTED/0.m4s", "")
	if codecs, length := contains(t, start+part); codecs != "h264 aac" || length <= 0 {
		t.Errorf("the first part has %s, %.1f seconds", codecs, length)
	}
	for path, want := range map[string]int{
		"CONVERTED/converted.hls": 404, "CONVERTED/media.mkv": 404, "CONVERTED/99999.m4s": 404, "CONVERTED/x.m4s": 404, "CONVERTED/start-9.mp4": 404,
		"FILM/index.m3u8": 404, "FILM/0.m4s": 404, "FILM/start-0.mp4": 404, "GUESS/index.m3u8": 404, "GUESS/0.m4s": 404,
	} {
		if resp, _ := f.do("GET", "/cast/"+path, ""); resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", path, resp.StatusCode, want)
		}
	}
	// Asking for a list never starts anything.
	f.server.Convert.Release("cast:1")
	if resp, _ := f.do("GET", "/cast/CONVERTED/index.m3u8", ""); resp.StatusCode != 404 || len(f.server.Convert.List()) > 0 {
		t.Errorf("after the end: status %d, converting %v", resp.StatusCode, f.server.Convert.List())
	}
}

// TestPagesFromElsewhere checks that a web page from another site gets what's
// at an address with a valid token, and nothing else. A test in web/e2e does the
// same with a real browser.
func TestPagesFromElsewhere(t *testing.T) {
	f := newFixture(t)
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Pilot")
	f.castTo()
	const origin = "https://www.gstatic.com"
	cors := func(h http.Header) (all []string) {
		for name := range h {
			if strings.HasPrefix(name, "Access-Control-") {
				all = append(all, name+": "+h.Get(name))
			}
		}
		slices.Sort(all)
		return append(all, h.Get("Cross-Origin-Resource-Policy"))
	}
	open := []string{"Access-Control-Allow-Origin: *", "Access-Control-Expose-Headers: Accept-Ranges, Content-Length, Content-Range", "cross-origin"}
	closed := []string{"same-origin"}

	for _, path := range []string{"FILM/media.mkv", "FILM/subtitles.vtt", "FILM/art.jpg", "CONVERTED/index.m3u8", "CONVERTED/start-0.mp4", "CONVERTED/0.m4s", "CONVERTED/subtitles.vtt"} {
		for _, method := range []string{"GET", "HEAD"} {
			if resp, _ := f.do(method, "/cast/"+path, "", "Origin", origin); resp.StatusCode != 200 || !slices.Equal(cors(resp.Header), open) {
				t.Errorf("%s %s: status %d, %q", method, path, resp.StatusCode, cors(resp.Header))
			}
		}
		ask := []string{"Origin", origin, "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "range"}
		resp, _ := f.do("OPTIONS", "/cast/"+path, "", ask...)
		if want := []string{
			"Access-Control-Allow-Headers: Accept-Encoding, Content-Type, Range", "Access-Control-Allow-Methods: GET, HEAD", open[0], open[1], "Access-Control-Max-Age: 600", "cross-origin",
		}; resp.StatusCode != 204 || !slices.Equal(cors(resp.Header), want) {
			t.Errorf("OPTIONS %s: status %d, %q", path, resp.StatusCode, cors(resp.Header))
		}
	}
	for _, path := range []string{
		"/cast/GUESS/media.mkv", "/cast/GUESS/index.m3u8", "/device.xml", "/icons/48.png", "/art/thumb/" + film.ID + ".jpg", strings.TrimPrefix(film.original(), "http://"+strings.Split(film.original(), "/")[2]), "/nothing",
	} {
		for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
			resp, _ := f.do(method, path, "", "Origin", origin)
			want := 403
			if strings.HasPrefix(path, "/cast/") {
				want = 404
			}
			if !slices.Equal(cors(resp.Header), closed) || resp.StatusCode != want {
				t.Errorf("%s %s: status %d, %q", method, path, resp.StatusCode, cors(resp.Header))
			}
		}
	}

	// Without reading the answer, a page could still have us search or convert.
	for name, tt := range map[string]struct {
		header []string
		want   int
	}{
		"a frame or picture": {[]string{"Sec-Fetch-Site", "cross-site"}, 403},
		"our own web page":   {[]string{"Sec-Fetch-Site", "same-site"}, 403},
		"no origin":          {[]string{"Origin", "null"}, 403},
		"typed in":           {[]string{"Sec-Fetch-Site", "none"}, 200},
		"our own address":    {[]string{"Origin", f.http.URL}, 200},
	} {
		if resp, _ := f.do("GET", "/device.xml", "", tt.header...); resp.StatusCode != tt.want {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}

	// A device that's blocked gets none of it either.
	f.choose(func(d *store.Device) { d.Blocked = true })
	for _, path := range []string{"FILM/media.mkv", "CONVERTED/index.m3u8", "CONVERTED/0.m4s", "CONVERTED/start-0.mp4", "FILM/subtitles.vtt"} {
		for _, method := range []string{"GET", "OPTIONS"} {
			if resp, _ := f.do(method, "/cast/"+path, "", "Origin", origin); resp.StatusCode != 403 || !slices.Equal(cors(resp.Header), closed) {
				t.Errorf("%s %s when it's blocked: status %d, %q", method, path, resp.StatusCode, cors(resp.Header))
			}
		}
	}
}

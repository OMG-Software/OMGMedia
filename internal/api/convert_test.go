package api

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// converting turns converting on.
func (f *fixture) converting() {
	f.Helper()
	m, err := transcode.New(transcode.Config{
		FFmpeg: "ffmpeg", FFprobe: "ffprobe", Dir: filepath.Join(f.TempDir(), "transcode"), DiskLimit: 100 << 20, MaxJobs: 2,
		Encoder: transcode.Software, Subtitles: f.server.Subtitles, Log: f.server.Log,
	})
	if err != nil {
		f.Fatal(err)
	}
	f.run(m.Run)
	f.server.Convert, f.server.Music.Convert = m, m
}

// run runs part of the server until the end of the test.
func (f *fixture) run(task func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	go func() { close(started); _ = task(ctx); close(done) }()
	<-started
	f.Cleanup(func() { cancel(); <-done })
}

type decision struct {
	Method           playback.Method
	URL              string
	MIMEType         string `json:"mime_type"`
	Reasons          []string
	Position, Offset float64
	Video, Audio     *trackJSON
	Subtitle         *shownJSON
	Subtitles        []optionJSON
	Sound            *heardJSON
	Sounds           []soundJSON
}

func TestConvertingForBrowsers(t *testing.T) {
	f := newFixture(t)
	f.converting()
	admin := f.admin()
	admin.addSamples("videos", "Plain Film.mp4=h264-aac.mp4", "Loud Film.mkv=h264-dts.mkv", "Old Film.ts=mpeg2-ac3.ts", "Turned Film.mp4=rotated.mp4")
	c := f.viewer(admin)
	playbackOf := func(title string) string {
		return fmt.Sprintf("/api/v1/items/%d/playback", c.item(title))
	}

	var d decision
	c.want(200, "POST", playbackOf("Plain"), `{"player":"p"}`, &d)
	if d.Method != playback.Direct || len(d.Reasons) != 0 || d.Offset != 0 || d.Video != nil {
		t.Errorf("a plain film: %+v", d)
	}
	c.want(200, "POST", playbackOf("Loud"), `{"player":"p"}`, &d)
	if d.Method != playback.Transcode || strings.Join(d.Reasons, "; ") != "MKV files aren't supported; DTS sound isn't supported" ||
		d.MIMEType != "application/vnd.apple.mpegurl" || d.Video.Converted || !d.Audio.Converted || d.Audio.Codec != "aac" {
		t.Errorf("a loud film: %+v", d)
	}

	// Everything in the playlist can be fetched, and together it's a film.
	fetch := func(who *client, status int, url string) string {
		t.Helper()
		w := who.do("GET", url, "")
		if w.Code != status {
			t.Fatalf("%s: status %d: %s", url, w.Code, w.Body)
		}
		if got := w.Header().Get("Cache-Control"); status == 200 && got != "no-store" {
			t.Errorf("%s: caching is %q", url, got)
		}
		return w.Body.String()
	}
	folder := strings.TrimSuffix(d.URL, "index.m3u8")
	assemble := func() string {
		t.Helper()
		list := fetch(c, 200, folder+"index.m3u8")
		_, rest, _ := strings.Cut(list, `#EXT-X-MAP:URI="`)
		start, _, _ := strings.Cut(rest, `"`)
		film := fetch(c, 200, folder+start)
		for line := range strings.Lines(list) {
			if !strings.HasPrefix(line, "#") {
				film += fetch(c, 200, folder+strings.TrimSpace(line))
			}
		}
		return film
	}
	path := filepath.Join(t.TempDir(), "film.mp4")
	if err := os.WriteFile(path, []byte(assemble()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", path).CombinedOutput()
	if err != nil || strings.Join(strings.Fields(string(out)), " ") != "h264 aac" {
		t.Errorf("it holds %s, %v", out, err)
	}

	for _, name := range []string{"99.m4s", "-1.m4s", "00.m4s", "start-9.mp4", "..%2f..%2fomgmedia.db", "job.json", "0"} {
		fetch(c, 404, folder+name)
	}
	fetch(f.client(), 401, folder+"index.m3u8")

	// Someone else's player of the same name is another one.
	admin.want(204, "DELETE", "/api/v1/players/p", "", nil)
	fetch(c, 200, folder+"index.m3u8")

	var list struct {
		Limit   int
		Checked bool
		Jobs    []transcodeJSON
	}
	admin.want(200, "GET", "/api/v1/transcodes", "", &list)
	if list.Limit != 2 || !list.Checked || len(list.Jobs) != 1 {
		t.Fatalf("got %+v", list)
	}
	if j := list.Jobs[0]; j.Title != "Loud Film" || j.For[0] != "sam" || j.Method != playback.Transcode || len(j.Reasons) != 2 || j.Encoder != "" || j.Reached == 0 || j.Duration == 0 {
		t.Errorf("the job is %+v", j)
	}

	// The next thing for the same player ends that.
	c.want(200, "POST", playbackOf("Old"), `{"player":"p","quality":"360p"}`, &d)
	if d.Method != playback.Transcode || !d.Video.Converted || d.Video.Codec != "h264" || !strings.Contains(strings.Join(d.Reasons, "; "), "MPEG-2 video isn't supported") {
		t.Errorf("an old film: %+v", d)
	}
	admin.want(200, "GET", "/api/v1/transcodes", "", &list)
	if len(list.Jobs) != 1 || list.Jobs[0].Title != "Old Film" || list.Jobs[0].Encoder != transcode.Software {
		t.Errorf("got %+v", list.Jobs)
	}
	if w := c.do("GET", folder+"index.m3u8", ""); w.Code != 404 || !strings.Contains(w.Body.String(), `"ended"`) {
		t.Errorf("the one before: %d %s", w.Code, w.Body)
	}

	// An admin can stop it, and then it stays that way for a while.
	id := list.Jobs[0].ID
	c.want(403, "DELETE", "/api/v1/transcodes/"+id, "", nil)
	admin.want(204, "DELETE", "/api/v1/transcodes/"+id, "", nil)
	admin.want(410, "DELETE", "/api/v1/transcodes/"+id, "", nil)
	if w := c.do("GET", d.URL, ""); w.Code != 410 || !strings.Contains(w.Body.String(), `"stopped"`) {
		t.Errorf("after stopping it: %d %s", w.Code, w.Body)
	}
	if w := c.do("POST", playbackOf("Old"), `{"player":"p","quality":"360p"}`); w.Code != 410 {
		t.Errorf("asking again: %d %s", w.Code, w.Body)
	}

	// The original failed, so everything is converted to what any browser plays.
	c.want(200, "POST", playbackOf("Turned"), `{"player":"p","failed":true,"position":99999}`, &d)
	if d.Method == playback.Direct || d.Reasons[0] != "the original didn't play" || d.Video.Height <= d.Video.Width {
		t.Errorf("after failing: %+v", d)
	}
	c.want(204, "DELETE", "/api/v1/players/p", "", nil)
	admin.want(200, "GET", "/api/v1/transcodes", "", &list)
	if len(list.Jobs) != 0 {
		t.Errorf("left: %+v", list.Jobs)
	}

	for _, body := range []string{`{"quality":"9000p"}`, `{"position":-1}`, `{"player":"` + strings.Repeat("x", 65) + `"}`} {
		c.want(400, "POST", playbackOf("Loud"), body, nil)
	}
}

func TestQualityOfADevice(t *testing.T) {
	f := newFixture(t)
	c := f.viewer(f.admin())
	c.want(404, "PATCH", "/api/v1/renderers/tv", `{"quality":"720p"}`, nil) // casting is off
	d := f.casting().Info()
	path := "/api/v1/renderers/" + url.PathEscape(d.ID)
	c.want(204, "PATCH", path, `{"quality":"720p"}`, nil)
	if got, err := f.server.Devices.Get(d.ID); err != nil || got.Quality != "720p" {
		t.Errorf("remembered %+v, %v", got, err)
	}
	c.want(204, "PATCH", path, `{"quality":""}`, nil)
	// One choice doesn't undo another.
	c.want(204, "PATCH", path, `{"draw_subtitles":true}`, nil)
	c.want(204, "PATCH", path, `{"quality":"480p"}`, nil)
	if got, err := f.server.Devices.Get(d.ID); err != nil || got.Quality != "480p" || !got.DrawSubtitles {
		t.Errorf("remembered %+v, %v", got, err)
	}
	c.want(400, "PATCH", path, `{"quality":"huge"}`, nil)
	c.want(400, "PATCH", path, `{}`, nil)
	c.want(404, "PATCH", "/api/v1/renderers/unknown", `{"quality":"720p"}`, nil)
}

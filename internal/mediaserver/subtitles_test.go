package mediaserver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

func TestSubtitlesWhenBrowsing(t *testing.T) {
	f := newFixture(t)
	// ask looks at the same film as a device would.
	ask := func(agent, filter string) (object, string) {
		t.Helper()
		f.agent = agent
		defer func() { f.agent = "" }()
		out, code := f.call("ContentDirectory", "Browse", "ObjectID", objectID{'l', f.videos.ID, everything}.String(), "BrowseFlag", browseChildren,
			"Filter", filter, "StartingIndex", "0", "RequestedCount", "0", "SortCriteria", "")
		return f.result(out, code).get(t, titleFor(agent)), out["Result"]
	}
	subtitles := func(o object) (urls []string) {
		for _, r := range o.Res {
			if strings.Contains(r.URL, subtitlePath) {
				urls = append(urls, r.URL)
			}
		}
		return urls
	}

	plain, body := ask("Something/1.0", "*")
	all := subtitles(plain)
	if len(all) != 3 || len(plain.Caption) != 0 || strings.Contains(body, "xmlns:sec") || strings.Contains(body, "xmlns:pv") {
		t.Fatalf("listed as %+v in %s", plain, body)
	}
	if strings.Contains(plain.Res[0].URL, subtitlePath) {
		t.Error("the film doesn't come first")
	}
	for i, want := range []string{"<i>Hallo</i>", "Hello", "Été forcé"} { // that one is no good to most people
		resp, body := f.do("GET", all[i], "")
		if resp.StatusCode != 200 || !strings.Contains(body, want) || resp.Header.Get("Content-Type") != "text/srt" || resp.ContentLength != int64(len(body)) {
			t.Errorf("%s: status %d, %v, %q", all[i], resp.StatusCode, resp.Header, body)
		}
	}
	for agent, want := range map[string]int{
		"DLNADOC/1.50 SEC_HHP_[TV] UE65JU7000/1.0 UPnP/1.0": 1, "DLNADOC/1.50 SEC_HHP_[PC]LPC001/1.0": 0, "DLNADOC/1.50 SEC_HHP_BD-D5100/1.0": 0,
		"Linux/2.6.31-1.0 UPnP/1.0 DLNADOC/1.50 INTEL_NMPR/2.0 LGE_DLNA_SDK/1.5.0": 0,
	} {
		o, _ := ask(agent, "*")
		if len(o.Caption) != want || (want == 1 && o.Caption[0] != all[0]) || len(subtitles(o)) != 3 {
			t.Errorf("%s gets %+v", agent, o)
		}
	}
	if o, _ := ask("x", "dc:title,sec:CaptionInfoEx"); len(o.Caption) != 1 {
		t.Errorf("a device that asks gets %+v", o)
	}
	if o, _ := ask("x", "res,res@pv:subtitleFileUri"); o.Res[0].CaptionURL != all[0] {
		t.Errorf("a device that asks gets %+v", o)
	}

	// Samsung's devices ask when they play it.
	const ask1, answer = "getCaptionInfo.sec", "CaptionInfo.sec"
	if resp, _ := f.do("HEAD", plain.original(), "", ask1, "1"); fmt.Sprint(resp.Header[http.CanonicalHeaderKey(answer)]) != "["+all[0]+"]" {
		t.Errorf("headers %v", resp.Header)
	}
	if resp, _ := f.do("HEAD", plain.original(), ""); resp.Header.Get(answer) != "" {
		t.Error("told a device that didn't ask")
	}

	for _, tt := range []struct {
		path   string
		header []string
		status int
	}{
		{all[0], []string{"transferMode.dlna.org", "Streaming"}, 200}, {all[0], []string{"Range", "bytes=0-9"}, 206},
		{strings.Replace(all[0], ".srt", ".vtt", 1), nil, 404}, {strings.Replace(all[0], ".srt", "", 1), nil, 404},
		{strings.Replace(all[0], "/i", "/c", 1), nil, 404}, {subtitlePath + "i999/s1.srt", nil, 404},
		{subtitlePath + plain.ID + "/s999.srt", nil, 404}, {subtitlePath + plain.ID + "/e2.srt", nil, 404},
	} {
		if resp, _ := f.do("GET", tt.path, "", tt.header...); resp.StatusCode != tt.status {
			t.Errorf("%s %v: status %d, want %d", tt.path, tt.header, resp.StatusCode, tt.status)
		}
	}

	// Nothing of a private library can be had, not even by guessing. Another
	// film that is shared doesn't open a way to them either.
	f.share(f.videos, false)
	for _, url := range all {
		for _, method := range []string{"GET", "HEAD"} {
			if resp, _ := f.do(method, url, ""); resp.StatusCode != 404 {
				t.Errorf("%s %s when it isn't shared: status %d", method, url, resp.StatusCode)
			}
		}
		_, name, _ := strings.Cut(url, plain.ID+"/")
		for i := range 20 {
			if resp, _ := f.do("GET", fmt.Sprintf("%si%d/%s", subtitlePath, i, name), ""); resp.StatusCode != 404 {
				t.Errorf("guessed the subtitles of item %d", i)
			}
		}
	}
}

// titleFor returns the film's title as a device gets it. Some need a dot.
func titleFor(agent string) string {
	if strings.Contains(agent, "LGE_DLNA_SDK/1.5") {
		return "Pilot."
	}
	return "Pilot"
}

func TestSubtitlesWhenCasting(t *testing.T) {
	f := newFixture(t)
	f.share(f.videos, false)
	text := filepath.Join(t.TempDir(), "x.srt")
	const cues = "1\n00:00:01,000 --> 00:00:02,000\nFirst & <i>foremost</i>\n\n2\n00:00:03,000 --> 00:00:05,000\nSecond\n\n3\n00:00:06,000 --> 00:00:07,000\nThird\n"
	if err := os.WriteFile(text, []byte(cues), 0o600); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(f.videos.Root, "Inside.mkv")
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=gray:size=64x64:duration=8", "-i", text,
		"-map", "0", "-map", "1", "-c:v", "libx264", film).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f.scan(f.videos)

	var current Cast
	server := New(Config{
		Library: f.db.Shared(), Artwork: f.server.Artwork, UUID: testUUID, Name: "x", Log: slog.New(slog.DiscardHandler),
		Convert: f.server.Convert, Subtitles: f.server.Subtitles,
		Cast: func(_ context.Context, token string) (Cast, error) {
			if token != "TOKEN" {
				return Cast{}, store.ErrNotFound
			}
			return current, nil
		},
	})
	f.http.Close()
	f.http = httptest.NewServer(server.Handler())
	t.Cleanup(f.http.Close)

	items, _, err := f.db.Items(t.Context(), f.videos.ID, store.Page{})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		if file, info, err := f.db.ItemFile(t.Context(), i.ID); err == nil && file.Path == "Inside.mkv" {
			current = Cast{ID: "1", Device: "TV", Item: i, Library: f.videos, File: file, Info: info}
		}
	}
	track := media.Subtitles(current.Info, nil)[0]

	// Without any, nothing is said.
	const ask = "getCaptionInfo.sec"
	if resp, _ := f.do("HEAD", "/cast/TOKEN/media.mkv", "", ask, "1"); resp.StatusCode != 200 || resp.Header.Get("CaptionInfo.sec") != "" {
		t.Errorf("status %d, %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := f.do("GET", "/cast/TOKEN/subtitles.srt", ""); resp.StatusCode != 404 {
		t.Errorf("without subtitles: status %d", resp.StatusCode)
	}

	current.Subtitle = &track
	if resp, _ := f.do("HEAD", "/cast/TOKEN/media.mkv", "", ask, "1"); resp.Header.Get("CaptionInfo.sec") != f.http.URL+"/cast/TOKEN/subtitles.srt" {
		t.Errorf("headers %v", resp.Header)
	}
	check := func(name, mimeType string, want ...string) {
		t.Helper()
		resp, body := f.do("GET", "/cast/TOKEN/"+name, "")
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != mimeType {
			t.Errorf("%s: status %d, %v", name, resp.StatusCode, resp.Header)
		}
		if got := strings.Count(body, " --> "); got != len(want) {
			t.Errorf("%s has %d cues: %q", name, got, body)
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%q isn't in %q", w, body)
			}
		}
	}
	check("subtitles.srt", "text/srt", "00:00:01,000 --> 00:00:02,000\r\nFirst & <i>foremost</i>\r\n", "00:00:03,000 --> 00:00:05,000\r\nSecond", "Third")
	check("subtitles.vtt", "text/vtt; charset=utf-8", "00:00:01.000 --> 00:00:02.000\nFirst &amp; <i>foremost</i>\n", "Second", "Third")

	// What starts further on has a clock of its own.
	plan := playback.Decide(playback.Media{Kind: media.Video, Container: media.Matroska, Info: current.Info}, device.Unknown().Capabilities(), playback.Preferences{Outputs: []string{media.MPEGTS}, Failed: true})
	current.Plan, current.Start = &plan, 4*time.Second
	check("subtitles.srt", "text/srt", "1\r\n00:00:00,000 --> 00:00:01,000\r\nSecond", "00:00:02,000 --> 00:00:03,000\r\nThird")
	if resp, _ := f.do("HEAD", "/cast/TOKEN/converted.ts", "", ask, "1"); resp.Header.Get("CaptionInfo.sec") == "" {
		t.Errorf("headers %v", resp.Header)
	}
	if resp, _ := f.do("GET", "/cast/OTHER/subtitles.srt", ""); resp.StatusCode != 404 {
		t.Errorf("with another token: status %d", resp.StatusCode)
	}
}

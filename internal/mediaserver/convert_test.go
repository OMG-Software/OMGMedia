package mediaserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// contains lists the codecs in a file, and how long it is in seconds.
func contains(t *testing.T, data string) (codecs string, length float64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Streams []struct {
			Codec string `json:"codec_name"`
		}
		Format struct{ Duration string }
	}
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Streams {
		codecs += " " + s.Codec
	}
	length, _ = strconv.ParseFloat(p.Format.Duration, 64)
	return strings.TrimSpace(codecs), length
}

func TestConverted(t *testing.T) {
	f := newFixture(t)
	testmedia.Clock(t, filepath.Join(f.videos.Root, "Long.mkv"), 10, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "aac")
	f.scan(f.videos)
	films := f.children(objectID{'l', f.videos.ID, everything}.String())

	// The best comes first: the original if nearly any device can play it.
	for title, want := range map[string]string{"Film & \"Friends\"": "/media/ /converted/", "Long": "/converted/ /media/", "Pilot": "/media/ /converted/ /subtitles/ /subtitles/ /subtitles/"} {
		var got []string
		for _, r := range films.get(t, title).Res {
			u, err := url.Parse(r.URL)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, strings.SplitAfter(u.Path, "/")[0]+strings.SplitAfter(u.Path, "/")[1])
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s has %v, not %s", title, got, want)
		}
	}
	long := films.get(t, "Long").Res[0]
	if long.Resolution != "320x180" || !strings.HasPrefix(long.Duration, "0:00:10") || !strings.HasSuffix(long.URL, ".ts") {
		t.Errorf("listed as %+v", long)
	}

	const seek = "TimeSeekRange.dlna.org"
	for _, tt := range []struct {
		method string
		header []string
		status int
		answer string // to seeking
		length float64
	}{
		{"HEAD", nil, 200, "", 0},
		{"HEAD", []string{seek, "npt=4-"}, 206, "npt=0:00:04.000-/*", 0},
		{"GET", []string{seek, "npt=nonsense"}, 400, "", 0},
		{"GET", []string{seek, "npt=-5"}, 400, "", 0},
		{"GET", []string{seek, "bytes=0-"}, 400, "", 0},
		{"GET", []string{seek, "npt=11-"}, 416, "", 0},
		{"GET", []string{seek, "npt=9999999-"}, 416, "", 0},
		{"GET", []string{"Range", "bytes=1000-"}, 416, "", 0},
		{"GET", []string{"PlaySpeed.dlna.org", "speed=2"}, 406, "", 0},
		{"GET", []string{"transferMode.dlna.org", "Interactive"}, 406, "", 0},
		{"POST", nil, 405, "", 0},
		{"", nil, 0, "", 0}, // nothing so far may have converted anything
		{"GET", nil, 200, "", 10},
		{"GET", []string{"Range", "bytes=0-"}, 200, "", 10},
		{"GET", []string{seek, "npt=0:00:07.500-"}, 206, "npt=0:00:07.500-/*", 2.5},
		{"GET", []string{seek, "npt=4.0-9.0", "Range", "bytes=0-"}, 206, "npt=0:00:04.000-/*", 6},
	} {
		if tt.method == "" {
			if jobs := f.server.Convert.List(); len(jobs) != 0 {
				t.Errorf("converting %+v", jobs)
			}
			continue
		}
		resp, body := f.do(tt.method, long.URL, "", tt.header...)
		if resp.StatusCode != tt.status || resp.Header.Get("Timeseekrange.dlna.org") != tt.answer {
			t.Errorf("%s %v: status %d, headers %v", tt.method, tt.header, resp.StatusCode, resp.Header)
		}
		if tt.length == 0 {
			continue
		}
		if resp.Header.Get("Accept-Ranges") != "none" || resp.ContentLength >= 0 {
			t.Errorf("%s %v: headers %v", tt.method, tt.header, resp.Header)
		}
		if codecs, length := contains(t, body); codecs != "h264 aac" || length < tt.length-0.3 || length > tt.length+0.3 {
			t.Errorf("%s %v: got %s, %.1f seconds", tt.method, tt.header, codecs, length)
		}
	}

	// A picture that isn't converted can only start where there's a whole one,
	// and the answer says where that was.
	film := films.get(t, "Pilot").Res[1].URL
	// Versions of ffmpeg differ by a few milliseconds about when a file starts.
	if resp, _ := f.do("GET", film, "", seek, "npt=1.0-"); resp.StatusCode != 206 || !strings.HasPrefix(resp.Header.Get("Timeseekrange.dlna.org"), "npt=0:00:00.0") {
		t.Errorf("not converting the picture: status %d, headers %v", resp.StatusCode, resp.Header)
	}

	// Its name has to be right, and it must be shared.
	for _, path := range []string{strings.Replace(long.URL, ".ts", ".avi", 1), strings.Replace(long.URL, ".ts", "", 1), "/converted/i999.ts", "/converted/c1.ts", "/converted/x"} {
		if resp, _ := f.do("GET", path, ""); resp.StatusCode != 404 {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}
	// A device can remember an address from when it got another container.
	if resp, _ := f.do("HEAD", strings.Replace(long.URL, ".ts", ".mp4", 1), ""); resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp4" {
		t.Errorf("another container: status %d, headers %v", resp.StatusCode, resp.Header)
	}
	f.share(f.videos, false)
	for _, method := range []string{"GET", "HEAD"} {
		if resp, _ := f.do(method, long.URL, ""); resp.StatusCode != 404 {
			t.Errorf("%s when it isn't shared: status %d", method, resp.StatusCode)
		}
	}
}

// A device that's paused stops reading, but stays connected. That must not keep
// anything alive that should end.
func TestStoppingWhatADeviceDoesNotRead(t *testing.T) {
	f := newFixture(t)
	film := filepath.Join(f.videos.Root, "Noise.avi")
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=gray:size=640x360:rate=24:duration=30,noise=alls=60:allf=t",
		"-c:v", "wmv2", "-q:v", "4", film).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f.scan(f.videos)
	u, err := url.Parse(f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Noise").Res[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET "+u.Path+" HTTP/1.1\r\nHost: "+u.Host+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	in := bufio.NewReader(c)
	if line, err := in.ReadString('\n'); err != nil || !strings.Contains(line, "200") {
		t.Fatalf("%q, %v", line, err)
	}
	jobs := f.server.Convert.List()
	if len(jobs) != 1 || jobs[0].For[0] != "A device at 127.0.0.1" {
		t.Fatalf("converting %+v", jobs)
	}
	if err := f.server.Convert.Stop(jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(in) // which only returns if the connection was closed
	if strings.HasSuffix(string(rest), "0\r\n\r\n") {
		t.Error("it looks as if that was the whole film")
	}
	if resp, _ := f.do("GET", u.String(), ""); resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("asking again: status %d", resp.StatusCode)
	}
}

// A device may only have so many conversions, and whatever it asked for first
// makes way. That can be before the answer to it begins. It must not hear that
// the film isn't there, as it may remember that.
func TestAskingForTooMuchAtOnce(t *testing.T) {
	f := newFixture(t)
	const films = 12
	testmedia.Clock(t, filepath.Join(f.videos.Root, "Many 0.mkv"), 4, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "aac")
	for i := 1; i < films; i++ {
		copyFile(t, filepath.Join(f.videos.Root, "Many 0.mkv"), filepath.Join(f.videos.Root, fmt.Sprintf("Many %d.mkv", i)))
	}
	f.scan(f.videos)
	var urls []string
	for _, o := range f.children(objectID{'l', f.videos.ID, everything}.String()).objects {
		if strings.HasPrefix(o.Title, "Many") {
			urls = append(urls, o.Res[0].URL)
		}
	}
	if len(urls) != films {
		t.Fatalf("found %v", urls)
	}
	var wg sync.WaitGroup
	begin := make(chan struct{})
	answers := make([]*http.Response, films)
	for i, u := range urls {
		wg.Go(func() {
			<-begin
			resp, err := http.Get(u)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body) // some are cut off
			answers[i] = resp
		})
	}
	close(begin)
	wg.Wait()
	refused := 0
	for i, resp := range answers {
		switch {
		case resp == nil || resp.StatusCode == 200:
		case resp.StatusCode == 503 && resp.Header.Get("Retry-After") != "":
			refused++
		default:
			t.Errorf("%s: status %d, %v", urls[i], resp.StatusCode, resp.Header)
		}
	}
	if refused == 0 {
		t.Error("every one was sent, so this tests nothing")
	}
}

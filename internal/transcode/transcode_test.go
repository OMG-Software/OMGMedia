package transcode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	profiles "github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// fixture is a running manager, and a library to convert.
type fixture struct {
	*Manager
	t       *testing.T
	library string
	stop    func()
}

func newFixture(t *testing.T, change func(*Manager)) *fixture {
	t.Helper()
	testmedia.Needed(t)
	m, err := New(Config{
		FFmpeg: "ffmpeg", FFprobe: "ffprobe", Dir: filepath.Join(t.TempDir(), "transcode"), DiskLimit: 1 << 30, MaxJobs: 3,
		Encoder: Software, Log: slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(m)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- m.Run(ctx) }()
	f := &fixture{Manager: m, t: t, library: t.TempDir()}
	stopped := false
	f.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		// Everything has to be gone once Run has returned.
		if left, _ := os.ReadDir(m.Dir); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	}
	t.Cleanup(f.stop)
	for m.running() == nil {
		// Run is about to start.
	}
	return f
}

func (m *Manager) running() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ctx
}

// source describes a file in the library.
func (f *fixture) source(name string) (Source, playback.Media) {
	f.t.Helper()
	kind := media.KindOf(name)
	info, err := probe.Prober{Program: "ffprobe"}.Probe(f.t.Context(), filepath.Join(f.library, name), kind)
	if err != nil {
		f.t.Fatal(err)
	}
	return Source{ItemID: 7, Title: name, Root: f.library, Path: name, Info: info}, playback.Media{Kind: kind, Container: media.Container(name, info), Info: info}
}

// request asks for a file as a device would get it.
func (f *fixture) request(name string, caps playback.Capabilities, prefs playback.Preferences, start time.Duration) Request {
	f.t.Helper()
	src, m := f.source(name)
	d := playback.Decide(m, caps, prefs)
	if d.Method != playback.Remux && d.Method != playback.Transcode {
		f.t.Fatalf("%s: %s because %q", name, d.Method, d.Reasons)
	}
	return Request{Owner: Owner{ID: "me", Name: "Me"}, Source: src, Plan: d, Start: start}
}

func (f *fixture) open(r Request) *Job {
	f.t.Helper()
	j, err := f.Open(f.t.Context(), r)
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

var hls = playback.Preferences{Outputs: []string{media.HLS}}

// all returns everything that a job makes, as one file.
func all(t *testing.T, j *Job) []byte {
	t.Helper()
	if j.Container() != media.HLS {
		r, err := j.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var data []byte
	seen := map[string]bool{}
	next := 0 // the first segment that hasn't been read
	for {
		if err := j.await(t.Context(), 0, func() bool { return j.ended || (next-j.number < len(j.pieces) && j.pieces[next-j.number].whole) }); err != nil {
			t.Fatal(err)
		}
		list, err := j.Playlist(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(list)) {
			line = strings.TrimSpace(line)
			if name, ok := strings.CutPrefix(line, `#EXT-X-MAP:URI="`); ok {
				line = strings.TrimSuffix(name, `"`)
			}
			if line == "" || strings.HasPrefix(line, "#") || seen[line] {
				continue
			}
			seen[line] = true
			if strings.HasSuffix(line, ".m4s") {
				next++
			}
			s, err := j.Segment(line)
			if err != nil {
				t.Fatal(err)
			}
			part, err := io.ReadAll(s)
			s.Close()
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, part...)
		}
		if strings.Contains(string(list), "#EXT-X-ENDLIST") {
			return data
		}
	}
}

type probed struct {
	Streams []struct {
		Codec         string `json:"codec_name"`
		Tag           string `json:"codec_tag_string"`
		Width, Height int
		PixFmt        string `json:"pix_fmt"`
		Transfer      string `json:"color_transfer"`
		Channels      int
		Rate          string `json:"avg_frame_rate"`
		SideData      []any  `json:"side_data_list"`
	}
	Format struct {
		Name     string `json:"format_name"`
		Start    string `json:"start_time"`
		Duration string
	}
}

func save(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func run(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, stderr.String())
	}
	return out
}

func look(t *testing.T, path string) (p probed) {
	t.Helper()
	if err := json.Unmarshal(run(t, "ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", path), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// clock reads a film made by testmedia.Clock. It returns the time in the film
// at the start, and how much later the first beep starts than its picture.
func clock(t *testing.T, path string) (start, late time.Duration) {
	t.Helper()
	const rate = 48
	pixels := run(t, "ffmpeg", "-v", "error", "-i", path, "-vf", fmt.Sprintf("fps=%d:start_time=0,scale=2:2,format=yuv420p", rate), "-f", "rawvideo", "-")
	sound := run(t, "ffmpeg", "-v", "error", "-i", path, "-vn", "-af", "aresample=8000:async=1:first_pts=0", "-ac", "1", "-f", "s16le", "-")
	const frame = 6 // bytes: four of brightness, two of colour
	second := func(n int) int { return (int(pixels[n*frame]) - 20 + 4) / 8 }
	// Where one second ends, the time is known exactly.
	change := 0
	for n := range len(pixels) / frame {
		if second(n) != second(0) {
			change = n
			break
		}
	}
	if change == 0 {
		t.Fatal("the picture never changes")
	}
	start = time.Duration(second(change))*time.Second - time.Duration(change)*time.Second/rate

	// Find the first beep that begins, rather than one that's cut off.
	silent := 1000
	for i := 0; i+1 < len(sound); i += 2 {
		if level := int16(uint16(sound[i]) | uint16(sound[i+1])<<8); level < 1500 && level > -1500 {
			silent++
			continue
		}
		at := start + time.Duration(i/2)*time.Second/8000
		beep := at.Round(4 * time.Second)
		if silent > 800 && (i > 0 || within(at-beep, 50*time.Millisecond)) {
			return start, at - beep
		}
		silent = 0
	}
	t.Fatal("it never beeps")
	return 0, 0
}

func within(d, limit time.Duration) bool { return d < limit && d > -limit }

func TestResults(t *testing.T) {
	f := newFixture(t, nil)
	testmedia.Clock(t, filepath.Join(f.library, "dts.mkv"), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2", "-ac", "6")
	testmedia.Clock(t, filepath.Join(f.library, "hevc.mkv"), 14, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "ac3", "-ac", "2")
	testmedia.Clock(t, filepath.Join(f.library, "aac.mkv"), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac", "-ac", "2")
	run(t, "ffmpeg", "-v", "error", "-i", filepath.Join(f.library, "aac.mkv"), "-c", "copy", filepath.Join(f.library, "aac.ts"))
	testmedia.Clock(t, filepath.Join(f.library, "old.avi"), 14, "-c:v", "mpeg4", "-c:a", "libmp3lame", "-ac", "2")

	hevc := playback.Capabilities{Containers: []playback.ContainerSupport{{Name: media.HLS, Video: []string{"hevc"}, Audio: []string{"ac3"}}}}
	device := func(output string) playback.Preferences {
		return playback.Preferences{Outputs: []string{output}, Failed: true}
	}
	for _, tt := range []struct {
		name  string
		caps  playback.Capabilities
		prefs playback.Preferences
		start time.Duration
		at    time.Duration // where it really starts
		want  string
	}{
		{"dts.mkv", playback.Browser, hls, 0, 0, "h264 aac"},
		{"dts.mkv", playback.Browser, hls, 7 * time.Second, 4 * time.Second, "h264 aac"},
		{"aac.mkv", playback.Browser, hls, 9 * time.Second, 8 * time.Second, "h264 aac"},
		{"aac.ts", playback.Browser, hls, 0, 0, "h264 aac"},                                                            // AAC is kept in another way there
		{"aac.ts", profiles.Unknown().Capabilities(), device(media.MP4), 5 * time.Second, 8 * time.Second, "h264 aac"}, // without an index, the next is easier to find
		{"hevc.mkv", playback.Browser, hls, 0, 0, "h264 aac"},
		{"hevc.mkv", playback.Browser, hls, 6500 * time.Millisecond, 6500 * time.Millisecond, "h264 aac"},
		{"hevc.mkv", hevc, hls, 5 * time.Second, 4 * time.Second, "hevc ac3"},
		{"old.avi", playback.Browser, hls, 5 * time.Second, 5 * time.Second, "h264 aac"},
		{"hevc.mkv", profiles.Unknown().Capabilities(), device(media.MPEGTS), 5 * time.Second, 5 * time.Second, "h264 ac3"},
		{"dts.mkv", profiles.Unknown().Capabilities(), device(media.MPEGTS), 5 * time.Second, 4 * time.Second, "h264 aac"},
		{"dts.mkv", profiles.Unknown().Capabilities(), device(media.Matroska), 0, 0, "h264 aac"},
		{"dts.mkv", profiles.Unknown().Capabilities(), device(media.MP4), 9 * time.Second, 8 * time.Second, "h264 aac"},
		{"old.avi", profiles.Unknown().Capabilities(), device(media.MPEGTS), 0, 0, "h264 mp3"},
	} {
		r := f.request(tt.name, tt.caps, tt.prefs, tt.start)
		label := fmt.Sprintf("%s as %s from %s", tt.name, r.Plan.Container, tt.start)
		j := f.open(r)
		if !within(j.Start-tt.at, 50*time.Millisecond) {
			t.Errorf("%s: starts at %s", label, j.Start)
		}
		path := save(t, all(t, j))
		p := look(t, path)
		var codecs []string
		for _, s := range p.Streams {
			codecs = append(codecs, s.Codec)
			if s.Codec == "hevc" && s.Tag != "hvc1" {
				t.Errorf("%s: tagged %s", label, s.Tag)
			}
			if s.Channels > 2 {
				t.Errorf("%s: %d channels", label, s.Channels)
			}
		}
		if got := strings.Join(codecs, " "); got != tt.want {
			t.Errorf("%s: %s, want %s", label, got, tt.want)
		}
		if first := parseSeconds(p.Format.Start); r.Plan.Container == media.HLS && !within(first, 100*time.Millisecond) {
			t.Errorf("%s: its times start at %s", label, first)
		}
		start, late := clock(t, path)
		if !within(start-j.Start, 80*time.Millisecond) {
			t.Errorf("%s: shows %s, but claims to start at %s", label, start, j.Start)
		}
		if !within(late, 80*time.Millisecond) {
			t.Errorf("%s: sound is %s late", label, late)
		}
		if made := j.status(); !within(made.Reached-14*time.Second, 300*time.Millisecond) || made.State != Finished {
			t.Errorf("%s: %+v", label, made)
		}
	}
}

func TestSegments(t *testing.T) {
	f := newFixture(t, nil)
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 21, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2")
	j := f.open(f.request("a.mkv", playback.Browser, hls, 0))
	all(t, j)
	list, err := j.Playlist(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:20
#EXT-X-START:TIME-OFFSET=0
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-DISCONTINUITY-SEQUENCE:0
#EXT-X-MAP:URI="start-0.mp4"
#EXTINF:4.000000,
0.m4s
#EXTINF:4.000000,
1.m4s
#EXTINF:4.000000,
2.m4s
#EXTINF:8.000000,
3.m4s
#EXTINF:0.999000,
4.m4s
#EXT-X-ENDLIST
`
	// ffmpeg's versions disagree about the last one.
	if strings.Replace(string(list), "1.000000,\n4.m4s", "0.999000,\n4.m4s", 1) != want {
		t.Errorf("got:\n%s", list)
	}
	for _, name := range []string{"5.m4s", "-1.m4s", "00.m4s", "+1.m4s", "0", "0.mp4", "start-1.mp4", "start-.mp4", "../0.m4s", "99999999999999999999.m4s", ""} {
		if s, err := j.Segment(name); err == nil || s != nil {
			t.Errorf("%q: got something", name)
		}
	}
}

// Pictures have to look right, and not only be there.
func TestColoursAndRotation(t *testing.T) {
	f := newFixture(t, nil)
	corners := func(path string) []byte {
		all := run(t, "ffmpeg", "-v", "error", "-i", path, "-vf", "scale=16:16:flags=area,format=rgb24", "-frames:v", "1", "-f", "rawvideo", "-")
		var four []byte
		for _, at := range []int{4*16 + 4, 4*16 + 12, 12*16 + 4, 12*16 + 12} { // the middle of each
			four = append(four, all[3*at:3*at+3]...)
		}
		return four
	}
	const quarters = "color=black:size=320x180:rate=24:duration=1,format=yuv444p,drawbox=0:0:160:90:red:fill,drawbox=160:0:160:90:green:fill,drawbox=0:90:160:90:blue:fill,drawbox=160:90:160:90:gray:fill"
	plain := filepath.Join(f.library, "plain.mp4")
	run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", quarters, "-c:v", "libx264", "-pix_fmt", "yuv420p", plain)
	run(t, "ffmpeg", "-v", "error", "-display_rotation", "90", "-i", plain, "-c", "copy", filepath.Join(f.library, "turned.mp4"))
	// 203 is how bright white is in HDR, when it's nothing special.
	for name, transfer := range map[string]string{"hdr10.mkv": "smpte2084", "hlg.mkv": "arib-std-b67"} {
		run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", quarters, "-vf",
			"zscale=pin=bt709:tin=bt709:min=bt709:rin=tv:p=bt2020:t="+transfer+":m=bt2020nc:r=tv:npl=203,format=yuv420p10le",
			"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error",
			"-color_primaries", "bt2020", "-color_trc", transfer, "-colorspace", "bt2020nc", filepath.Join(f.library, name))
	}
	original := corners(plain) // red, green; blue, gray
	turned := append(append(append(append([]byte{}, original[3:6]...), original[9:12]...), original[0:3]...), original[6:9]...)

	avi := playback.Capabilities{Containers: []playback.ContainerSupport{{Name: media.MPEGTS, Video: []string{"h264"}}}}
	ts := playback.Preferences{Outputs: []string{media.MPEGTS}}
	for _, tt := range []struct {
		name          string
		caps          playback.Capabilities
		prefs         playback.Preferences
		width, height int
		want          []byte
		limit         float64
	}{
		{"turned.mp4", avi, ts, 180, 320, turned, 12},
		{"hdr10.mkv", playback.Browser, hls, 320, 180, original, 65}, // white gets darker, to leave room for what's brighter
		{"hlg.mkv", playback.Browser, hls, 320, 180, original, 65},
	} {
		j := f.open(f.request(tt.name, tt.caps, tt.prefs, 0))
		path := save(t, all(t, j))
		v := look(t, path).Streams[0]
		if v.Width != tt.width || v.Height != tt.height || v.PixFmt != "yuv420p" || len(v.SideData) > 0 || strings.Contains(v.Transfer, "2084") || strings.Contains(v.Transfer, "b67") {
			t.Errorf("%s: %+v", tt.name, v)
		}
		got := corners(path)
		if d := difference(got, tt.want); d > tt.limit {
			t.Errorf("%s: colours are %v, want %v (differ by %.0f)", tt.name, got, tt.want, d)
		}
		t.Logf("%s: %v, want %v", tt.name, got, tt.want)
	}
}

func TestLessRoomThanFilm(t *testing.T) {
	for _, output := range []string{media.HLS, media.MPEGTS} {
		f := newFixture(t, func(m *Manager) { m.DiskLimit = 3 << 20 }) // so 1 MB each
		run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=60,noise=alls=40:allf=t", "-f", "lavfi", "-i", "sine=duration=60",
			"-c:v", "libx264", "-preset", "ultrafast", "-b:v", "2M", "-maxrate", "2M", "-bufsize", "1M", "-g", "24", "-pix_fmt", "yuv420p", "-c:a", "dca", "-strict", "-2",
			filepath.Join(f.library, "a.mkv"))
		caps := profiles.Unknown().Capabilities()
		if output == media.HLS {
			caps = playback.Browser
		}
		r := f.request("a.mkv", caps, playback.Preferences{Outputs: []string{output}}, 0)
		j := f.open(r)
		// Nobody reads, so it stops when there's enough.
		if output == media.HLS {
			if err := j.await(t.Context(), 0, func() bool { return j.size > 1<<20 }); err != nil {
				t.Fatal(err)
			}
		}
		if s := j.status(); s.State == Finished {
			t.Errorf("%s: it didn't wait: %+v", output, s)
		}
		data := all(t, j)
		if p := look(t, save(t, data)); len(data) < 12<<20 || (output == media.MPEGTS && !within(parseSeconds(p.Format.Duration)-60*time.Second, time.Second)) {
			t.Errorf("%s: %d bytes, %+v", output, len(data), p.Format)
		}
		if j.size > 2*pieceBytes+(1<<20) || j.fresh() { // the last two pieces, at most
			t.Errorf("%s: %d bytes are still on the disk", output, j.size)
		}
		if _, err := j.Read(t.Context()); err == nil {
			t.Errorf("%s: its beginning is gone", output)
		}
		f.stop()
	}
}

func TestSharingAndLimits(t *testing.T) {
	f := newFixture(t, nil)
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2")
	r := f.request("a.mkv", playback.Browser, hls, 0)
	as := func(o Owner, start time.Duration) Request {
		r := r
		r.Owner, r.Start = o, start
		return r
	}
	try := func(o Owner, start time.Duration, want error) *Job {
		t.Helper()
		j, err := f.Open(t.Context(), as(o, start))
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", o.ID, err, want)
		}
		return j
	}
	alive := func(j *Job) bool { return j.ctx.Err() == nil }

	ann, bob, guest := Owner{ID: "ann", Name: "Ann"}, Owner{ID: "bob", Name: "Bob"}, Owner{ID: "tv", Jobs: 2, Guest: true}
	first := try(ann, 0, nil)
	if try(bob, 0, nil) != first {
		t.Error("the same thing is converted twice")
	}
	if got := f.Using(filepath.Join(f.library, "a.mkv")); !slices.Equal(got, []string{"Ann", "Bob"}) {
		t.Errorf("it's in use by %v", got)
	}
	if got := f.Using(filepath.Join(f.library, "b.mkv")); len(got) != 0 {
		t.Errorf("another file is in use by %v", got)
	}
	// Ann moves on, but Bob is still watching.
	second := try(ann, 5*time.Second, nil)
	if second == first || !alive(first) {
		t.Error("Bob lost his film")
	}
	third := try(bob, 9*time.Second, nil)
	if alive(first) {
		t.Error("nobody watches the first any more")
	}
	<-first.done
	if _, err := f.Find(first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("found it: %v", err)
	}

	// Guests have to leave room for someone else.
	f.Release("bob")
	<-third.done
	g1 := try(guest, 0, nil)
	try(Owner{ID: "tv2", Jobs: 2, Guest: true}, 5*time.Second, nil) // this one is shared
	if got := len(f.List()); got != 2 {
		t.Errorf("%d jobs", got)
	}
	g2 := try(Owner{ID: "tv3", Jobs: 2, Guest: true}, 9*time.Second, nil)
	try(Owner{ID: "tv4", Jobs: 2, Guest: true}, 12500*time.Millisecond, ErrBusy)
	try(Owner{ID: "carol"}, 12500*time.Millisecond, ErrBusy)

	// What has been paused for a while makes room.
	g1.mu.Lock()
	g1.used = time.Now().Add(-2 * spareAfter)
	g1.mu.Unlock()
	carol := try(Owner{ID: "carol", Keep: true}, 12500*time.Millisecond, nil)
	if alive(g1) || !alive(g2) || !alive(second) {
		t.Error("the wrong one was ended")
	}

	// An admin can end it for all, and it stays that way for a while.
	if err := f.Stop(carol.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Find(carol.ID); !errors.Is(err, ErrStopped) {
		t.Errorf("got %v", err)
	}
	if _, err := carol.Playlist(t.Context()); err != nil && !errors.Is(err, ErrStopped) {
		t.Errorf("got %v", err)
	}
	try(Owner{ID: "carol"}, 0, ErrStopped)
	if err := f.Stop("nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	f.sweep(time.Now().Add(refuseFor + time.Second))
	try(Owner{ID: "carol", Keep: true}, 0, nil)

	// Whatever nobody uses ends by itself, unless it's kept.
	f.sweep(time.Now().Add(idleAfter + time.Second))
	if left := f.List(); len(left) != 1 {
		t.Errorf("left: %+v", left)
	}
	f.stop()
	try(ann, 0, ErrStopping)
}

func TestDisconnecting(t *testing.T) {
	f := newFixture(t, func(m *Manager) { m.DiskLimit = 300 << 10 })
	run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=60", "-c:v", "mpeg4", "-q:v", "2", filepath.Join(f.library, "a.avi"))
	r := f.request("a.avi", playback.Capabilities{Containers: []playback.ContainerSupport{{Name: media.MPEGTS, Video: []string{"h264"}}}}, playback.Preferences{Outputs: []string{media.MPEGTS}}, 0)
	r.Owner = Owner{ID: "tv", Guest: true}
	j := f.open(r)
	ctx, cancel := context.WithCancel(t.Context())
	s, err := j.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(s, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	f.sweep(time.Now().Add(10 * time.Minute))
	if j.ctx.Err() != nil {
		t.Error("it ended though a device was connected")
	}
	cancel()
	for err == nil {
		_, err = s.Read(make([]byte, 1<<20))
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	s.Close()
	s.Close()
	f.sweep(time.Now().Add(guestIdleAfter + time.Second))
	<-j.done // so its process has ended as well
	if _, err := os.Stat(j.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its files are still there: %v", err)
	}
	if _, err := j.Read(t.Context()); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestBadFiles(t *testing.T) {
	f := newFixture(t, nil)
	dir := testmedia.Dir(t)
	for _, name := range []string{"h264-dts.mkv", "truncated.mkv", "not-media.mkv", "disguised-playlist.avi"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.library, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := f.request("h264-dts.mkv", playback.Browser, hls, 0)
	fails := func(what, path string) {
		t.Helper()
		r.Source.Path = path
		_, err := f.Open(t.Context(), r)
		if _, ok := errors.AsType[*FailedError](err); !ok {
			t.Errorf("%s: got %v", what, err)
		}
	}
	// The file has changed since it was scanned.
	fails("not media", "not-media.mkv")
	fails("a playlist in disguise", "disguised-playlist.avi")
	if err := os.WriteFile(filepath.Join(f.library, "empty.mkv"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fails("an empty file", "empty.mkv")

	// A file can be shorter than it says.
	end := f.request("h264-dts.mkv", profiles.Unknown().Capabilities(), playback.Preferences{Outputs: []string{media.MPEGTS}}, 0)
	info := *end.Source.Info
	info.Duration = time.Minute
	end.Source.Info, end.Plan.Video.Copy, end.Start = &info, false, 30*time.Second
	if _, err := f.Open(t.Context(), end); !errors.Is(err, errNothing) {
		t.Errorf("after the end: got %v", err)
	}

	outside := filepath.Join(t.TempDir(), "secret.mkv")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.library, "link.mkv")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"link.mkv", "../secret.mkv", outside, "gone.mkv", "."} {
		r.Source.Path = path
		if _, err := f.Open(t.Context(), r); err == nil {
			t.Errorf("%s: it was opened", path)
		}
	}

	// One that stops short plays as far as it goes.
	j := f.open(f.request("truncated.mkv", playback.Browser, hls, 0))
	if p := look(t, save(t, all(t, j))); len(p.Streams) != 2 {
		t.Errorf("got %+v", p)
	}
}

// Hardware can stop working at any time, for example when too many programs
// use it.
func TestHardwareFailsPartWay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ffmpeg is a shell script here")
	}
	script := filepath.Join(t.TempDir(), "ffmpeg")
	// Only when it converts a film, so that it passes the test at the start.
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncase \" $* \" in\n*\" -progress \"*fake=1*) ffmpeg -t 5 \"$@\"; echo 'the card fell out' >&2; exit 1;;\n*) exec ffmpeg \"$@\";;\nesac\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	tries := make(chan bool, 10)
	f := newFixture(t, func(m *Manager) {
		m.FFmpeg = script
		m.candidates = func() []*encoder {
			tries <- true
			return []*encoder{
				{name: "Broken", codec: "h264_no_such_thing", format: "yuv420p"},
				{name: "Fake", codec: "libx264", format: "yuv420p", options: []string{"-metadata", "fake=1"}},
			}
		}
	})
	proved := func() {
		t.Helper()
		<-tries
		for {
			if names, known := f.Hardware(); known && len(names) > 0 {
				if strings.Join(names, " ") != "Fake" {
					t.Fatalf("works: %v", names)
				}
				return
			}
			if t.Context().Err() != nil {
				t.Fatal("it was never tried")
			}
		}
	}
	proved()
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 14, "-vf", "scale=640:360", "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "ac3", "-ac", "2")
	for _, output := range []string{media.HLS, media.MPEGTS, media.Matroska} {
		caps := playback.Browser
		if output != media.HLS {
			caps = profiles.Unknown().Capabilities()
		}
		r := f.request("a.mkv", caps, playback.Preferences{Outputs: []string{output}}, time.Second)
		j := f.open(r)
		if s := j.status(); s.Encoder != "Fake" && s.Encoder != Software {
			t.Errorf("%s: encoder %q", output, s.Encoder)
		}
		if output == media.Matroska {
			// Two of these can't be joined, so it can only stop.
			s, err := j.Read(t.Context())
			if err == nil {
				_, err = io.Copy(io.Discard, s)
				s.Close()
			}
			if _, ok := errors.AsType[*FailedError](err); !ok {
				t.Errorf("%s: got %v", output, err)
			}
			proved()
			continue
		}
		data := all(t, j)
		if s := j.status(); s.Encoder != Software || !within(s.Reached-14*time.Second, 400*time.Millisecond) {
			t.Errorf("%s: %+v", output, s)
		}
		if output == media.HLS {
			list, err := j.Playlist(t.Context())
			if err != nil || !strings.Contains(string(list), "#EXT-X-DISCONTINUITY\n#EXT-X-MAP:URI=\"start-1.mp4\"") {
				t.Errorf("got %s, %v", list, err)
			}
			second, err := j.Segment("start-1.mp4")
			if err != nil {
				t.Fatal(err)
			}
			start, _ := io.ReadAll(second)
			// Each part has to be right by itself, as that's how it's played.
			at := bytes.LastIndex(data, start)
			before, _ := clock(t, save(t, data[:at]))
			after, late := clock(t, save(t, data[at:]))
			if !within(before-time.Second, 80*time.Millisecond) || after < 4*time.Second || after > 7*time.Second || !within(late, 80*time.Millisecond) {
				t.Errorf("parts start at %s and %s, with sound %s late", before, after, late)
			}
		} else if p := look(t, save(t, data)); !within(parseSeconds(p.Format.Duration)-13*time.Second, time.Second) {
			t.Errorf("%s: %+v", output, p.Format)
		}
		proved()
	}
}

// If the server is killed, nothing it started may stay.
func TestCrash(t *testing.T) {
	testmedia.Needed(t)
	if dir := os.Getenv("OMGMEDIA_CRASH_DIR"); dir != "" {
		f := newFixture(t, func(m *Manager) { m.Dir, m.DiskLimit = dir, 300<<10 })
		run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=60", "-c:v", "mpeg4", "-q:v", "2", filepath.Join(f.library, "a.avi"))
		j := f.open(f.request("a.avi", playback.Browser, hls, 0))
		if err := j.await(t.Context(), 0, func() bool { return j.since.IsZero() }); err != nil {
			t.Fatal(err)
		}
		j.mu.Lock()
		fmt.Printf("pid %d\n", j.process.PID())
		j.mu.Unlock()
		select {}
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrash$")
	cmd.Env = append(os.Environ(), "OMGMEDIA_CRASH_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := 0
	for line := make([]byte, 0, 100); pid == 0; {
		b := make([]byte, 1)
		if _, err := io.ReadFull(out, b); err != nil {
			t.Fatal("it ended by itself")
		}
		if line = append(line, b...); b[0] == '\n' {
			if _, err := fmt.Sscanf(string(line), "pid %d", &pid); err != nil {
				line = line[:0]
			}
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for alive(pid) {
		if t.Context().Err() != nil {
			t.Fatalf("process %d is still running", pid)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) == 0 {
		t.Error("a crash can't have cleared up")
	}
	keep := filepath.Join(dir, "holiday.mp4")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // some of it may have to wait until the next time
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 || left[0].Name() != "holiday.mp4" {
		t.Errorf("left: %v", left)
	}
}

// alive reports whether a process runs. One that has ended but that nobody
// waited for doesn't count.
func alive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	_, rest, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(rest, "Z") && strings.Contains(string(stat), "ffmpeg")
}

func TestOff(t *testing.T) {
	for _, m := range []*Manager{nil, {}} {
		if _, err := m.Open(t.Context(), Request{}); !errors.Is(err, ErrOff) {
			t.Errorf("got %v", err)
		}
		if len(m.Outputs(true))+len(m.Outputs(false)) != 0 {
			t.Error("it offers something")
		}
		if _, err := m.Find("x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("got %v", err)
		}
	}
}

func difference(a, b []byte) float64 {
	if len(a) != len(b) {
		return 255
	}
	worst := 0.0
	for i := range a {
		worst = max(worst, float64(max(a[i], b[i])-min(a[i], b[i])))
	}
	return worst
}

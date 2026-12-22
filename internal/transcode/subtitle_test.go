package transcode

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// withSubtitles gives a manager something to read them with.
func withSubtitles(t *testing.T) func(*Manager) {
	c, err := subtitle.OpenCache(t.TempDir(), 1<<20, "ffmpeg", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	go func() { close(started); _ = c.Run(ctx); close(done) }()
	<-started
	t.Cleanup(func() { cancel(); <-done })
	return func(m *Manager) { m.Subtitles = c }
}

// bright returns when there's something white in a part of the picture, as the
// first and last time it's seen, to a quarter of a second. The film made by
// testmedia.Clock never is.
func bright(t *testing.T, path string, part image.Rectangle) string {
	t.Helper()
	const rate = 4
	data := run(t, "ffmpeg", "-v", "error", "-i", path, "-an", "-sn", "-vf",
		fmt.Sprintf("fps=%d:start_time=0,crop=%d:%d:%d:%d,format=gray", rate, part.Dx(), part.Dy(), part.Min.X, part.Min.Y), "-f", "rawvideo", "-")
	size := part.Dx() * part.Dy()
	var spans []string
	from := -1
	for n := 0; n <= len(data)/size; n++ {
		lit := n < len(data)/size && slices.Max(data[n*size:(n+1)*size]) > 200
		switch {
		case lit && from < 0:
			from = n
		case !lit && from >= 0:
			spans = append(spans, fmt.Sprintf("%g-%g", float64(from)/rate, float64(n)/rate))
			from = -1
		}
	}
	return strings.Join(spans, " ")
}

// alike compares what bright returns. Pictures can come a few frames late, as
// ffmpeg reads films in the order that they're decoded.
func alike(got, want string) bool {
	numbers := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '-' })
	}
	a, b := numbers(got), numbers(want)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, _ := strconv.ParseFloat(a[i], 64)
		y, _ := strconv.ParseFloat(b[i], 64)
		if x < y || x > y+0.25 {
			return false
		}
	}
	return true
}

// Subtitles are looked for in the picture that comes out: they must be in the
// right place at the right time, and nowhere else.
func TestDrawnSubtitles(t *testing.T) {
	f := newFixture(t, withSubtitles(t))
	// If a name got into a filter, this one would break it.
	name := `it's [a] film:x=1,y;z\.mkv`
	if runtime.GOOS == "windows" {
		name = `it's [a] film,x=1;y.mkv` // as far as it allows
	}
	testmedia.Clock(t, filepath.Join(f.library, name), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac", "-ac", "2")
	const cues = "1\n00:00:02,000 --> 00:00:04,000\nMMMMMMMM\n\n2\n00:00:06,000 --> 00:00:08,000\nMMMMMMMM\n\n3\n00:00:09,000 --> 00:00:10,000\n{\\an8}MMMMMMMM\n"
	beside := strings.TrimSuffix(name, ".mkv") + ".en.srt"
	work := t.TempDir()
	box := image.Rect(80, 140, 240, 164)
	seconds := func(n ...int) (all []time.Duration) {
		for _, s := range n {
			all = append(all, time.Duration(s)*time.Second)
		}
		return all
	}
	for path, content := range map[string][]byte{
		filepath.Join(f.library, beside): []byte(cues), filepath.Join(work, "text.srt"): []byte(cues),
		filepath.Join(work, "box.sup"):  testmedia.PGS(image.Pt(320, 180), box, seconds(2, 4, 6, 8)...),
		filepath.Join(work, "tall.sup"): testmedia.PGS(image.Pt(640, 480), image.Rect(200, 400, 440, 460), seconds(2, 4, 6, 8)...),
	} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in := func(path string) string { return "file:" + filepath.Join(f.library, path) }
	for made, args := range map[string][]string{
		"text.mkv": {filepath.Join(work, "text.srt"), "-c:s", "ass"}, "pgs.mkv": {filepath.Join(work, "box.sup")},
		"tall.mkv":   {filepath.Join(work, "tall.sup")},
		"vobsub.mkv": {filepath.Join(work, "box.sup"), "-c:s", "dvdsub"}, "dvb.ts": {filepath.Join(work, "box.sup"), "-c:s", "dvbsub"},
	} {
		var input []string
		if made != "text.mkv" {
			input = []string{"-fix_sub_duration"} // or they'd last until the next
		}
		run(t, "ffmpeg", append(append(append(append([]string{"-v", "error", "-i", in(name)}, input...), "-i", args[0], "-map", "0", "-map", "1", "-c", "copy"), args[1:]...), in(made))...)
	}

	bottom, top := image.Rect(0, 120, 320, 180), image.Rect(0, 0, 320, 60)
	for _, tt := range []struct {
		file, beside string
		start        time.Duration
		quality      string
		bottom, top  string // when there's something white there, in the result
	}{
		{name, beside, 0, "", "2-4 6-8", "9-10"},
		{name, beside, 3 * time.Second, "", "0-1 3-5", "6-7"}, // in the middle of the first
		{name, beside, 6500 * time.Millisecond, "", "0-1.5", "2.5-3.5"},
		{"text.mkv", "", 3 * time.Second, "", "0-1 3-5", "6-7"},
		{"pgs.mkv", "", 0, "", "2-4 6-8", ""},
		{"pgs.mkv", "", 5 * time.Second, "", "1-3", ""},
		{"vobsub.mkv", "", 0, "", "2-4 6-8", ""},
		{"vobsub.mkv", "", 5 * time.Second, "", "1-3", ""},
		{"dvb.ts", "", 0, "", "2-4 6-8", ""},
		{"tall.mkv", "", 0, "", "2-4 6-8", ""}, // for a screen of another shape
	} {
		label := fmt.Sprintf("%s from %s", tt.file, tt.start)
		src, m := f.source(tt.file)
		var files []media.Subtitle
		if tt.beside != "" {
			files = []media.Subtitle{{ID: "s1", Codec: "subrip", Path: tt.beside, Language: "en"}}
		}
		track := media.Subtitles(src.Info, files)[0]
		d := playback.Decide(m, playback.Browser, playback.Preferences{Outputs: hls.Outputs, Subtitle: &track, Draw: true})
		if d.Drawn() == nil || d.Video.Copy {
			t.Fatalf("%s: %+v", label, d)
		}
		j := f.open(Request{Owner: Owner{ID: "me", Name: "Me"}, Source: src, Plan: d, Start: tt.start})
		path := save(t, all(t, j))
		if got := bright(t, path, bottom); !alike(got, tt.bottom) {
			t.Errorf("%s: at the bottom %q, want %q", label, got, tt.bottom)
		}
		if got := bright(t, path, top); !alike(got, tt.top) {
			t.Errorf("%s: at the top %q, want %q", label, got, tt.top)
		}
		// The rest is as it was, and so is the timing.
		if start, late := clock(t, path); !within(start-tt.start, 80*time.Millisecond) || !within(late, 80*time.Millisecond) {
			t.Errorf("%s: shows %s, and sound is %s late", label, start, late)
		}
	}
	if files, _ := os.ReadDir(f.library); len(files) != 7 {
		t.Errorf("the library has %d files", len(files))
	}
}

// Pictures are where they were made to be, whatever happens to the film.
func TestPlaceOfPictures(t *testing.T) {
	f := newFixture(t, nil)
	white := func(path string) image.Rectangle {
		t.Helper()
		v := look(t, path).Streams[0]
		data := run(t, "ffmpeg", "-v", "error", "-ss", "1", "-i", path, "-frames:v", "1", "-vf", "format=gray", "-f", "rawvideo", "-")
		var found image.Rectangle
		for i, b := range data {
			if b > 180 {
				found = found.Union(image.Rect(i%v.Width, i/v.Width, i%v.Width+1, i/v.Width+1))
			}
		}
		return found
	}
	sup := filepath.Join(t.TempDir(), "x.sup")
	for i, tt := range []struct {
		film, screen image.Point
		box          image.Rectangle
		quality      string
		want         image.Rectangle
	}{
		{image.Pt(1280, 720), image.Pt(1280, 720), image.Rect(400, 600, 880, 660), "", image.Rect(400, 600, 880, 660)},
		{image.Pt(1280, 720), image.Pt(1280, 720), image.Rect(400, 600, 880, 660), "360p", image.Rect(200, 300, 440, 330)},
		{image.Pt(1280, 720), image.Pt(1920, 1080), image.Rect(600, 900, 1320, 990), "", image.Rect(400, 600, 880, 660)},
		// Its black bars were cut off, and the subtitles still fit.
		{image.Pt(1280, 536), image.Pt(1280, 720), image.Rect(400, 600, 880, 660), "", image.Rect(462, 446, 820, 492)},
	} {
		if err := os.WriteFile(sup, testmedia.PGS(tt.screen, tt.box, 0, 2*time.Second), 0o600); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("%d.mkv", i)
		run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("color=0x404040:size=%dx%d:rate=24:duration=2", tt.film.X, tt.film.Y), "-i", sup,
			"-map", "0", "-map", "1", "-c:s", "copy", "-c:v", "libx264", "-preset", "ultrafast", filepath.Join(f.library, name))
		src, m := f.source(name)
		track := media.Subtitles(src.Info, nil)[0]
		quality, _ := playback.QualityNamed(tt.quality)
		d := playback.Decide(m, playback.Browser, playback.Preferences{Outputs: hls.Outputs, Subtitle: &track, Quality: quality})
		got := white(save(t, all(t, f.open(Request{Owner: Owner{ID: "me"}, Source: src, Plan: d}))))
		near := func(a, b int) bool { return a-b <= 6 && b-a <= 6 }
		if !near(got.Min.X, tt.want.Min.X) || !near(got.Min.Y, tt.want.Min.Y) || !near(got.Max.X, tt.want.Max.X) || !near(got.Max.Y, tt.want.Max.Y) {
			t.Errorf("%d: the box is at %v, want %v", i, got, tt.want)
		}
	}
}

func TestSubtitleChoiceIsPartOfAConversion(t *testing.T) {
	f := newFixture(t, withSubtitles(t))
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac", "-ac", "2")
	const cue = "1\n00:00:02,000 --> 00:00:04,000\nHi\n"
	for _, name := range []string{"a.srt", "a.fr.srt"} {
		if err := os.WriteFile(filepath.Join(f.library, name), []byte(cue), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	src, m := f.source("a.mkv")
	open := func(path string, draw bool, modified int64) *Job {
		t.Helper()
		track := &media.Subtitle{ID: "s" + path, Codec: "subrip", Path: path, ModTime: modified}
		if path == "" {
			track = nil
		}
		d := playback.Decide(m, playback.Browser, playback.Preferences{Outputs: hls.Outputs, Subtitle: track, Draw: draw})
		return f.open(Request{Owner: Owner{ID: "me", Jobs: 10}, Source: src, Plan: d})
	}
	f.MaxJobs = 10
	drawn := open("a.srt", true, 1)
	if open("a.srt", true, 1) != drawn {
		t.Error("the same isn't shared")
	}
	if open("a.fr.srt", true, 1) == drawn || open("a.srt", true, 2) == drawn {
		t.Error("other subtitles get the same film")
	}
	beside := open("a.srt", false, 1)
	if beside == drawn || open("a.fr.srt", false, 1) != beside || open("", false, 0) != beside {
		t.Error("what's shown beside a film makes a difference to it")
	}

	if err := os.WriteFile(filepath.Join(f.library, "a.srt"), []byte("nothing"), 0o600); err != nil {
		t.Fatal(err)
	}
	track := media.Subtitle{Codec: "subrip", Path: "a.srt", ModTime: 3}
	d := playback.Decide(m, playback.Browser, playback.Preferences{Outputs: hls.Outputs, Subtitle: &track, Draw: true})
	_, err := f.Open(t.Context(), Request{Owner: Owner{ID: "me", Jobs: 10}, Source: src, Plan: d})
	if _, ok := errors.AsType[*FailedError](err); !ok || !errors.Is(err, subtitle.ErrNothing) {
		t.Errorf("with nothing to draw: %v", err)
	}
}

func TestDrawingIsTried(t *testing.T) {
	f := newFixture(t, nil)
	if err := f.tryDraw(t.Context()); err != nil {
		t.Error(err) // CI has to have what's needed
	}
	if runtime.GOOS == "windows" {
		t.Skip("ffmpeg is a shell script here")
	}
	broken := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\necho \"No such filter: 'ass'\" >&2; exit 1"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.FFmpeg = broken
	if err := f.tryDraw(t.Context()); err == nil || !strings.Contains(err.Error(), "No such filter") {
		t.Errorf("without libass: %v", err)
	}
	blank := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(blank, []byte("#!/bin/sh\nhead -c 57600 /dev/zero"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.FFmpeg = blank
	if err := f.tryDraw(t.Context()); err == nil {
		t.Error("without a font, all seems well")
	}
}

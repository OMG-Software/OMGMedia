package probe

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func TestProbe(t *testing.T) {
	dir := testmedia.Dir(t) // shared, since making it is the slow part
	t.Run("samples", func(t *testing.T) { testSamples(t, dir) })
	t.Run("awkward names", func(t *testing.T) { testAwkwardNames(t, dir) })
}

func testSamples(t *testing.T, dir string) {
	infos := map[string]*media.Info{}
	for _, s := range testmedia.Samples {
		info, err := Prober{"ffprobe"}.Probe(t.Context(), filepath.Join(dir, s.Name), media.KindOf(s.Name))
		refuse := s.Broken || s.Name == "disguised-playlist.avi"
		if _, unreadable := errors.AsType[*UnreadableError](err); unreadable != refuse {
			t.Errorf("%s: got %v, want refused = %v", s.Name, err, refuse)
			continue
		}
		if err != nil {
			if !refuse {
				t.Errorf("%s: %v", s.Name, err)
			}
			continue
		}
		infos[s.Name] = info
		if len(info.Streams) != len(s.Streams) {
			t.Errorf("%s: %d streams, want %d", s.Name, len(info.Streams), len(s.Streams))
		}
	}
	if t.Failed() {
		return
	}

	check := func(name string, ok bool, got any) {
		t.Helper()
		if !ok {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	mp4 := infos["h264-aac.mp4"]
	v, a := mp4.Streams[0], mp4.Streams[1]
	check("basics", mp4.Duration.Round(100*time.Millisecond) == 2*time.Second && v.Width == 320 && v.Height == 180 &&
		v.FrameRate == 24 && v.BitDepth == 8 && v.HDR == "" && v.Rotation == 0 && a.Channels == 2 && a.SampleRate == 48000, mp4)
	hdr := infos["hevc-hdr10-aac.mp4"].Streams[0]
	check("HDR", hdr.HDR == media.HDR10 && hdr.BitDepth == 10, hdr)
	check("surround", infos["h264-ac3.mkv"].Streams[1].Channels == 6, infos["h264-ac3.mkv"].Streams[1])
	// ffmpeg's -display_rotation 90 is anticlockwise.
	check("rotation", infos["rotated.mp4"].Streams[0].Rotation == 270, infos["rotated.mp4"].Streams[0])
	subs := infos["subs-text.mkv"].Streams
	check("subtitles", subs[2].Language == "eng" && subs[3].Forced && subs[4].HearingImpaired, subs)
	for _, name := range []string{"tone.flac", "tone.mp3"} {
		info := infos[name]
		_, cover := info.CoverStream()
		check(name, cover && !info.Has(media.VideoStream) && info.Tags["artist"] == "Björk Example" && info.Tags["track"] == "1/2", info)
	}
	turned := infos["photo-turned.jpg"]
	check("EXIF", turned.Orientation == 6 && turned.Taken.Equal(time.Date(2024, 7, 14, 18, 30, 5, 0, time.UTC)), turned)
	check("no EXIF", infos["photo.jpg"].Orientation == 0 && infos["photo.jpg"].Taken.IsZero(), infos["photo.jpg"])
}

func testAwkwardNames(t *testing.T, dir string) {
	song := "a: 'b' \"c\" #1?.mp3"
	if runtime.GOOS == "windows" {
		song = "a 'b' #1.mp3" // as far as it allows
	}
	for from, to := range map[string]string{
		"photo.jpg":    "-img%03d.jpg",
		"tone.mp3":     song,
		"h264-aac.mp4": "bad\xffutf8.mp4",
	} {
		path := filepath.Join(dir, to)
		if err := os.Rename(filepath.Join(dir, from), path); err != nil {
			t.Fatal(err)
		}
		if _, err := (Prober{"ffprobe"}).Probe(t.Context(), path, media.KindOf(to)); err != nil {
			t.Errorf("%q: %v", to, err)
		}
	}
}

func TestProbeProblemsThatAreNotTheFile(t *testing.T) {
	_, err := Prober{"omgmedia-no-such-program"}.Probe(t.Context(), "/x.mp4", media.Video)
	if _, unreadable := errors.AsType[*UnreadableError](err); err == nil || unreadable {
		t.Errorf("got %v, which would mark the file as broken", err)
	}
}

func TestParseOddValues(t *testing.T) {
	info, err := parse([]byte(`{"format":{"duration":"N/A","bit_rate":"-5","tags":{"TITLE":" x ","Artist":""}},
		"streams":[{"codec_type":"video","avg_frame_rate":"0/0","level":-99},{"codec_type":"attachment"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if info.Duration != 0 || info.BitRate != 0 || len(info.Streams) != 1 || info.Streams[0].FrameRate != 0 ||
		info.Streams[0].Level != 0 || info.Tags["title"] != "x" || len(info.Tags) != 1 {
		t.Errorf("got %+v", info)
	}
	for _, d := range []string{"NaN", "Inf", "-1", "1e300"} {
		if got := duration(d); got != 0 {
			t.Errorf("duration(%s) = %s", d, got)
		}
	}
}

func FuzzEXIF(f *testing.F) {
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x10Exif\x00\x00II*\x00\x08\x00\x00\x00"))
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x24Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x87\x69\x00\x04\x00\x00\x00\x01\x00\x00\x00\x08\x00\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if o, _ := parseEXIF(findEXIF(bytes.NewReader(data))); o < 0 || o > 8 {
			t.Errorf("orientation %d", o)
		}
		parseEXIF(data)
	})
}

func TestTitle(t *testing.T) {
	for _, tt := range []struct {
		tags map[string]string
		want string
	}{
		{map[string]string{"title": "A", "name": "B", "handler_name": "C"}, "A"},
		{map[string]string{"name": "B", "handler_name": "SoundHandler"}, "B"},
		{map[string]string{"handler_name": "Deutsch"}, "Deutsch"},
		{map[string]string{"handler_name": "SoundHandler"}, ""}, {map[string]string{"handler_name": "Core Media Audio"}, ""},
		{map[string]string{"handler_name": "ISO Media file produced by Google Inc."}, ""}, {map[string]string{"handler_name": "\x00"}, ""}, {nil, ""},
	} {
		if got := title(tt.tags); got != tt.want {
			t.Errorf("%v: got %q, want %q", tt.tags, got, tt.want)
		}
	}
}

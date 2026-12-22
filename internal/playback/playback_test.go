package playback

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// modern is what a browser with good hardware support reports.
var modern = Capabilities{
	Containers: []ContainerSupport{
		{Name: media.MP4, Video: []string{"h264", "hevc", "av1"}, Audio: []string{"aac", "ac3", "eac3"}},
		{Name: media.WebM, Video: []string{"vp9", "av1"}, Audio: []string{"opus"}},
		{Name: media.Matroska, Video: []string{"h264", "hevc"}, Audio: []string{"aac", "ac3", "eac3"}},
		{Name: media.Ogg, Audio: []string{"opus"}},
	},
	Audio: map[string]AudioLimits{"ac3": {Channels: 2}},
	HDR:   []string{media.HDR10},
}

func TestDecideOnSamples(t *testing.T) {
	// What each profile says about each sample: "" to play it directly, or
	// part of every reason, separated by semicolons.
	want := map[string][2]string{ // Browser, modern
		"h264-aac.mp4":           {"", ""},
		"h264-ac3.mkv":           {"MKV files; Dolby Digital sound", "6 sound channels"},
		"h264-dts.mkv":           {"MKV files; DTS sound", "DTS sound"},
		"hevc-eac3.mkv":          {"MKV files; HEVC video; Dolby Digital Plus sound", ""},
		"hevc-hdr10-aac.mp4":     {"HEVC video", ""},
		"av1-opus.webm":          {"AV1 video", ""},
		"mpeg2-ac3.ts":           {"MPEGTS files; MPEG-2 video; Dolby Digital sound", "MPEGTS files; MPEG-2 video"},
		"mpeg4-mp3.avi":          {"AVI files; MPEG4 video", "AVI files; MPEG4 video; MP3 sound"},
		"tone.flac":              {"", "FLAC files; FLAC sound"},
		"tone.mp3":               {"", "MP3 files; MP3 sound"},
		"tone.m4a":               {"", ""},
		"tone.opus":              {"OGG files", ""},
		"photo.jpg":              {"", "JPEG pictures"},
		"photo-turned.jpg":       {"", "JPEG pictures"},
		"photo.png":              {"", "PNG pictures"},
		"subs-text.mkv":          {"MKV files", ""},
		"subs-pgs.mkv":           {"MKV files", ""},
		"subs-vobsub.mkv":        {"MKV files", ""},
		"rotated.mp4":            {"", ""},
		"vfr.mp4":                {"", ""},
		"truncated.mkv":          {"MKV files; DTS sound", "DTS sound"},
		"disguised-playlist.avi": {}, // never gets this far
	}
	dir := testmedia.Dir(t)
	for _, s := range testmedia.Samples {
		if s.Broken || s.Name == "disguised-playlist.avi" {
			continue
		}
		expected, ok := want[s.Name]
		if !ok {
			t.Errorf("%s: no expectation", s.Name)
			continue
		}
		kind := media.KindOf(s.Name)
		info, err := probe.Prober{Program: "ffprobe"}.Probe(t.Context(), filepath.Join(dir, s.Name), kind)
		if err != nil {
			t.Fatal(err)
		}
		m := Media{Kind: kind, Container: media.Container(s.Name, info), Info: info}
		for i, caps := range []Capabilities{Browser, modern} {
			d := Decide(m, caps)
			if expected[i] == "" {
				if d.Method != Direct || len(d.Reasons) != 0 {
					t.Errorf("%s, profile %d: got %+v, want direct play", s.Name, i, d)
				}
				continue
			}
			parts := strings.Split(expected[i], "; ")
			matches := d.Method == None && len(d.Reasons) == len(parts)
			for j := 0; matches && j < len(parts); j++ {
				matches = strings.HasPrefix(d.Reasons[j], parts[j])
			}
			if !matches {
				t.Errorf("%s, profile %d: got %+v, want %s", s.Name, i, d, expected[i])
			}
		}
	}
}

func TestLimits(t *testing.T) {
	video := func(change func(*media.Stream)) Media {
		v := media.Stream{Type: media.VideoStream, Codec: "h264", Width: 1920, Height: 1080, BitDepth: 8, FrameRate: 24, Level: 40}
		change(&v)
		return Media{Kind: media.Video, Container: media.MP4, Info: &media.Info{Streams: []media.Stream{v}}}
	}
	caps := Browser
	caps.Video = map[string]VideoLimits{"h264": {Width: 1920, Height: 1080, BitDepth: 8, FrameRate: 30, Level: 41}}
	for want, change := range map[string]func(*media.Stream){
		"":                         func(v *media.Stream) { v.Width, v.Height = v.Height, v.Width },
		"too large (3840×2160":     func(v *media.Stream) { v.Width, v.Height = 3840, 2160 },
		"10-bit H.264":             func(v *media.Stream) { v.BitDepth = 10 },
		"59.94 frames a second is": func(v *media.Stream) { v.FrameRate = 59.94 },
		"level 51":                 func(v *media.Stream) { v.Level = 51 },
		"HDR":                      func(v *media.Stream) { v.HDR = media.HLG },
	} {
		got := strings.Join(Decide(video(change), caps).Reasons, "; ")
		if !strings.Contains(got, want) || (want == "") != (got == "") {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDefaultTrackDecides(t *testing.T) {
	info := &media.Info{Streams: []media.Stream{
		{Type: media.VideoStream, Codec: "mjpeg", Cover: true},
		{Type: media.VideoStream, Codec: "h264"},
		{Type: media.AudioStream, Codec: "dts"},
		{Type: media.AudioStream, Codec: "aac", Default: true},
	}}
	if d := Decide(Media{media.Video, media.MP4, info}, Browser); d.Method != Direct {
		t.Errorf("got %+v", d)
	}
}

func TestAny(t *testing.T) {
	film := Media{media.Video, "avi", &media.Info{Streams: []media.Stream{
		{Type: media.VideoStream, Codec: "mpeg4"}, {Type: media.AudioStream, Codec: "dts", Channels: 6},
	}}}
	for name, tt := range map[string]struct {
		m    Media
		caps Capabilities
		want Method
	}{
		"everything":      {film, Capabilities{Containers: []ContainerSupport{{Any, []string{Any}, []string{Any}}}}, Direct},
		"one container":   {film, Capabilities{Containers: []ContainerSupport{{"avi", []string{Any}, []string{Any}}}}, Direct},
		"another":         {film, Capabilities{Containers: []ContainerSupport{{"mp4", []string{Any}, []string{Any}}}}, None},
		"not the sound":   {film, Capabilities{Containers: []ContainerSupport{{"avi", []string{Any}, []string{"mp3"}}}}, None},
		"up to a limit":   {film, Capabilities{Containers: []ContainerSupport{{Any, []string{Any}, []string{Any}}}, Audio: map[string]AudioLimits{"dts": {2}}}, None},
		"any picture":     {Media{media.Photo, "tiff", &media.Info{}}, Capabilities{Photos: []string{Any}}, Direct},
		"not any picture": {Media{media.Photo, "tiff", &media.Info{}}, Capabilities{Photos: []string{"jpeg"}}, None},
	} {
		if d := Decide(tt.m, tt.caps); d.Method != tt.want {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

package playback

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// modern is what a browser with good hardware support reports. It plays more
// from files than from streams, as they do.
var modern = Capabilities{
	Containers: []ContainerSupport{
		{Name: media.MP4, Video: []string{"h264", "hevc", "av1"}, Audio: []string{"aac", "ac3", "eac3"}},
		{Name: media.WebM, Video: []string{"vp9", "av1"}, Audio: []string{"opus"}},
		{Name: media.Matroska, Video: []string{"h264", "hevc"}, Audio: []string{"aac", "ac3", "eac3"}},
		{Name: media.Ogg, Audio: []string{"opus"}},
		{Name: media.HLS, Video: []string{"h264", "hevc"}, Audio: []string{"aac", "ac3"}},
	},
	Audio: map[string]AudioLimits{"ac3": {Channels: 2}},
	HDR:   []string{media.HDR10},
}

// TV is what a device gets that says little about itself. The real list is in
// internal/device.
var TV = Capabilities{
	Containers: []ContainerSupport{
		{Name: media.MP4, Video: []string{"h264", "mpeg4"}, Audio: []string{"aac", "mp3", "ac3"}},
		{Name: media.MPEGTS, Video: []string{"h264", "mpeg2video"}, Audio: []string{"aac", "ac3", "mp3", "mp2"}},
		{Name: media.Matroska, Video: []string{"h264"}, Audio: []string{"aac", "ac3", "mp3"}},
		{Name: "mpeg", Video: []string{"mpeg2video", "mpeg1video"}, Audio: []string{"mp2", "ac3", "mp3"}},
		{Name: "avi", Video: []string{"mpeg4", "h264"}, Audio: []string{"mp3", "ac3"}},
		{Name: media.MP3, Audio: []string{"mp3"}},
		{Name: media.ADTS, Audio: []string{"aac"}},
		{Name: "wav", Audio: []string{"pcm_s16le"}},
		{Name: "flac", Audio: []string{"flac"}},
	},
	Video:  map[string]VideoLimits{"h264": {Width: 1920, Height: 1080, BitDepth: 8, Level: 42}},
	Photos: []string{"jpeg"},

	Subtitles: TextMaybe,
}

var profiles = []struct {
	name  string
	caps  Capabilities
	prefs Preferences
}{
	{"Browser", Browser, Preferences{Outputs: []string{media.HLS}}},
	{"modern", modern, Preferences{Outputs: []string{media.HLS}}},
	{"TV", TV, Preferences{Outputs: []string{media.MPEGTS, media.Matroska, media.MP4, media.MP3, media.ADTS}}},
}

// summary puts a decision in short. A codec with a * is what a track is
// converted to.
func summary(d Decision) string {
	parts := []string{string(d.Method)}
	if d.Container != "" {
		parts = append(parts, d.Container)
	}
	for _, t := range []*Track{d.Video, d.Audio} {
		switch {
		case t == nil:
		case t.Copy:
			parts = append(parts, t.Codec)
		default:
			parts = append(parts, t.Codec+"*")
		}
	}
	return strings.Join(parts, " ")
}

func TestDecideOnSamples(t *testing.T) {
	// For each profile, what's done with each sample and then the start of
	// every reason.
	want := map[string][3]string{
		"h264-aac.mp4": {"direct", "direct", "direct"},
		"h264-ac3.mkv": {"transcode hls h264 aac*: MKV files; Dolby Digital sound", "transcode hls h264 aac*: 6 sound channels", "direct"},
		"h264-dts.mkv": {"transcode hls h264 aac*: MKV files; DTS sound", "transcode hls h264 aac*: DTS sound", "transcode mpegts h264 aac*: DTS sound"},
		"hevc-eac3.mkv": {"transcode hls h264* aac*: MKV files; HEVC video; Dolby Digital Plus sound", "direct",
			"transcode mpegts h264* ac3*: HEVC video; Dolby Digital Plus sound"},
		"hevc-hdr10-aac.mp4": {"transcode hls h264* aac: HEVC video", "direct", "transcode mpegts h264* aac: HEVC video"},
		"av1-opus.webm": {"transcode hls h264* aac*: AV1 video; Opus sound only plays from", "direct",
			"transcode mpegts h264* aac*: WEBM files; AV1 video; Opus sound"},
		"mpeg2-ac3.ts":  {"transcode hls h264* aac*: MPEGTS files; MPEG-2 video; Dolby Digital sound", "transcode hls h264* ac3: MPEGTS files; MPEG-2 video", "direct"},
		"mpeg4-mp3.avi": {"transcode hls h264* aac*: AVI files; MPEG4 video; MP3 sound only plays from", "transcode hls h264* aac*: AVI files; MPEG4 video; MP3 sound isn't", "direct"},
		"sounds.mp4":    {"direct", "direct", "direct"},
		"tone.flac":     {"direct", "transcode hls aac*: FLAC files; FLAC sound", "direct"},
		"tone.mp3":      {"direct", "transcode hls aac*: MP3 files; MP3 sound", "direct"},
		"tone.m4a":      {"direct", "direct", "direct"},
		"tone.opus":     {"transcode hls aac*: OGG files; Opus sound only plays from", "direct", "transcode mp3 mp3*: OGG files; Opus sound"},

		"photo.jpg":        {"direct", "none: JPEG pictures", "direct"},
		"photo-turned.jpg": {"direct", "none: JPEG pictures", "direct"},
		"photo.png":        {"direct", "none: PNG pictures", "none: PNG pictures"},
		"subs-text.mkv":    {"remux hls h264 aac: MKV files", "direct", "direct"},
		"subs-pgs.mkv":     {"remux hls h264 aac: MKV files", "direct", "direct"},
		"subs-vobsub.mkv":  {"remux hls h264 aac: MKV files", "direct", "direct"},
		"subs-dvb.ts":      {"remux hls h264 aac: MPEGTS files", "remux hls h264 aac: MPEGTS files", "direct"},
		"rotated.mp4":      {"direct", "direct", "direct"},
		"vfr.mp4":          {"direct", "direct", "direct"},
		"truncated.mkv":    {"transcode hls h264 aac*: MKV files; DTS sound", "transcode hls h264 aac*: DTS sound", "transcode mpegts h264 aac*: DTS sound"},
	}
	dir := testmedia.Dir(t)
	for _, s := range testmedia.Samples {
		if s.Broken || s.Name == "disguised-playlist.avi" { // which never gets this far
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
		for i, p := range profiles {
			d := Decide(m, p.caps, p.prefs)
			how, reasons, _ := strings.Cut(expected[i], ": ")
			var parts []string
			if reasons != "" {
				parts = strings.Split(reasons, "; ")
			}
			matches := summary(d) == how && len(d.Reasons) == len(parts)
			for j := 0; matches && j < len(parts); j++ {
				matches = strings.HasPrefix(d.Reasons[j], parts[j])
			}
			if !matches {
				t.Errorf("%s, %s: got %s because %q, want %s", s.Name, p.name, summary(d), d.Reasons, expected[i])
			}
			// Without anywhere to convert to, the reasons are all there is.
			if off := Decide(m, p.caps, Preferences{}); (off.Method == Direct) != (d.Method == Direct) || (off.Method != Direct && off.Method != None) {
				t.Errorf("%s, %s: %s with converting turned off", s.Name, p.name, off.Method)
			}
		}
	}
}

func film(video, audio media.Stream) Media {
	video.Type, audio.Type, audio.Index = media.VideoStream, media.AudioStream, 1
	info := &media.Info{Format: "matroska,webm", Streams: []media.Stream{video}}
	if audio.Codec != "" {
		info.Streams = append(info.Streams, audio)
	}
	return Media{Kind: media.Video, Container: media.Matroska, Info: info}
}

// Every codec that can be sent as it is must be, whatever else is wrong.
func TestNeverConvertsWhatPlays(t *testing.T) {
	for output, can := range holds {
		if len(can.Video) == 0 {
			continue
		}
		everything := Capabilities{Containers: []ContainerSupport{can}}
		everything.Containers[0].Name = output
		prefs := Preferences{Outputs: []string{output}}
		for _, v := range can.Video {
			for _, a := range can.Audio {
				m := film(media.Stream{Codec: v, Width: 3840, Height: 2160}, media.Stream{Codec: a, Channels: 6})
				m.Container = "asf"
				if d := Decide(m, everything, prefs); d.Method != Remux || !d.Video.Copy || !d.Audio.Copy {
					t.Errorf("%s and %s in %s: %s", v, a, output, summary(d))
				}
				m.Info.Streams[1].Codec = "wmav2"
				if d := Decide(m, everything, prefs); d.Method != Transcode || !d.Video.Copy || d.Audio.Copy {
					t.Errorf("%s and wmav2 in %s: %s", v, output, summary(d))
				}
				m.Info.Streams[1].Codec, m.Info.Streams[0].Codec = a, "wmv3"
				if d := Decide(m, everything, prefs); d.Method != Transcode || d.Video.Copy || !d.Audio.Copy {
					t.Errorf("wmv3 and %s in %s: %s", a, output, summary(d))
				}
			}
		}
	}
}

func TestPrefersTheOutputThatLosesLeast(t *testing.T) {
	caps := Capabilities{Containers: []ContainerSupport{
		{Name: media.MPEGTS, Video: []string{"h264"}, Audio: []string{"aac"}},
		{Name: media.Matroska, Video: []string{"h264", "hevc"}, Audio: []string{"aac", "flac"}},
	}}
	outputs := Preferences{Outputs: []string{media.MPEGTS, media.Matroska}}
	for _, tt := range []struct{ video, audio, want string }{
		{"h264", "aac", "remux mpegts h264 aac"},
		{"hevc", "aac", "remux mkv hevc aac"},
		{"h264", "flac", "remux mkv h264 flac"},
		{"h264", "dts", "transcode mpegts h264 aac*"},
		{"vc1", "flac", "transcode mkv h264* flac"},
	} {
		m := film(media.Stream{Codec: tt.video, Width: 640, Height: 360}, media.Stream{Codec: tt.audio, Channels: 2})
		m.Container = "asf"
		if got := summary(Decide(m, caps, outputs)); got != tt.want {
			t.Errorf("%s and %s: %s, want %s", tt.video, tt.audio, got, tt.want)
		}
	}
	// It can't be made into something that the device doesn't list.
	m := film(media.Stream{Codec: "hevc", Width: 640, Height: 360}, media.Stream{Codec: "aac"})
	if d := Decide(m, Capabilities{Containers: []ContainerSupport{{Name: "avi", Video: []string{"mpeg4"}}}}, outputs); d.Method != None || len(d.Reasons) == 0 {
		t.Errorf("got %+v", d)
	}
}

func TestConvertedPicture(t *testing.T) {
	limited := Capabilities{Containers: Browser.Containers, Video: map[string]VideoLimits{"h264": {Width: 1280, Height: 720, FrameRate: 30}}}
	named := func(name string) Quality { q, _ := QualityNamed(name); return q }
	for name, tt := range map[string]struct {
		in      media.Stream
		caps    Capabilities
		quality Quality
		want    Track
		reason  string // the last
	}{
		"4K":                 {media.Stream{Codec: "hevc", Width: 3840, Height: 2160}, Browser, Quality{}, Track{Width: 1920, Height: 1080, BitRate: 10_000_000}, "HEVC video"},
		"wide":               {media.Stream{Codec: "hevc", Width: 3840, Height: 1606}, Browser, Quality{}, Track{Width: 1920, Height: 804, BitRate: 10_000_000}, "HEVC video"},
		"small stays small":  {media.Stream{Codec: "mpeg2video", Width: 720, Height: 576}, Browser, Quality{}, Track{Width: 720, Height: 576, BitRate: 5_000_000}, "MPEG-2"},
		"odd":                {media.Stream{Codec: "mpeg4", Width: 353, Height: 201}, Browser, Quality{}, Track{Width: 354, Height: 202, BitRate: 800_000}, "MPEG4"},
		"tiny":               {media.Stream{Codec: "mpeg4", Width: 1, Height: 1}, Browser, Quality{}, Track{Width: 2, Height: 2, BitRate: 800_000}, "MPEG4"},
		"limits":             {media.Stream{Codec: "hevc", Width: 1920, Height: 1080, FrameRate: 59.94}, limited, Quality{}, Track{Width: 1280, Height: 720, FrameRate: 29.97, BitRate: 5_000_000}, "HEVC"},
		"portrait":           {media.Stream{Codec: "hevc", Width: 2160, Height: 3840}, limited, Quality{}, Track{Width: 720, Height: 1280, BitRate: 5_000_000}, "HEVC"},
		"very fast":          {media.Stream{Codec: "hevc", Width: 1920, Height: 1080, FrameRate: 240}, Browser, Quality{}, Track{Width: 1920, Height: 1080, FrameRate: 60, BitRate: 10_000_000}, "HEVC"},
		"turned":             {media.Stream{Codec: "h264", Width: 1920, Height: 1080, Rotation: 90}, Browser, Quality{}, Track{Width: 1080, Height: 1920, BitRate: 10_000_000}, "the picture has to be turned"},
		"HDR":                {media.Stream{Codec: "hevc", Width: 1920, Height: 1080, HDR: media.HDR10, BitDepth: 10}, Browser, Quality{}, Track{Width: 1920, Height: 1080, ToneMap: true, BitRate: 10_000_000}, "HEVC"},
		"HDR in H.264":       {media.Stream{Codec: "h264", Width: 1920, Height: 1080, HDR: media.HLG}, Browser, Quality{}, Track{Width: 1920, Height: 1080, ToneMap: true, BitRate: 10_000_000}, "HDR"},
		"10-bit":             {media.Stream{Codec: "h264", Width: 1920, Height: 1080, BitDepth: 10}, Browser, Quality{}, Track{Width: 1920, Height: 1080, BitRate: 10_000_000}, "10-bit"},
		"less than there is": {media.Stream{Codec: "h264", Width: 1920, Height: 1080}, Browser, named("480p"), Track{Width: 854, Height: 480, BitRate: 2_000_000}, "you chose at most 480p"},
		"too many bits":      {media.Stream{Codec: "h264", Width: 1280, Height: 720, BitRate: 20_000_000}, Browser, named("720p"), Track{Width: 1280, Height: 720, BitRate: 5_000_000}, "you chose at most 720p"},
	} {
		m := film(tt.in, media.Stream{})
		d := Decide(m, tt.caps, Preferences{Outputs: []string{media.HLS}, Quality: tt.quality})
		if d.Video == nil {
			t.Errorf("%s: %+v", name, d)
			continue
		}
		tt.want.Codec = "h264"
		if *d.Video != tt.want || !strings.HasPrefix(d.Reasons[len(d.Reasons)-1], tt.reason) {
			t.Errorf("%s: %+v because %q", name, *d.Video, d.Reasons)
		}
	}
	// A limit that the film meets changes nothing.
	m := film(media.Stream{Codec: "h264", Width: 1280, Height: 720, BitRate: 4_000_000}, media.Stream{})
	m.Container = media.MP4
	if d := Decide(m, Browser, Preferences{Quality: named("720p")}); d.Method != Direct {
		t.Errorf("got %+v", d)
	}
	if _, ok := QualityNamed("9000p"); ok {
		t.Error("there's no such quality")
	}
}

func TestConvertedSound(t *testing.T) {
	surround := Capabilities{Containers: []ContainerSupport{{Name: media.HLS, Video: []string{"h264"}, Audio: []string{"aac", "ac3"}}}}
	few := surround
	few.Audio = map[string]AudioLimits{"ac3": {Channels: 2}}
	for name, tt := range map[string]struct {
		in   media.Stream
		caps Capabilities
		want Track
	}{
		"to stereo":     {media.Stream{Codec: "dts", Channels: 6, SampleRate: 48000}, Browser, Track{Codec: "aac", Channels: 2, BitRate: 192_000}},
		"mono":          {media.Stream{Codec: "dts", Channels: 1, SampleRate: 48000}, Browser, Track{Codec: "aac", Channels: 1, BitRate: 192_000}},
		"surround":      {media.Stream{Codec: "truehd", Channels: 8, SampleRate: 96000}, surround, Track{Codec: "ac3", Channels: 6, BitRate: 640_000, SampleRate: 48000}},
		"no surround":   {media.Stream{Codec: "dts", Channels: 6, SampleRate: 48000}, few, Track{Codec: "aac", Channels: 2, BitRate: 192_000}},
		"too many bits": {media.Stream{Codec: "flac", Channels: 2, SampleRate: 192000}, Browser, Track{Codec: "aac", Channels: 2, BitRate: 192_000, SampleRate: 48000}},
	} {
		d := Decide(film(media.Stream{Codec: "h264", Width: 640, Height: 360}, tt.in), tt.caps, Preferences{Outputs: []string{media.HLS}})
		tt.want.Index = 1
		if d.Audio == nil || *d.Audio != tt.want || !d.Video.Copy {
			t.Errorf("%s: %+v", name, d.Audio)
		}
	}
}

func TestAfterTheOriginalFailed(t *testing.T) {
	prefs := Preferences{Outputs: []string{media.MPEGTS}, Failed: true}
	for _, tt := range []struct {
		video media.Stream
		audio string
		want  string
	}{
		{media.Stream{Codec: "h264", Width: 1920, Height: 1080, BitDepth: 8}, "aac", "remux mpegts h264 aac"},
		{media.Stream{Codec: "h264", Width: 3840, Height: 2160, BitDepth: 8}, "ac3", "transcode mpegts h264* ac3"},
		{media.Stream{Codec: "h264", Width: 1920, Height: 1080, BitDepth: 10}, "dts", "transcode mpegts h264* aac*"},
		{media.Stream{Codec: "hevc", Width: 1920, Height: 1080}, "eac3", "transcode mpegts h264* aac*"},
	} {
		d := Decide(film(tt.video, media.Stream{Codec: tt.audio, Channels: 2, SampleRate: 48000}), everything, prefs)
		if summary(d) != tt.want || d.Reasons[0] != "the original didn't play" {
			t.Errorf("%s and %s: %s because %q", tt.video.Codec, tt.audio, summary(d), d.Reasons)
		}
	}
}

var everything = Capabilities{Containers: []ContainerSupport{{Any, []string{Any}, []string{Any}}}, HDR: []string{media.HDR10}}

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
		got := strings.Join(Decide(video(change), caps, Preferences{}).Reasons, "; ")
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
	if d := Decide(Media{Kind: media.Video, Container: media.MP4, Info: info}, Browser, Preferences{}); d.Method != Direct {
		t.Errorf("got %+v", d)
	}
}

func TestAny(t *testing.T) {
	film := Media{Kind: media.Video, Container: "avi", Info: &media.Info{Streams: []media.Stream{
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
		"any picture":     {Media{Kind: media.Photo, Container: "tiff", Info: &media.Info{}}, Capabilities{Photos: []string{Any}}, Direct},
		"not any picture": {Media{Kind: media.Photo, Container: "tiff", Info: &media.Info{}}, Capabilities{Photos: []string{"jpeg"}}, None},
	} {
		if d := Decide(tt.m, tt.caps, Preferences{}); d.Method != tt.want {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

func TestReasonsAreGivenOnce(t *testing.T) {
	info := &media.Info{Streams: []media.Stream{
		{Index: 0, Type: media.VideoStream, Codec: "h264", Width: 640, Height: 480}, {Index: 1, Type: media.AudioStream, Codec: "dts", Channels: 6},
	}}
	// It might play DTS, as far as anyone knows, but not from here.
	caps := Capabilities{Containers: []ContainerSupport{
		{Name: media.Matroska, Video: []string{Any}, Audio: []string{"aac"}}, {Name: "wav", Audio: []string{Any}},
	}}
	d := Decide(Media{Kind: media.Video, Container: media.Matroska, Info: info}, caps, Preferences{Outputs: []string{media.MPEGTS, media.Matroska}})
	if d.Method != Transcode || !d.Video.Copy || d.Audio.Copy || strings.Join(d.Reasons, "; ") != "DTS sound isn't supported in MKV files" {
		t.Errorf("got %+v", d)
	}
}

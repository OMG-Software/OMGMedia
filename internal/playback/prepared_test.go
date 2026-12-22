package playback

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func TestCopiesOfSamples(t *testing.T) {
	const none = "none"
	want := map[string]string{
		"h264-aac.mp4": none, "sounds.mp4": none, "rotated.mp4": none, "vfr.mp4": none,
		"tone.flac": none, "tone.mp3": none, "tone.m4a": none, "tone.opus": none,
		"photo.jpg": none, "photo-turned.jpg": none, "photo.png": none,
		// A picture that's fine is kept.
		"h264-ac3.mkv": "transcode mp4 h264 aac*", "h264-dts.mkv": "transcode mp4 h264 aac*", "truncated.mkv": "transcode mp4 h264 aac*",
		"subs-text.mkv": "remux mp4 h264 aac", "subs-pgs.mkv": "remux mp4 h264 aac", "subs-vobsub.mkv": "remux mp4 h264 aac", "subs-dvb.ts": "remux mp4 h264 aac",
		"hevc-eac3.mkv": "transcode mp4 h264* aac*", "hevc-hdr10-aac.mp4": "transcode mp4 h264* aac", "av1-opus.webm": "transcode mp4 h264* aac*",
		"mpeg2-ac3.ts": "transcode mp4 h264* aac*", "mpeg4-mp3.avi": "transcode mp4 h264* aac*",
	}
	dir := testmedia.Dir(t)
	for _, s := range testmedia.Samples {
		if s.Broken || s.Name == "disguised-playlist.avi" {
			continue
		}
		kind := media.KindOf(s.Name)
		info, err := probe.Prober{Program: "ffprobe"}.Probe(t.Context(), filepath.Join(dir, s.Name), kind)
		if err != nil {
			t.Fatal(err)
		}
		m := Media{Kind: kind, Container: media.Container(s.Name, info), Info: info}
		plan, needed := ForCopy(m)
		got := none
		if needed {
			got = summary(plan)
		}
		if got != want[s.Name] {
			t.Errorf("%s: %s, want %s", s.Name, got, want[s.Name])
		}
		if !needed {
			continue
		}
		// What browsers and TVs in general do with it, once it's there.
		m.Copy = expected(m, plan)
		if _, again := ForCopy(Media{Kind: kind, Container: m.Copy.Container, Info: m.Copy.Info}); again {
			t.Errorf("%s: its copy needs a copy", s.Name)
		}
		if d := Decide(m, Browser, Preferences{Outputs: []string{media.HLS}}); d.Method != Prepared || d.Container != media.MP4 || len(d.Reasons) == 0 {
			t.Errorf("%s in a browser: %s because %q", s.Name, summary(d), d.Reasons)
		}
	}
}

func TestWhenACopyIsSent(t *testing.T) {
	hevc := media.Stream{Codec: "hevc", Width: 3840, Height: 2160, BitDepth: 10, FrameRate: 24}
	h264 := media.Stream{Codec: "h264", Width: 1920, Height: 1080, BitDepth: 8, FrameRate: 24, Level: 41}
	surround := media.Stream{Index: 1, Codec: "ac3", Channels: 6, SampleRate: 48000}
	stereo := media.Stream{Index: 1, Codec: "ac3", Channels: 2, SampleRate: 48000}
	aac := media.Stream{Index: 1, Codec: "aac", Channels: 2, SampleRate: 48000}
	dts := media.Stream{Index: 1, Codec: "dts", Channels: 6, SampleRate: 48000}
	other := media.Stream{Index: 2, Type: media.AudioStream, Codec: "aac", Channels: 2, SampleRate: 48000}
	small, _ := QualityNamed("720p")
	full, _ := QualityNamed("1080p")
	outputs := []string{media.MPEGTS, media.Matroska, media.MP4}
	noDolby := Browser
	picky := TV
	picky.Video = map[string]VideoLimits{"h264": {Width: 1280, Height: 720, BitDepth: 8, Level: 31}}
	hevcTV := TV
	hevcTV.Containers = append(slices.Clone(TV.Containers), ContainerSupport{Name: media.MPEGTS, Video: []string{"hevc"}, Audio: []string{"aac"}})
	hevcTV.HDR = []string{media.HDR10}

	for _, tt := range []struct {
		name         string
		video, audio media.Stream
		caps         Capabilities
		prefs        Preferences
		want         string
	}{
		{"a TV that can't show HEVC", hevc, aac, TV, Preferences{Outputs: outputs}, "prepared mp4"},
		{"a browser", hevc, surround, noDolby, Preferences{Outputs: []string{media.HLS}}, "prepared mp4"},
		{"the original comes first", h264, surround, TV, Preferences{Outputs: outputs}, "direct"},
		{"the sound had to be converted anyway", hevc, stereo, TV, Preferences{Outputs: outputs}, "prepared mp4"},
		// Never worse than live.
		{"surround sound would be lost", hevc, surround, TV, Preferences{Outputs: outputs}, "transcode mpegts h264* ac3"},
		{"surround sound could be converted", hevc, dts, TV, Preferences{Outputs: outputs}, "transcode mpegts h264* ac3*"},
		{"the picture could be kept", hevc, dts, hevcTV, Preferences{Outputs: []string{media.MPEGTS}}, "transcode mpegts hevc ac3*"},
		{"the copy kept the picture too", h264, dts, noDolby, Preferences{Outputs: []string{media.HLS}}, "prepared mp4"},
		// But better than nothing.
		{"converting is turned off", hevc, surround, TV, Preferences{}, "prepared mp4"},
		{"converting is turned off, and another track", hevc, surround, TV, Preferences{Sound: &other}, "prepared mp4"},
		{"the original failed", h264, stereo, everything, Preferences{Outputs: outputs, Failed: true}, "prepared mp4"},
		{"the copy failed too", hevc, aac, TV, Preferences{Outputs: outputs, CopyFailed: true}, "transcode mpegts h264* aac"},
		{"the device can't play the copy", hevc, aac, picky, Preferences{Outputs: outputs}, "transcode mpegts h264* aac"},
		// Someone wants something else.
		{"another sound track", hevc, aac, TV, Preferences{Outputs: outputs, Sound: &other}, "transcode mpegts h264* aac"},
		{"its own sound track", hevc, aac, TV, Preferences{Outputs: outputs, Sound: &media.Stream{Index: 1, Type: media.AudioStream, Codec: "aac", Channels: 2}}, "prepared mp4"},
		{"a lower quality", hevc, aac, TV, Preferences{Outputs: outputs, Quality: small}, "transcode mpegts h264* aac"},
		{"a quality that it meets", hevc, aac, TV, Preferences{Outputs: outputs, Quality: full}, "prepared mp4"},
		{"subtitles beside it", hevc, aac, Browser, Preferences{Outputs: []string{media.HLS}, Subtitle: &media.Subtitle{Codec: "subrip"}}, "prepared mp4"},
		{"subtitles drawn on it", hevc, aac, Browser, Preferences{Outputs: []string{media.HLS}, Subtitle: &media.Subtitle{Codec: "subrip"}, Draw: true}, "transcode hls h264* aac"},
	} {
		m := film(tt.video, tt.audio)
		m.Info.Streams = append(m.Info.Streams, other)
		for i := range m.Info.Streams {
			m.Info.Streams[i].Index = i
		}
		plan, needed := ForCopy(m)
		if !needed && tt.want != "direct" {
			t.Errorf("%s: no copy", tt.name)
			continue
		}
		if wants := CopyWouldHelp(m, tt.caps, tt.prefs); wants != (tt.want == "prepared mp4") {
			t.Errorf("%s: a copy would help: %v", tt.name, wants)
		}
		m.Copy = expected(m, plan)
		d := Decide(m, tt.caps, tt.prefs)
		if summary(d) != tt.want || (len(d.Reasons) == 0) != (d.Method == Direct) {
			t.Errorf("%s: %s because %q, want %s", tt.name, summary(d), d.Reasons, tt.want)
		}
		if said := slices.Contains(d.Reasons, "the prepared copy didn't play"); said != tt.prefs.CopyFailed {
			t.Errorf("%s: because %q", tt.name, d.Reasons)
		}
	}
}

// Songs and photos never have one, whatever anyone says.
func TestNoCopiesOfSongs(t *testing.T) {
	m := Media{Kind: media.Audio, Container: "wv", Info: &media.Info{Streams: []media.Stream{{Type: media.AudioStream, Codec: "wavpack", Channels: 2}}}}
	if _, needed := ForCopy(m); needed {
		t.Error("a song needs a copy")
	}
	m.Copy = &Copy{Container: media.MP4, Info: &media.Info{Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264"}}}}
	if d := Decide(m, Browser, Preferences{Outputs: []string{media.HLS}}); d.Method != Transcode {
		t.Errorf("a song is sent as %s", summary(d))
	}
}

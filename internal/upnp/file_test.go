package upnp

import (
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

func TestProfiles(t *testing.T) {
	picture := func(codec, profile, pixels string, w, h int) *media.Info {
		return &media.Info{Streams: []media.Stream{{Type: media.VideoStream, Codec: codec, Profile: profile, PixelFormat: pixels, Width: w, Height: h}}}
	}
	sound := func(format, codec, profile string, channels, rate int, bits int64) *media.Info {
		return &media.Info{Format: format, Streams: []media.Stream{
			{Type: media.AudioStream, Codec: codec, Profile: profile, Channels: channels, SampleRate: rate, BitRate: bits}, {Type: media.VideoStream, Cover: true}}}
	}
	const mp4 = "mov,mp4,m4a,3gp,3g2,mj2"
	for i, tt := range []struct {
		name string
		info *media.Info
		want string
	}{
		{"a.jpg", picture("mjpeg", "Baseline", "yuvj420p", 160, 160), "JPEG_TN"},
		{"a.jpg", picture("mjpeg", "Baseline", "yuvj422p", 640, 480), "JPEG_SM"},
		{"a.jpg", picture("mjpeg", "Baseline", "yuvj420p", 480, 640), "JPEG_MED"}, // too tall to be small
		{"a.jpg", picture("mjpeg", "Baseline", "yuvj420p", 4096, 4096), "JPEG_LRG"},
		{"a.jpg", picture("mjpeg", "Baseline", "yuvj420p", 4097, 100), ""},
		{"a.jpg", picture("mjpeg", "Progressive", "yuvj420p", 100, 100), ""},
		{"a.jpg", picture("mjpeg", "Baseline", "gray", 100, 100), ""},
		{"a.jpg", picture("png", "", "rgb24", 100, 100), ""}, // not what its name says
		{"a.jpg", &media.Info{}, ""},
		{"a.png", picture("png", "", "rgb24", 100, 100), "PNG_LRG"},
		{"a.gif", picture("gif", "", "bgra", 100, 100), ""},
		{"a.mp3", sound("mp3", "mp3", "", 2, 44100, 320_000), "MP3"},
		{"a.mp3", sound("mp3", "mp3", "", 2, 22050, 64_000), ""},
		{"a.mp3", sound("mp3", "mp3", "", 2, 44100, 0), ""},
		{"a.m4a", sound(mp4, "aac", "LC", 2, 44100, 256_000), "AAC_ISO_320"},
		{"a.m4a", sound(mp4, "aac", "LC", 2, 44100, 400_000), "AAC_ISO"},
		{"a.m4a", sound(mp4, "aac", "HE-AAC", 2, 44100, 64_000), ""},
		{"a.m4a", sound(mp4, "aac", "LC", 6, 48000, 256_000), ""},
		{"a.m4a", sound(mp4, "alac", "", 2, 44100, 256_000), ""},
	} {
		if got := profile(tt.name, tt.info); got != tt.want {
			t.Errorf("%d: got %q, want %q", i, got, tt.want)
		}
	}
}

func TestConvertedResource(t *testing.T) {
	video := &playback.Track{Codec: "h264", Width: 1280, Height: 720, BitRate: 5_000_000}
	audio := &playback.Track{Codec: "aac", Channels: 2, SampleRate: 48000, BitRate: 192_000}
	const rest = ":DLNA.ORG_OP=10;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000"
	for _, tt := range []struct {
		plan playback.Decision
		want Resource
		info string
	}{
		{playback.Decision{Container: media.MPEGTS, Video: video, Audio: audio},
			Resource{Width: 1280, Height: 720, BitRate: 5_192_000, Channels: 2, SampleRate: 48000}, "http-get:*:video/mp2t" + rest},
		{playback.Decision{Container: media.MP3, Audio: audio}, Resource{BitRate: 192_000, Channels: 2, SampleRate: 48000}, "http-get:*:audio/mpeg" + rest},
		// With only part of the bit rate known, it's better not to say.
		{playback.Decision{Container: media.Matroska, Video: &playback.Track{Copy: true, Width: 64, Height: 48}, Audio: audio},
			Resource{Width: 64, Height: 48, Channels: 2, SampleRate: 48000}, "http-get:*:video/x-matroska" + rest},
	} {
		tt.want.URL, tt.want.Duration, tt.want.ProtocolInfo = "u", time.Minute, Converted(tt.plan)
		got := ConvertedResource("u", tt.plan, time.Minute)
		if got != tt.want || got.ProtocolInfo.String() != tt.info {
			t.Errorf("%s: got %+v, %s", tt.plan.Container, got, got.ProtocolInfo)
		}
	}
}

func TestPreparedResource(t *testing.T) {
	info := &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: time.Minute, Streams: []media.Stream{
		{Type: media.VideoStream, Codec: "h264", Width: 1280, Height: 720}, {Type: media.AudioStream, Codec: "aac", Channels: 2},
	}}
	got := PreparedResource("u", "prepared.mp4", 1000, info)
	want := OriginalResource("u", "prepared.mp4", 1000, info)
	want.ProtocolInfo.Converted = true
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if said := got.ProtocolInfo.String(); !strings.HasPrefix(said, "http-get:*:video/mp4:") || !strings.Contains(said, "DLNA.ORG_OP=01;DLNA.ORG_CI=1;") {
		t.Error(said)
	}
}

func TestTimeSeek(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"npt=335.1-": 335*time.Second + 100*time.Millisecond, "npt=0:05:35.1-0:06:00": 335*time.Second + 100*time.Millisecond, "npt=0-": 0, " npt=1.5-9 ": 1500 * time.Millisecond,
		"": -1, "npt=": -1, "npt=5": -1, "npt=-5": -1, "npt=NaN-": -1, "npt=Inf-": -1, "npt=1e300-": -1, "npt=x-": -1, "bytes=5-": -1, "npt=1:2-": -1,
	} {
		got, ok := ParseTimeSeek(text)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q: got %s", text, got)
		}
	}
	if got := TimeSeek(time.Hour + 65*time.Second + 70*time.Millisecond); got != "npt=1:01:05.070-/*" {
		t.Errorf("got %s", got)
	}
}

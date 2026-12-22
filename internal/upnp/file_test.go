package upnp

import (
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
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

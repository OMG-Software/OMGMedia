package playback

import (
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestWhatAppsAskFor(t *testing.T) {
	anything := Capabilities{Containers: []ContainerSupport{{Name: Any, Audio: []string{Any}}}}
	song := func(container, codec string, rate int64) Media {
		return Media{Kind: media.Audio, Container: container, Info: &media.Info{BitRate: rate, Streams: []media.Stream{
			{Type: media.AudioStream, Codec: codec, Channels: 2, SampleRate: 44_100, Default: true},
		}}}
	}
	mp3, flac, m4a := song("mp3", "mp3", 192_000), song("flac", "flac", 900_000), song(media.MP4, "aac", 128_000)
	both := []string{media.MP3, media.ADTS}
	for _, tt := range []struct {
		name  string
		media Media
		prefs Preferences
		want  string
		rate  int64
	}{
		{"nothing", flac, Preferences{Outputs: both}, "direct", 0},
		{"the same", mp3, Preferences{Outputs: []string{media.MP3}, Format: "mp3"}, "direct", 0},
		{"MP3", flac, Preferences{Outputs: []string{media.MP3}, Format: "mp3"}, "transcode mp3 mp3*", 256_000},
		{"MP3 at a rate", flac, Preferences{Outputs: []string{media.MP3}, Format: "mp3", SoundBitRate: 320_000}, "transcode mp3 mp3*", 320_000},
		{"less", mp3, Preferences{Outputs: both, SoundBitRate: 96_000}, "transcode mp3 mp3*", 96_000},
		{"hardly less", mp3, Preferences{Outputs: both, SoundBitRate: 190_000}, "direct", 0},
		{"enough", mp3, Preferences{Outputs: both, SoundBitRate: 320_000}, "direct", 0},
		{"next to nothing", mp3, Preferences{Outputs: both, SoundBitRate: 1000}, "transcode mp3 mp3*", 32_000},
		{"far too much", flac, Preferences{Outputs: both, SoundBitRate: 500_000}, "transcode mp3 mp3*", 320_000},
		{"in the middle", mp3, Preferences{Outputs: both, InMiddle: true}, "remux mp3 mp3", 192_000},
		{"in the middle of AAC", m4a, Preferences{Outputs: both, InMiddle: true}, "remux aac aac", 0},
		{"what we can't make", mp3, Preferences{Outputs: both, Format: "ogg"}, "direct", 0},
		{"what we can't make from FLAC", flac, Preferences{Outputs: both, Format: "ogg"}, "transcode mp3 mp3*", 256_000},
		{"no converting", flac, Preferences{Format: "mp3", InMiddle: true}, "direct", 0},
	} {
		d := Decide(tt.media, anything, tt.prefs)
		if got := summary(d); got != tt.want || (d.Method == Direct) != (len(d.Reasons) == 0) || d.Sound == nil {
			t.Errorf("%s: got %s because %s; want %s", tt.name, got, strings.Join(d.Reasons, ", "), tt.want)
		}
		if d.Audio != nil && !d.Audio.Copy && d.Audio.BitRate != tt.rate {
			t.Errorf("%s: %d bits a second; want %d", tt.name, d.Audio.BitRate, tt.rate)
		}
	}

	d := Decide(flac, anything, Preferences{Outputs: both, Format: "mp3", SoundBitRate: 128_000, InMiddle: true})
	if got, want := strings.Join(d.Reasons, "; "), "the app asked for MP3; the app asked for at most 128 kbit/s; the app asked for a part of it"; !strings.HasPrefix(got, want) {
		t.Errorf("got %q", got)
	}
}

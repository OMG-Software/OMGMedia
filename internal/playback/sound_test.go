package playback

import (
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestSoundTracks(t *testing.T) {
	const why = "you chose another sound track"
	h264 := media.Stream{Index: 0, Type: media.VideoStream, Codec: "h264", Width: 1280, Height: 720, BitDepth: 8}
	english := media.Stream{Index: 1, Type: media.AudioStream, Codec: "aac", Channels: 2, Language: "eng", Default: true}
	german := media.Stream{Index: 2, Type: media.AudioStream, Codec: "aac", Channels: 2, Language: "ger"}
	dts := media.Stream{Index: 3, Type: media.AudioStream, Codec: "dts", Channels: 2, Language: "fre"}
	film := Media{Kind: media.Video, Container: media.MP4, Info: &media.Info{Streams: []media.Stream{h264, english, german, dts}}}
	inDTS := Media{Kind: media.Video, Container: media.MP4, Info: &media.Info{Streams: []media.Stream{h264, dts, german}}}
	other := media.Subtitle{ID: "s1", Codec: "subrip", Language: "de", Path: "x.srt"}
	for name, tt := range map[string]struct {
		m       Media
		sound   *media.Stream
		outputs []string
		more    func(*Preferences)
		want    string // how, which track, and the reasons
		reason  string // for not having the one that was chosen
	}{
		"the film's own":          {film, nil, []string{media.HLS}, nil, "direct a1", ""},
		"the film's own, by name": {film, &english, []string{media.HLS}, nil, "direct a1", ""},
		"another":                 {film, &german, []string{media.HLS}, nil, "remux hls h264 aac a2 " + why, ""},
		"another that can't play": {film, &dts, []string{media.HLS}, nil, "transcode hls h264 aac* a3 DTS sound", ""},
		// The film's own can't play here, but this one can.
		"one that can play": {inDTS, &german, []string{media.HLS}, nil, "remux hls h264 aac a2 " + why, ""},
		"nothing converts":  {film, &german, nil, nil, "direct a1", "the film can't be converted, which is needed for another sound track"},
		// Then there's nothing to fall back on, and it's no use to say more.
		"nothing works":   {inDTS, &dts, nil, nil, "none a3 DTS sound", ""},
		"with subtitles":  {film, &german, []string{media.HLS}, func(p *Preferences) { p.Subtitle = &other }, "remux hls h264 aac a2 " + why, ""},
		"after it failed": {film, &german, []string{media.HLS}, func(p *Preferences) { p.Failed = true }, "remux hls h264 aac a2", ""},
	} {
		prefs := Preferences{Outputs: tt.outputs, Sound: tt.sound}
		if tt.more != nil {
			tt.more(&prefs)
		}
		caps := Capabilities{
			Containers: []ContainerSupport{{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac"}}, {Name: media.HLS, Video: []string{"h264"}, Audio: []string{"aac"}}},
			Subtitles:  TextShown,
		}
		d := Decide(tt.m, caps, prefs)
		if d.Sound == nil {
			t.Errorf("%s: no sound", name)
			continue
		}
		got := summary(d) + " " + d.Sound.SoundID() + " " + strings.Join(d.Reasons, "; ")
		if !strings.HasPrefix(strings.TrimSpace(got), tt.want) || d.SoundReason != tt.reason {
			t.Errorf("%s: got %q because %q, want %q because %q", name, got, d.SoundReason, tt.want, tt.reason)
		}
		// What ffmpeg is told has to be the same track.
		if d.Audio != nil && d.Audio.Index != d.Sound.Index {
			t.Errorf("%s: says %d, but plays %d", name, d.Sound.Index, d.Audio.Index)
		}
		if d.Video != nil && !d.Video.Copy {
			t.Errorf("%s: converts the picture for nothing", name)
		}
		if tt.sound == &german && d.Method == Remux && !prefs.Failed && !slices.Contains(d.Reasons, why) {
			t.Errorf("%s: doesn't say why: %q", name, d.Reasons)
		}
	}
	silent := Media{Kind: media.Video, Container: media.MP4, Info: &media.Info{Streams: []media.Stream{h264}}}
	if d := Decide(silent, everything, Preferences{}); d.Sound != nil || d.Method != Direct {
		t.Errorf("without sound: %+v", d)
	}
}

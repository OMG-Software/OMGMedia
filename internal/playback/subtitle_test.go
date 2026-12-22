package playback

import (
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestSubtitles(t *testing.T) {
	text, styled, pictures, other := media.Subtitle{ID: "s1", Codec: "subrip"}, media.Subtitle{ID: "e2", Codec: "ass"},
		media.Subtitle{ID: "e3", Codec: "hdmv_pgs_subtitle"}, media.Subtitle{ID: "e4", Codec: "eia_608"}
	old := Capabilities{Containers: Browser.Containers} // shows no subtitles
	hls, none := []string{media.HLS}, []string(nil)
	for _, tt := range []struct {
		name  string
		caps  Capabilities
		track media.Subtitle
		prefs Preferences
		want  string // how, then what's done with the film, and then the start of the last reason
	}{
		{"text in a browser", Browser, text, Preferences{Outputs: hls}, "text; direct"},
		{"styled text in a browser", Browser, styled, Preferences{Outputs: hls}, "text; direct"},
		{"text on a TV", TV, text, Preferences{Outputs: []string{media.MPEGTS}}, "text unsure; direct"},
		{"text on something that can't", old, text, Preferences{Outputs: hls}, "draw; transcode hls h264* aac; the device doesn't show"},
		{"text, drawn by choice", Browser, styled, Preferences{Outputs: hls, Draw: true}, "draw; transcode hls h264* aac; you chose to have"},
		{"text on a TV, drawn by choice", TV, text, Preferences{Outputs: []string{media.MPEGTS}, Draw: true}, "draw; transcode mpegts h264* aac; you chose to have"},
		{"pictures", Browser, pictures, Preferences{Outputs: hls}, "draw; transcode hls h264* aac; the subtitles are pictures"},
		{"pictures, where text can't be drawn", Browser, pictures, Preferences{Outputs: hls, CantDraw: true}, "draw; transcode hls h264* aac; the subtitles are pictures"},
		{"text that can't be drawn", old, text, Preferences{Outputs: hls, CantDraw: true}, "hidden (this server can't draw); direct"},
		{"text that needn't be drawn", Browser, text, Preferences{Outputs: hls, CantDraw: true}, "text; direct"},
		{"text that can't be drawn by choice", TV, text, Preferences{Outputs: hls, CantDraw: true, Draw: true}, "text unsure (this server can't draw); direct"},
		{"pictures without converting", Browser, pictures, Preferences{Outputs: none}, "hidden (the film can't be converted); direct"},
		{"text without converting", old, text, Preferences{Outputs: none}, "hidden (the film can't be converted); direct"},
		{"text by choice without converting", TV, text, Preferences{Outputs: none, Draw: true}, "text unsure (the film can't be converted); direct"},
		{"something else", Browser, other, Preferences{Outputs: hls, Draw: true}, "hidden (this kind of subtitles can't be read); direct"},
	} {
		m := film(media.Stream{Codec: "h264", Width: 640, Height: 360}, media.Stream{Codec: "aac", Channels: 2})
		m.Container = media.MP4
		tt.prefs.Subtitle = &tt.track
		d := Decide(m, tt.caps, tt.prefs)
		s := d.Subtitle
		got := string(s.How)
		if s.Unsure {
			got += " unsure"
		}
		if s.Reason != "" && s.How != Draw {
			got += " (" + s.Reason + ")"
		}
		got += "; " + summary(d)
		if len(d.Reasons) > 0 {
			got += "; " + d.Reasons[len(d.Reasons)-1]
		}
		if want := strings.TrimSuffix(tt.want, "); direct"); !strings.HasPrefix(got, want) || (want != tt.want && !strings.HasSuffix(got, "); direct")) {
			t.Errorf("%s: got %s, want %s", tt.name, got, tt.want)
		}
		if s.Track != tt.track || (d.Drawn() != nil) != (s.How == Draw) || (d.Beside() != nil) != (s.How == Text) {
			t.Errorf("%s: %+v", tt.name, s)
		}
	}

	// Drawing converts the picture, and nothing that needn't be.
	m := film(media.Stream{Codec: "h264", Width: 3840, Height: 2160}, media.Stream{Codec: "aac", Channels: 2})
	d := Decide(m, Browser, Preferences{Outputs: hls, Subtitle: &pictures})
	if d.Video.Copy || d.Video.Height != 1080 || !d.Audio.Copy {
		t.Errorf("got %s, %+v", summary(d), d.Video)
	}
	for name, m := range map[string]Media{
		"music": {Kind: media.Audio, Container: "mp3", Info: &media.Info{Streams: []media.Stream{{Type: media.AudioStream, Codec: "mp3"}}}},
		"photo": {Kind: media.Photo, Container: "jpeg", Info: &media.Info{}},
	} {
		if d := Decide(m, Browser, Preferences{Outputs: hls, Subtitle: &pictures}); d.Subtitle != nil || d.Method != Direct {
			t.Errorf("%s: %+v", name, d)
		}
	}
	if d := Decide(m, Browser, Preferences{Outputs: hls}); d.Subtitle != nil || d.Drawn() != nil || d.Beside() != nil {
		t.Errorf("without any: %+v", d.Subtitle)
	}
}

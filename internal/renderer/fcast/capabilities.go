package fcast

import (
	"slices"

	"github.com/OMG-Software/OMGMedia/internal/fcast"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

// anyReceiver is what to expect of a receiver that doesn't say what it can
// play. Those are apps on computers and TVs, built on a browser or on Android's
// player, so it's what both of these do.
var anyReceiver = playback.Capabilities{
	Containers: []playback.ContainerSupport{
		{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac", "mp3"}},
		{Name: media.WebM, Video: []string{"vp8", "vp9"}, Audio: []string{"opus", "vorbis"}},
		{Name: media.HLS, Video: []string{"h264"}, Audio: []string{"aac"}},
		{Name: media.MP3, Audio: []string{"mp3"}},
		{Name: media.Ogg, Audio: []string{"opus", "vorbis"}},
		{Name: "flac", Audio: []string{"flac"}},
		{Name: "wav", Audio: []string{"pcm_s16le"}},
	},
	Video:  map[string]playback.VideoLimits{"h264": {BitDepth: 8}, "vp9": {BitDepth: 8}},
	Photos: []string{"jpeg", "png", "gif", "webp", "bmp"},
}

// The names of codecs that aren't the same as ours.
var (
	videoNames = map[string][]string{"h265": {"hevc"}}
	audioNames = map[string][]string{"pcm": {"pcm_s16le", "pcm_s24le"}}
)

// holds is what goes in each container, by FCast's name for it and ours. What a
// receiver says is one list of containers and one of codecs, but not all of
// these go together.
var holds = []struct {
	theirs, ours string
	video, audio []string
}{
	{"mp4", media.MP4, []string{"h264", "hevc", "av1"}, []string{"aac", "mp3", "ac3", "eac3"}},
	{"mkv", media.Matroska, []string{"h264", "hevc", "av1", "vp8", "vp9"}, []string{"aac", "mp3", "ac3", "eac3", "dts", "flac", "opus", "vorbis", "pcm_s16le", "pcm_s24le"}},
	{"webm", media.WebM, []string{"vp8", "vp9", "av1"}, []string{"opus", "vorbis"}},
	{"mpegts", media.MPEGTS, []string{"h264", "hevc"}, []string{"aac", "mp3", "ac3", "eac3", "dts"}},
	{"hls", media.HLS, []string{"h264"}, []string{"aac"}},
	{"ogg", media.Ogg, nil, []string{"opus", "vorbis", "flac"}},
	{"wav", "wav", nil, []string{"pcm_s16le", "pcm_s24le"}},
	// These have no name of their own.
	{"", media.MP3, nil, []string{"mp3"}},
	{"", "flac", nil, []string{"flac"}},
	{"", media.ADTS, nil, []string{"aac"}},
}

// capabilities puts what a receiver says that it can play in our terms.
func capabilities(m *fcast.Media) playback.Capabilities {
	if m == nil {
		return anyReceiver
	}
	video, audio := translate(m.Video, videoNames), translate(m.Audio, audioNames)
	c := playback.Capabilities{Video: map[string]playback.VideoLimits{"h264": {BitDepth: 8}}}
	for _, h := range holds {
		if h.theirs != "" && !slices.Contains(m.Containers, h.theirs) {
			continue
		}
		s := playback.ContainerSupport{Name: h.ours, Video: both(h.video, video), Audio: both(h.audio, audio)}
		if len(s.Video)+len(s.Audio) > 0 {
			c.Containers = append(c.Containers, s)
		}
	}
	c.HDR = both([]string{media.HDR10, media.HLG, media.DolbyVision}, m.HDR)
	c.Photos = both([]string{"jpeg", "png", "gif", "webp", "bmp"}, m.Images)
	if m.Beside && textFormat(m) != "" {
		// It can turn them down once it knows what the film is like.
		c.Subtitles = playback.TextMaybe
	}
	return c
}

func translate(theirs []string, names map[string][]string) []string {
	var all []string
	for _, name := range theirs {
		if ours, ok := names[name]; ok {
			all = append(all, ours...)
		} else {
			all = append(all, name)
		}
	}
	return all
}

func both(a, b []string) []string {
	var all []string
	for _, s := range a {
		if slices.Contains(b, s) {
			all = append(all, s)
		}
	}
	return all
}

// textFormat returns which kind of subtitles to send a receiver, or "".
func textFormat(m *fcast.Media) string {
	for _, format := range []string{"srt", "vtt"} {
		if slices.Contains(m.Subtitles, format) {
			return format
		}
	}
	return ""
}

// subtitles returns the address of those to show with an item, or "".
func subtitles(item renderer.Playable, m *fcast.Media) string {
	if m == nil || !m.Beside {
		return ""
	}
	switch textFormat(m) {
	case "srt":
		return item.Subtitles
	case "vtt":
		return item.WebVTT
	}
	return ""
}

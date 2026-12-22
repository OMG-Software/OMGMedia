package cast

import (
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// everyDevice is what Google's list of supported media says that all of them
// play, back to the first: https://developers.google.com/cast/docs/media, as of
// 2026-12-22. They don't say themselves what they can play. Profiles add what
// some models do besides.
//
// AC-3 isn't here, as it's only passed on to a TV or amplifier that may not
// know it. MPEG-TS is on Google's list, but a file like that would have to be
// played by the browser that these devices are built on, and that can't.
var everyDevice = playback.Capabilities{
	Containers: []playback.ContainerSupport{
		{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac", "mp3"}},
		{Name: media.WebM, Video: []string{"vp8"}, Audio: []string{"opus", "vorbis"}},
		{Name: media.HLS, Video: []string{"h264"}, Audio: []string{"aac"}},
		{Name: media.MP3, Audio: []string{"mp3"}},
		{Name: media.Ogg, Audio: []string{"opus", "vorbis"}},
		{Name: "flac", Audio: []string{"flac"}},
		{Name: "wav", Audio: []string{"pcm_s16le", "pcm_s24le"}},
	},
	Video: map[string]playback.VideoLimits{
		"h264": {Width: 1920, Height: 1080, BitDepth: 8, Level: 41},
		"vp8":  {Width: 1920, Height: 1080, FrameRate: 60},
	},
	Photos:    []string{"jpeg", "png", "gif", "webp", "bmp"},
	Subtitles: playback.TextShown,
}

// withoutScreen leaves only what a speaker can play.
func withoutScreen(c playback.Capabilities) playback.Capabilities {
	sound := playback.Capabilities{Audio: c.Audio}
	for _, s := range c.Containers {
		if len(s.Audio) > 0 {
			sound.Containers = append(sound.Containers, playback.ContainerSupport{Name: s.Name, Audio: s.Audio})
		}
	}
	return sound
}

package playback

import (
	"slices"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Copy is a file that was made from a film beforehand, for devices that can't
// play the film itself.
type Copy struct {
	Container string
	Info      *media.Info
	// Sound is ffmpeg's number for the sound track of the film that it has, or
	// -1 if it has none.
	Sound int
	// PictureKept means that the picture is the film's own, and wasn't
	// converted.
	PictureKept bool
}

// common is what nearly every browser and TV plays. A film that needs more has
// some that can't play it.
var common = Capabilities{
	Containers: []ContainerSupport{{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac", "mp3"}}},
	Video:      safestVideo.Video,
}

// forCopies is what copies are made for. It's common, but without MP3: a few
// don't play that in MP4.
var forCopies = Capabilities{
	Containers: []ContainerSupport{{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac"}}},
	Video:      common.Video,
}

// copySound is the bit rate of the sound in a copy, if it had to be converted.
// It's more than when converting live, as nobody pays for it but the disk.
const copySound = 256_000

// ForCopy decides whether a film should have a copy, because common devices
// can't play it, and what that should be. A picture that's fine is kept.
func ForCopy(m Media) (plan Decision, needed bool) {
	if m.Kind != media.Video || !m.Info.Has(media.VideoStream) || Decide(Media{Kind: m.Kind, Container: m.Container, Info: m.Info}, common, Preferences{}).Method == Direct {
		return Decision{}, false
	}
	plan, cost := convert(m, forCopies, Preferences{}, media.MP4, false)
	if cost < 0 {
		return Decision{}, false
	}
	plan.Reasons = nil
	if a, ok := m.Info.Main(media.AudioStream); ok {
		plan.Sound = &a
	}
	if a := plan.Audio; a != nil && !a.Copy {
		a.BitRate = copySound
	}
	return plan, true
}

// expected describes the copy that a plan would make.
func expected(m Media, plan Decision) *Copy {
	c := &Copy{Container: plan.Container, Info: &media.Info{Duration: m.Info.Duration}, Sound: -1}
	if v, ok := m.Info.Main(media.VideoStream); ok {
		if c.PictureKept = plan.Video.Copy; !c.PictureKept {
			rate := v.FrameRate
			if plan.Video.FrameRate > 0 {
				rate = plan.Video.FrameRate
			}
			level := 40
			if rate > 30 {
				level = 42
			}
			v = media.Stream{Type: media.VideoStream, Codec: plan.Video.Codec, Width: plan.Video.Width, Height: plan.Video.Height, BitDepth: 8, FrameRate: rate, Level: level}
		}
		c.Info.Streams = append(c.Info.Streams, v)
	}
	if plan.Audio != nil {
		c.Sound = plan.Audio.Index
		c.Info.Streams = append(c.Info.Streams, media.Stream{Index: 1, Type: media.AudioStream, Codec: plan.Audio.Codec, Channels: plan.Audio.Channels})
	}
	return c
}

// CopyWouldHelp reports whether this device would be sent a copy of the film,
// if there was one.
func CopyWouldHelp(m Media, caps Capabilities, prefs Preferences) bool {
	plan, needed := ForCopy(m)
	if !needed {
		return false
	}
	m.Copy = expected(m, plan)
	return Decide(m, caps, prefs).Method == Prepared
}

// suits reports whether a copy can take the place of what would be converted
// live. That may be nothing, if live's method is None. A copy must never look
// or sound worse to someone than having none, so it has to have what they want,
// and the picture and all the sound channels that they'd get otherwise.
func (c *Copy) suits(m Media, caps Capabilities, prefs Preferences, live Decision) bool {
	if c == nil || prefs.CopyFailed || m.Kind != media.Video {
		return false
	}
	sound := -1
	if a, ok := heard(m, prefs); ok {
		sound = a.Index
	}
	video, ok := c.Info.Main(media.VideoStream)
	if !ok || c.Sound != sound || exceeds(video, c.Info, prefs.Quality) {
		return false
	}
	if len(direct(Media{Kind: m.Kind, Container: c.Container, Info: c.Info}, caps, Preferences{})) > 0 {
		return false
	}
	channels := 0
	if a, ok := c.Info.Main(media.AudioStream); ok {
		channels = a.Channels
		if prefs.Failed && (channels > 2 || !slices.Contains(safest, a.Codec)) {
			return false
		}
	}
	if prefs.Failed && len(videoReasons(video, safestVideo)) > 0 {
		return false
	}
	if live.Method == None {
		return true
	}
	return (live.Video == nil || !live.Video.Copy || c.PictureKept) && (live.Audio == nil || live.Audio.Channels <= channels)
}

// Package playback decides how a device should be sent an item. It does no
// I/O, and nothing else may make these decisions.
package playback

import (
	"fmt"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Media is what's to be played.
type Media struct {
	Kind      media.Kind
	Container string // see media.Container
	Info      *media.Info
}

// Any stands for every container, codec or picture format. It's for devices
// that don't say which they can play, where all we can do is try.
const Any = "*"

// Capabilities say what a device can play. The JSON form is what browsers
// send.
type Capabilities struct {
	// Containers lists each container with the codecs that work inside it.
	Containers []ContainerSupport `json:"containers"`
	// Video and Audio limit codecs. One that isn't listed has no limits.
	Video map[string]VideoLimits `json:"video,omitempty"`
	Audio map[string]AudioLimits `json:"audio,omitempty"`
	// HDR lists the formats that can be shown: hdr10, hlg or dolby-vision.
	HDR []string `json:"hdr,omitempty"`
	// Photos lists picture formats, such as jpeg.
	Photos []string `json:"photos,omitempty"`
}

// ContainerSupport is one container and its codecs, by ffmpeg's names.
type ContainerSupport struct {
	Name  string   `json:"name"`
	Video []string `json:"video,omitempty"`
	Audio []string `json:"audio,omitempty"`
}

// VideoLimits are a codec's limits. Zero means none.
type VideoLimits struct {
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	BitDepth  int     `json:"bit_depth,omitempty"`
	FrameRate float64 `json:"frame_rate,omitempty"`
	Level     int     `json:"level,omitempty"` // as ffprobe reports it, e.g. 41 for H.264 level 4.1
}

// AudioLimits are a codec's limits. Zero means none.
type AudioLimits struct {
	Channels int `json:"channels,omitempty"`
}

// Browser is what any current browser can play. It's used when a browser
// doesn't say what it supports.
var Browser = Capabilities{
	Containers: []ContainerSupport{
		{Name: media.MP4, Video: []string{"h264"}, Audio: []string{"aac", "mp3"}},
		{Name: media.WebM, Video: []string{"vp8", "vp9"}, Audio: []string{"opus", "vorbis"}},
		{Name: "mp3", Audio: []string{"mp3"}},
		{Name: "flac", Audio: []string{"flac"}},
		{Name: "aac", Audio: []string{"aac"}},
		{Name: "wav", Audio: []string{"pcm_s16le"}},
	},
	Video:  map[string]VideoLimits{"h264": {BitDepth: 8}, "vp9": {BitDepth: 8}},
	Photos: []string{"jpeg", "png", "gif", "webp", "bmp"},
}

// Method is how an item is sent.
type Method string

const (
	// Direct sends the file as it is.
	Direct Method = "direct"
	// None means it can't be played on this device.
	None Method = "none"
)

// Decision says how to send an item.
type Decision struct {
	Method Method
	// Reasons explain, to a person, why the file can't be sent as it is.
	Reasons []string
}

// Decide picks how a device with these capabilities should be sent m.
func Decide(m Media, caps Capabilities) Decision {
	reasons := direct(m, caps)
	if len(reasons) == 0 {
		return Decision{Method: Direct}
	}
	return Decision{Method: None, Reasons: reasons}
}

// direct returns the reasons that m can't be played as it is.
func direct(m Media, caps Capabilities) []string {
	if m.Kind == media.Photo {
		if !allows(caps.Photos, m.Container) {
			return []string{fmt.Sprintf("%s pictures aren't supported", strings.ToUpper(m.Container))}
		}
		return nil
	}

	var reasons []string
	i := slices.IndexFunc(caps.Containers, func(c ContainerSupport) bool { return c.Name == m.Container || c.Name == Any })
	if i < 0 {
		reasons = append(reasons, fmt.Sprintf("%s files aren't supported", strings.ToUpper(m.Container)))
	}
	// Report codec problems too, whatever the container, as they matter more:
	// changing the container is cheap.
	codecOK := func(t media.StreamType, codec string) bool {
		for j, c := range caps.Containers {
			list := c.Video
			if t == media.AudioStream {
				list = c.Audio
			}
			if (i < 0 || i == j) && allows(list, codec) {
				return true
			}
		}
		return false
	}

	if m.Kind == media.Video {
		if v, ok := first(m.Info, media.VideoStream); ok {
			if !codecOK(media.VideoStream, v.Codec) {
				reasons = append(reasons, fmt.Sprintf("%s video isn't supported", codecName(v.Codec)))
			} else {
				reasons = append(reasons, videoReasons(v, caps)...)
			}
		}
	}
	if a, ok := first(m.Info, media.AudioStream); ok {
		if !codecOK(media.AudioStream, a.Codec) {
			reasons = append(reasons, fmt.Sprintf("%s sound isn't supported", codecName(a.Codec)))
		} else if limit := caps.Audio[a.Codec].Channels; limit > 0 && a.Channels > limit {
			reasons = append(reasons, fmt.Sprintf("%d sound channels are too many (at most %d)", a.Channels, limit))
		}
	}
	return reasons
}

func allows(list []string, name string) bool {
	return slices.Contains(list, name) || slices.Contains(list, Any)
}

func videoReasons(v media.Stream, caps Capabilities) []string {
	var reasons []string
	over := func(limit float64, value float64) bool { return limit > 0 && value > limit }
	l := caps.Video[v.Codec]
	// A decoder that manages 1920×1080 also manages 1080×1920.
	long, short := max(v.Width, v.Height), min(v.Width, v.Height)
	if over(float64(max(l.Width, l.Height)), float64(long)) || over(float64(min(l.Width, l.Height)), float64(short)) {
		reasons = append(reasons, fmt.Sprintf("the picture is too large (%d×%d, at most %d×%d)", v.Width, v.Height, l.Width, l.Height))
	}
	if over(float64(l.BitDepth), float64(v.BitDepth)) {
		reasons = append(reasons, fmt.Sprintf("%d-bit %s video isn't supported", v.BitDepth, codecName(v.Codec)))
	}
	if over(l.FrameRate, v.FrameRate) {
		reasons = append(reasons, fmt.Sprintf("%g frames a second is too fast (at most %g)", v.FrameRate, l.FrameRate))
	}
	if over(float64(l.Level), float64(v.Level)) {
		reasons = append(reasons, fmt.Sprintf("%s level %d is too high (at most %d)", codecName(v.Codec), v.Level, l.Level))
	}
	if v.HDR != "" && !slices.Contains(caps.HDR, v.HDR) {
		reasons = append(reasons, "HDR isn't supported")
	}
	return reasons
}

// first returns the stream that plays unless another is chosen: the first
// one marked as the default, or else the first.
func first(info *media.Info, t media.StreamType) (media.Stream, bool) {
	var found *media.Stream
	for i := range info.Streams {
		s := &info.Streams[i]
		if s.Type != t || s.Cover {
			continue
		}
		if s.Default {
			return *s, true
		}
		if found == nil {
			found = s
		}
	}
	if found == nil {
		return media.Stream{}, false
	}
	return *found, true
}

func codecName(codec string) string {
	switch codec {
	case "":
		return "Unknown"
	case "h264":
		return "H.264"
	case "ac3":
		return "Dolby Digital"
	case "eac3":
		return "Dolby Digital Plus"
	case "mpeg2video":
		return "MPEG-2"
	case "opus", "vorbis":
		return strings.ToUpper(codec[:1]) + codec[1:]
	}
	return strings.ToUpper(codec)
}

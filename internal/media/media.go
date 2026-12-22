// Package media describes media files. It does no I/O, so anything may use it.
package media

import (
	"path"
	"strings"
	"time"
)

// Kind is what an item is.
type Kind string

const (
	Video Kind = "video"
	Audio Kind = "audio"
	Photo Kind = "photo"
)

// LibraryKind says how a library is organised, and which files belong in it.
type LibraryKind string

const (
	Videos LibraryKind = "videos"
	Music  LibraryKind = "music"
	Photos LibraryKind = "photos" // includes home videos
)

// Accepts reports whether files of kind k belong in the library.
func (l LibraryKind) Accepts(k Kind) bool {
	switch l {
	case Videos:
		return k == Video
	case Music:
		return k == Audio
	case Photos:
		return k == Photo || k == Video
	}
	return false
}

var kinds = map[string]Kind{}

func init() {
	for kind, extensions := range map[Kind]string{
		Video: "3gp avi divx flv m2ts m4v mkv mov mp4 mpeg mpg mts ogv ts vob webm wmv",
		Audio: "aac aif aiff ape flac m4a m4b mp3 oga ogg opus wav wma wv",
		Photo: "bmp gif jpeg jpg png tif tiff webp",
	} {
		for ext := range strings.FieldsSeq(extensions) {
			kinds["."+ext] = kind
		}
	}
}

// KindOf returns the kind a file name's extension suggests, or "" if it isn't
// one we index.
func KindOf(name string) Kind {
	return kinds[strings.ToLower(path.Ext(name))]
}

// Info is what probing a file found.
type Info struct {
	Format   string            `json:"format"` // ffprobe's name, e.g. "matroska,webm"
	Duration time.Duration     `json:"duration,omitempty"`
	BitRate  int64             `json:"bit_rate,omitempty"`
	Tags     map[string]string `json:"tags,omitempty"` // keys in lower case
	Streams  []Stream          `json:"streams"`

	// Orientation is a photo's EXIF orientation, 1 to 8, or 0 if unknown.
	Orientation int `json:"orientation,omitempty"`
	// Taken is when a photo or home video was made, as local wall-clock time
	// at the camera. Its location is always UTC, which means nothing.
	Taken time.Time `json:"taken,omitzero"`
}

// StreamType is the type of one track.
type StreamType string

const (
	VideoStream    StreamType = "video"
	AudioStream    StreamType = "audio"
	SubtitleStream StreamType = "subtitle"
)

// HDR formats.
const (
	HDR10       = "hdr10" // PQ, with or without static metadata
	HLG         = "hlg"
	DolbyVision = "dolby-vision"
)

// Stream is one track in a file.
type Stream struct {
	Index    int        `json:"index"` // ffmpeg's number for it
	Type     StreamType `json:"type"`
	Codec    string     `json:"codec"`
	Profile  string     `json:"profile,omitempty"`
	Level    int        `json:"level,omitempty"`
	BitRate  int64      `json:"bit_rate,omitempty"`
	Language string     `json:"language,omitempty"`
	Title    string     `json:"title,omitempty"`

	Default         bool `json:"default,omitempty"`
	Forced          bool `json:"forced,omitempty"`
	HearingImpaired bool `json:"hearing_impaired,omitempty"`
	Cover           bool `json:"cover,omitempty"` // artwork, not video

	// Video. Width and Height are as stored, before Rotation.
	Width       int     `json:"width,omitempty"`
	Height      int     `json:"height,omitempty"`
	PixelFormat string  `json:"pixel_format,omitempty"`
	BitDepth    int     `json:"bit_depth,omitempty"`
	FrameRate   float64 `json:"frame_rate,omitempty"`
	Rotation    int     `json:"rotation,omitempty"` // clockwise degrees to turn for display
	HDR         string  `json:"hdr,omitempty"`

	// Audio.
	Channels   int `json:"channels,omitempty"`
	SampleRate int `json:"sample_rate,omitempty"`
}

// CoverStream returns the embedded artwork, if there is any.
func (i *Info) CoverStream() (Stream, bool) {
	for _, s := range i.Streams {
		if s.Cover {
			return s, true
		}
	}
	return Stream{}, false
}

// Has reports whether there is a playable stream of type t.
func (i *Info) Has(t StreamType) bool {
	for _, s := range i.Streams {
		if s.Type == t && !s.Cover {
			return true
		}
	}
	return false
}

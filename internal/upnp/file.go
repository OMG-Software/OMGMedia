package upnp

import (
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// Class returns the UPnP class of an item.
func Class(k media.Kind) string {
	switch k {
	case media.Video:
		return "object.item.videoItem"
	case media.Audio:
		return "object.item.audioItem.musicTrack"
	case media.Photo:
		return "object.item.imageItem.photo"
	}
	return "object.item"
}

// OriginalResource describes a file as it is, for playing from url.
func OriginalResource(url, name string, size int64, info *media.Info) Resource {
	r := Resource{URL: url, ProtocolInfo: Original(name, info), Size: size, Duration: info.Duration, BitRate: info.BitRate}
	for _, s := range info.Streams {
		switch {
		case s.Type == media.VideoStream && !s.Cover && r.Width == 0:
			r.Width, r.Height = s.Width, s.Height
		case s.Type == media.AudioStream && r.Channels == 0:
			r.Channels, r.SampleRate = s.Channels, s.SampleRate
		}
	}
	return r
}

// Original describes a file as it is.
func Original(name string, info *media.Info) ProtocolInfo {
	return ProtocolInfo{
		MIMEType: media.MIMEType(name), Profile: profile(name, info), Seek: SeekBytes, Image: media.KindOf(name) == media.Photo,
	}
}

// PreparedResource describes a copy that was made of a film beforehand, for
// playing from url.
func PreparedResource(url, name string, size int64, info *media.Info) Resource {
	r := OriginalResource(url, name, size, info)
	r.ProtocolInfo = Prepared(name, info)
	return r
}

// Prepared describes a copy that was made beforehand. It isn't the original,
// but moving around in it works the same.
func Prepared(name string, info *media.Info) ProtocolInfo {
	p := Original(name, info)
	p.Converted = true
	return p
}

// ConvertedResource describes what we make of a file as it's played from url,
// from some point on. Nobody knows its size beforehand.
func ConvertedResource(url string, plan playback.Decision, length time.Duration) Resource {
	r := Resource{URL: url, ProtocolInfo: Converted(plan), Duration: length}
	if v := plan.Video; v != nil {
		r.Width, r.Height = v.Width, v.Height
		r.BitRate = v.BitRate
	}
	if a := plan.Audio; a != nil {
		r.Channels, r.SampleRate = a.Channels, a.SampleRate
		if plan.Video == nil || r.BitRate > 0 {
			r.BitRate += a.BitRate
		}
	}
	return r
}

// Converted describes what we make of a file as it's played. It has no profile,
// as ffmpeg doesn't promise to keep to one.
func Converted(plan playback.Decision) ProtocolInfo {
	return ProtocolInfo{MIMEType: media.MIMEType("a" + media.Extension(plan.Container)), Seek: SeekTime, Converted: true}
}

// Profiles lists every media profile that we ever claim.
var Profiles = []struct{ MIMEType, Name string }{
	{"image/jpeg", "JPEG_TN"}, {"image/jpeg", "JPEG_SM"}, {"image/jpeg", "JPEG_MED"}, {"image/jpeg", "JPEG_LRG"},
	{"image/png", "PNG_LRG"}, {"audio/mpeg", "MP3"}, {"audio/mp4", "AAC_ISO"}, {"audio/mp4", "AAC_ISO_320"},
}

// profile returns the DLNA media profile that a file is known to follow, or
// "". Video profiles set limits on things that ffprobe doesn't report, so no
// video gets one.
func profile(name string, info *media.Info) string {
	var stream media.Stream // the only one that counts
	for _, s := range info.Streams {
		if s.Cover {
			continue
		}
		if stream.Codec != "" {
			return "" // more than one
		}
		stream = s
	}
	fits := func(width, height int) bool {
		return stream.Width > 0 && stream.Height > 0 && stream.Width <= width && stream.Height <= height
	}
	switch mime := media.MIMEType(name); {
	case mime == "image/jpeg" && stream.Codec == "mjpeg" && stream.Profile == "Baseline" &&
		(strings.HasPrefix(stream.PixelFormat, "yuvj420") || strings.HasPrefix(stream.PixelFormat, "yuvj422")):
		switch {
		case fits(160, 160):
			return "JPEG_TN"
		case fits(640, 480):
			return "JPEG_SM"
		case fits(1024, 768):
			return "JPEG_MED"
		case fits(4096, 4096):
			return "JPEG_LRG"
		}
	case mime == "image/png" && stream.Codec == "png" && fits(4096, 4096):
		return "PNG_LRG"
	case mime == "audio/mpeg" && info.Format == "mp3" && stream.Codec == "mp3" && stereo(stream):
		// Other sampling rates belong to MPEG-2, which the profile excludes.
		if r := stream.SampleRate; (r == 32000 || r == 44100 || r == 48000) && stream.BitRate >= 32_000 && stream.BitRate <= 320_000 {
			return "MP3"
		}
	case mime == "audio/mp4" && media.Container(name, info) == media.MP4 && stream.Codec == "aac" && stream.Profile == "LC" &&
		stereo(stream) && stream.SampleRate >= 8000 && stream.SampleRate <= 48000 && stream.BitRate > 0:
		switch {
		case stream.BitRate <= 320_000:
			return "AAC_ISO_320"
		case stream.BitRate <= 576_000:
			return "AAC_ISO"
		}
	}
	return ""
}

func stereo(s media.Stream) bool { return s.Channels == 1 || s.Channels == 2 }

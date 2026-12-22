package upnp

import (
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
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

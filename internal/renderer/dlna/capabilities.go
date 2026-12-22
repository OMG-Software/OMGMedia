package dlna

import (
	"maps"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// anything is assumed of a device that doesn't say what it can play. The worst
// that can happen is that it shows an error.
var anything = playback.Capabilities{Containers: anyContainer(), HDR: allHDR, Photos: []string{playback.Any}, Subtitles: playback.TextMaybe}

func anyContainer() (all []playback.ContainerSupport) {
	// Which files are only sound, and which can hold both.
	sound, both := map[string]bool{}, map[string]bool{}
	for mimeType, names := range containers {
		for _, name := range names {
			if strings.HasPrefix(mimeType, "video/") {
				both[name] = true
			} else {
				sound[name] = true
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sound)) {
		if !both[name] {
			all = append(all, playback.ContainerSupport{Name: name, Audio: []string{playback.Any}})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(both)) {
		all = append(all, playback.ContainerSupport{Name: name, Video: []string{playback.Any}, Audio: usualSound})
	}
	return all
}

// usualSound is what to expect in a film if a device names no codecs. When a
// TV can't show a picture it says so, and then we can send something else. But
// if it doesn't know the sound, as with DTS, it often plays the film in
// silence, and nothing tells us.
var usualSound = []string{"aac", "ac3", "mp2", "mp3", "pcm_s16le"}

// There's no way for a device to say that it can't show HDR.
var allHDR = []string{media.HDR10, media.HLG, media.DolbyVision}

// containers are the names that devices use for each type of file. Many are
// made up, but common.
var containers = map[string][]string{
	"video/mp4": {media.MP4}, "video/x-mp4": {media.MP4}, "video/m4v": {media.MP4}, "video/x-m4v": {media.MP4},
	"video/quicktime": {media.MP4}, "video/3gpp": {media.MP4}, "video/3gpp2": {media.MP4},
	"video/x-matroska": {media.Matroska}, "video/x-mkv": {media.Matroska}, "video/mkv": {media.Matroska}, "video/matroska": {media.Matroska},
	"video/webm": {media.WebM}, "audio/webm": {media.WebM},
	"video/mpeg": {"mpeg", media.MPEGTS}, "video/mpg": {"mpeg"}, "video/x-mpeg": {"mpeg"}, "video/mpeg2": {"mpeg"}, "video/mp2p": {"mpeg"},
	"video/mp2t": {media.MPEGTS}, "video/vnd.dlna.mpeg-tts": {media.MPEGTS}, "video/mpegts": {media.MPEGTS}, "video/x-mpegts": {media.MPEGTS},
	"video/avi": {"avi"}, "video/x-avi": {"avi"}, "video/x-msvideo": {"avi"}, "video/msvideo": {"avi"}, "video/divx": {"avi"}, "video/x-divx": {"avi"},
	"video/x-ms-wmv": {"asf"}, "video/x-ms-asf": {"asf"}, "video/wmv": {"asf"}, "audio/x-ms-wma": {"asf"}, "audio/wma": {"asf"},
	"video/x-flv": {"flv"}, "video/flv": {"flv"},
	"video/ogg": {media.Ogg}, "audio/ogg": {media.Ogg}, "application/ogg": {media.Ogg}, "audio/x-ogg": {media.Ogg}, "audio/opus": {media.Ogg},
	"audio/mpeg": {"mp3"}, "audio/mp3": {"mp3"}, "audio/x-mp3": {"mp3"}, "audio/mpeg3": {"mp3"}, "audio/x-mpeg": {"mp3"},
	"audio/mp4": {media.MP4}, "audio/m4a": {media.MP4}, "audio/x-m4a": {media.MP4}, "audio/3gpp": {media.MP4},
	"audio/aac": {"aac"}, "audio/x-aac": {"aac"}, "audio/aacp": {"aac"}, "audio/vnd.dlna.adts": {"aac"},
	"audio/flac": {"flac"}, "audio/x-flac": {"flac"},
	"audio/wav": {"wav"}, "audio/x-wav": {"wav"}, "audio/wave": {"wav"}, "audio/vnd.wave": {"wav"},
	"audio/aiff": {"aiff"}, "audio/x-aiff": {"aiff"}, "audio/x-ape": {"ape"}, "audio/ape": {"ape"},
	"audio/x-wavpack": {"wv"}, "audio/wavpack": {"wv"},
}

var pictures = map[string]string{
	"image/jpeg": "jpeg", "image/jpg": "jpeg", "image/png": "png", "image/gif": "gif", "image/bmp": "bmp", "image/x-ms-bmp": "bmp",
	"image/webp": "webp", "image/tiff": "tiff",
}

// codecs are what a media profile's name says about what's inside. The longest
// match counts. Only these limit anything: if a device names any other
// profile, or none, it doesn't say which codecs it knows.
var codecs = []struct {
	profile string
	video   bool
	names   []string
}{
	{"AVC_", true, []string{"h264"}},
	{"HEVC_", true, []string{"hevc"}},
	{"MPEG1", true, []string{"mpeg1video"}},
	{"MPEG_PS_", true, []string{"mpeg2video", "mpeg1video"}},
	{"MPEG_TS_", true, []string{"mpeg2video"}},
	{"MPEG4_P2_", true, []string{"mpeg4"}},
	{"AAC_", false, []string{"aac"}},
	{"HEAAC", false, []string{"aac"}},
	{"MP3", false, []string{"mp3"}},
}

// textTypes are the names that devices use for subtitles as SRT.
var textTypes = []string{"text/srt", "application/x-subrip", "application/x-srt", "text/x-srt", "text/subrip", "smi/caption"}

// capabilities works out what a device can play from its list of formats. That
// names types of file, but says little about what may be inside. Something
// that isn't known to be a problem is worth trying.
func capabilities(formats []upnp.Format) playback.Capabilities {
	if len(formats) == 0 {
		return anything
	}
	type support struct{ video, audio map[string]bool }
	found := map[string]support{}
	photos := map[string]bool{}
	text := playback.TextMaybe // most of those that show it don't say so
	for _, f := range formats {
		if f.MIMEType == "*" {
			return anything
		}
		if slices.Contains(textTypes, f.MIMEType) {
			text = playback.TextShown
		}
		family, isFamily := strings.CutSuffix(f.MIMEType, "*") // such as audio/
		for mimeType, picture := range pictures {
			if mimeType == f.MIMEType || (isFamily && strings.HasPrefix(mimeType, family)) {
				photos[picture] = true
			}
		}
		isVideo := !strings.HasPrefix(f.MIMEType, "audio/")
		inside := []string{playback.Any}
		for _, c := range codecs {
			if c.video == isVideo && strings.HasPrefix(f.Profile, c.profile) {
				inside = c.names
			}
		}
		for mimeType, names := range containers {
			if mimeType != f.MIMEType && !(isFamily && strings.HasPrefix(mimeType, family)) {
				continue
			}
			// This one stands for both kinds of MPEG, but a profile tells.
			if len(names) > 1 && strings.Contains(f.Profile, "_TS_") {
				names = []string{media.MPEGTS}
			}
			for _, name := range names {
				if _, ok := found[name]; !ok {
					found[name] = support{map[string]bool{}, map[string]bool{}}
				}
				list := found[name].audio
				if isVideo {
					list = found[name].video
					for _, codec := range usualSound {
						found[name].audio[codec] = true
					}
				}
				for _, codec := range inside {
					list[codec] = true
				}
			}
		}
	}
	caps := playback.Capabilities{HDR: allHDR, Photos: slices.Sorted(maps.Keys(photos)), Subtitles: text}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		caps.Containers = append(caps.Containers, playback.ContainerSupport{
			Name: name, Video: slices.Sorted(maps.Keys(found[name].video)), Audio: slices.Sorted(maps.Keys(found[name].audio)),
		})
	}
	return caps
}

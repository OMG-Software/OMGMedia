package media

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// Containers, as named in capabilities and decisions.
const (
	MP4      = "mp4" // includes M4V, M4A and MOV
	Matroska = "mkv"
	WebM     = "webm"
	MPEGTS   = "mpegts"
	Ogg      = "ogg"
	MP3      = "mp3"
	ADTS     = "aac" // AAC on its own
	// HLS is a stream in short pieces, as browsers want it. No file is one,
	// but films are converted to it.
	HLS = "hls"
)

// PlaylistType is the MIME type of an HLS playlist.
const PlaylistType = "application/vnd.apple.mpegurl"

// Extension returns what the names of files in a container that we can make end
// with.
func Extension(container string) string {
	switch container {
	case MPEGTS:
		return ".ts"
	default:
		return "." + container
	}
}

// containers maps ffprobe's names to ours, where they differ.
var containers = map[string]string{
	"mov,mp4,m4a,3gp,3g2,mj2": MP4,
	"matroska,webm":           Matroska,
	"jpeg_pipe":               "jpeg",
	"png_pipe":                "png",
	"webp_pipe":               "webp",
	"bmp_pipe":                "bmp",
	"tiff_pipe":               "tiff",
}

// Container returns the kind of file info describes. name is needed because
// ffprobe doesn't tell WebM from Matroska.
func Container(name string, info *Info) string {
	c, ok := containers[info.Format]
	switch {
	case !ok:
		return info.Format
	case c == Matroska && strings.EqualFold(path.Ext(name), ".webm"):
		return WebM
	}
	return c
}

var mimeTypes = map[string]string{
	".3gp": "video/3gpp", ".avi": "video/x-msvideo", ".divx": "video/x-msvideo", ".flv": "video/x-flv",
	".m2ts": "video/mp2t", ".m4v": "video/mp4", ".mkv": "video/x-matroska", ".mov": "video/quicktime",
	".mp4": "video/mp4", ".mpeg": "video/mpeg", ".mpg": "video/mpeg", ".mts": "video/mp2t",
	".ogv": "video/ogg", ".ts": "video/mp2t", ".vob": "video/mpeg", ".webm": "video/webm", ".wmv": "video/x-ms-wmv",

	".aac": "audio/aac", ".aif": "audio/aiff", ".aiff": "audio/aiff", ".ape": "audio/x-ape", ".flac": "audio/flac",
	".m4a": "audio/mp4", ".m4b": "audio/mp4", ".mp3": "audio/mpeg", ".oga": "audio/ogg", ".ogg": "audio/ogg",
	".opus": "audio/ogg", ".wav": "audio/wav", ".wma": "audio/x-ms-wma", ".wv": "audio/x-wavpack",

	".bmp": "image/bmp", ".gif": "image/gif", ".jpeg": "image/jpeg", ".jpg": "image/jpeg", ".png": "image/png",
	".tif": "image/tiff", ".tiff": "image/tiff", ".webp": "image/webp",
}

// MIMETypes returns every type that a library can hold, in order.
func MIMETypes() []string {
	return slices.Compact(slices.Sorted(maps.Values(mimeTypes)))
}

// MIMEType returns the type to serve a file as. The system's own table isn't
// used, because it differs between machines.
func MIMEType(name string) string {
	if t, ok := mimeTypes[strings.ToLower(path.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

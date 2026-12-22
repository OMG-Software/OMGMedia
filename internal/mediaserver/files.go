package mediaserver

import (
	"errors"
	"net"
	"net/http"
	"path"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// urls makes addresses that a device can use.
type urls struct{ base string }

// urlsFor uses the address that the device reached us by, which is sure to
// work for it. The Host header can't be trusted for that.
func urlsFor(r *http.Request) urls {
	addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if addr == nil {
		return urls{}
	}
	return urls{"http://" + addr.String()}
}

// The sizes of picture, by the DLNA profile they meet.
const (
	thumbnail = "JPEG_TN"
	small     = "JPEG_SM"
	medium    = "JPEG_MED"
)

var sizes = map[string]artwork.Size{thumbnail: artwork.Thumbnail, small: artwork.Small, medium: artwork.Medium}

func (u urls) picture(id, size string) string { return u.base + "/art/" + size + "/" + id + ".jpg" }

func (u urls) art(id string) []upnp.Art {
	return []upnp.Art{{URL: u.picture(id, thumbnail), Profile: thumbnail}, {URL: u.picture(id, small), Profile: small}}
}

func itemObject(i store.SharedItem, parent string, u urls) upnp.Object {
	id := objectID{'i', i.ID, ""}.String()
	o := upnp.Object{
		ID: id, ParentID: parent, Title: i.Title, Class: classes[string(i.Kind)],
		Artist: i.Artist, AlbumArtist: i.AlbumArtist, Album: i.Album, Track: i.Track, Date: i.Date(),
	}
	original := upnp.Resource{
		URL: u.base + "/media/" + id + strings.ToLower(path.Ext(i.Path)), ProtocolInfo: original(i.Path, i.Info),
		Size: i.Size, Duration: i.Duration,
	}
	for _, s := range i.Info.Streams {
		switch {
		case s.Type == media.VideoStream && !s.Cover && original.Width == 0:
			original.Width, original.Height = s.Width, s.Height
		case s.Type == media.AudioStream && original.Channels == 0:
			original.Channels, original.SampleRate = s.Channels, s.SampleRate
		}
	}
	o.Resources = []upnp.Resource{original}
	if i.Kind != media.Photo {
		o.Resources[0].BitRate = i.Info.BitRate
		_, cover := i.Info.CoverStream()
		if i.Kind == media.Video || cover || i.Sidecar {
			o.Art = u.art(id)
		}
		return o
	}
	// Devices that can't show the original, or not at that size, can have a
	// JPEG instead.
	o.Resources[0].Duration = 0
	for _, size := range []string{medium, small, thumbnail} {
		if size == medium && original.Width <= artwork.Small.Width && original.Height <= artwork.Small.Height {
			continue // it would be the same as the small one
		}
		o.Resources = append(o.Resources, upnp.Resource{URL: u.picture(id, size), ProtocolInfo: scaled(size)})
	}
	o.Art = u.art(id)
	return o
}

func scaled(size string) upnp.ProtocolInfo {
	return upnp.ProtocolInfo{MIMEType: "image/jpeg", Profile: size, Seek: upnp.SeekBytes, Converted: true, Image: true}
}

// original describes a file as it is.
func original(name string, info *media.Info) upnp.ProtocolInfo {
	return upnp.ProtocolInfo{
		MIMEType: media.MIMEType(name), Profile: profile(name, info), Seek: upnp.SeekBytes, Image: media.KindOf(name) == media.Photo,
	}
}

// profiles lists every media profile that we ever claim.
var profiles = []struct{ mimeType, name string }{
	{"image/jpeg", thumbnail}, {"image/jpeg", small}, {"image/jpeg", medium}, {"image/jpeg", "JPEG_LRG"},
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
			return thumbnail
		case fits(640, 480):
			return small
		case fits(1024, 768):
			return medium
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

// fileID reads the name at the end of one of our addresses. The extension is
// only there because some devices go by it.
func fileID(name string) (objectID, bool) {
	id, _, _ := strings.Cut(name, ".")
	return parseID(id)
}

// negotiate checks what a device asks of a file and adds the DLNA headers. It
// answers and returns false if it can't be done.
//
// Header.Set would change the case of the names, and some devices care.
func negotiate(w http.ResponseWriter, r *http.Request, p upnp.ProtocolInfo) bool {
	if v := r.Header.Get("getcontentFeatures.dlna.org"); v != "" && v != "1" {
		http.Error(w, "getcontentFeatures.dlna.org must be 1", http.StatusBadRequest)
		return false
	}
	mode := p.Mode()
	switch asked := r.Header.Get("transferMode.dlna.org"); {
	case asked == "":
	case strings.EqualFold(asked, upnp.Background):
		mode = upnp.Background
	case !strings.EqualFold(asked, mode):
		http.Error(w, "that transfer mode isn't for this kind of file", http.StatusNotAcceptable)
		return false
	}
	// We can only move around in an original by bytes, as we say in its
	// protocolInfo. Sending the start instead would confuse the device.
	if r.Header.Get("Range") == "" && (r.Header.Get("TimeSeekRange.dlna.org") != "" || r.Header.Get("PlaySpeed.dlna.org") != "") {
		http.Error(w, "use Range to seek", http.StatusNotAcceptable)
		return false
	}
	h := w.Header()
	h["transferMode.dlna.org"] = []string{mode}
	h["contentFeatures.dlna.org"] = []string{p.Features()}
	return true
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	id, ok := fileID(r.PathValue("name"))
	if !ok || id.what != 'i' {
		http.NotFound(w, r)
		return
	}
	lib, f, info, err := s.Library.ItemFile(r.Context(), id.key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !negotiate(w, r, original(f.Path, info)) {
		return
	}
	if err := stream.File(w, r, lib.Root, f.Path); err != nil {
		s.fail(w, r, err)
	}
}

func (s *Server) art(w http.ResponseWriter, r *http.Request) {
	size, known := sizes[r.PathValue("size")]
	id, ok := fileID(r.PathValue("name"))
	if !known || !ok || id.what == 'l' {
		http.NotFound(w, r)
		return
	}
	items := []int64{id.key}
	if id.what == 'c' {
		var err error
		if items, err = s.Library.Representatives(r.Context(), id.key); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if !negotiate(w, r, scaled(r.PathValue("size"))) {
		return
	}
	for _, item := range items {
		lib, f, info, err := s.Library.ItemFile(r.Context(), item)
		if err == nil {
			err = stream.Artwork(w, r, s.Artwork, lib.Root, f, info, size)
		}
		if err == nil {
			return
		}
		if !errors.Is(err, artwork.ErrNone) {
			s.fail(w, r, err)
			return
		}
	}
	s.fail(w, r, artwork.ErrNone)
}

// fail answers a request for a file that can't be sent.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	delete(w.Header(), "transferMode.dlna.org")
	delete(w.Header(), "contentFeatures.dlna.org")
	switch {
	case r.Context().Err() != nil: // the device has gone
	case errors.Is(err, store.ErrNotFound), errors.Is(err, stream.ErrGone), errors.Is(err, artwork.ErrNone):
		s.Log.Debug("nothing to send to a device", "path", r.URL.Path, "error", err)
		http.NotFound(w, r)
	default:
		s.Log.Error("couldn't send a file to a device", "path", r.URL.Path, "error", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
	}
}

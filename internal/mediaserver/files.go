package mediaserver

import (
	"errors"
	"net"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// urls makes addresses that a device can use.
type urls struct {
	base    string
	profile *device.Profile
	// captions are the ways to mention subtitles to it, or nil for none.
	captions *upnp.CaptionForms
}

// urlsFor uses the address that the device reached us by, which is sure to
// work for it. The Host header can't be trusted for that.
func (s *Server) urlsFor(r *http.Request) urls {
	addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if addr == nil {
		return urls{profile: visitor(r).Profile}
	}
	u := urls{base: "http://" + addr.String(), profile: visitor(r).Profile} // NOSONAR: DLNA has no HTTPS
	if s.Subtitles != nil {
		forms := captionForms(u.profile)
		u.captions = &forms
	}
	return u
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

// itemObject describes an item. outputs are what it could be converted to.
func (s *Server) itemObject(i store.SharedItem, parent string, u urls, outputs []string) upnp.Object {
	id := objectID{'i', i.ID, ""}.String()
	o := upnp.Object{
		ID: id, ParentID: parent, Title: i.Title, Class: upnp.Class(i.Kind),
		Artist: i.Artist, AlbumArtist: i.AlbumArtist, Album: i.Album, Track: i.Track, Date: i.Date(),
	}
	original := upnp.OriginalResource(u.base+"/media/"+id+strings.ToLower(path.Ext(i.Path)), i.Path, i.Size, i.Info)
	original.Duration, original.MIMEType = i.Duration, u.profile.MIMEType(original.MIMEType)
	o.Resources = []upnp.Resource{original}
	if i.Kind != media.Photo {
		if plan, _, first, ok := alternative(u.profile, i.Kind, i.Path, i.Info, s.copyOf(i.Copy), outputs); ok {
			var other upnp.Resource
			if plan.Method == playback.Prepared {
				other = upnp.PreparedResource(u.base+preparedPath+id+path.Ext(i.Copy.Name), i.Copy.Name, i.Copy.Size, i.Copy.Info)
			} else {
				other = upnp.ConvertedResource(u.base+"/converted/"+id+media.Extension(plan.Container), plan, i.Duration)
			}
			other.MIMEType = u.profile.MIMEType(other.MIMEType)
			// Many devices only try the first.
			if o.Resources = append(o.Resources, other); first {
				o.Resources[0], o.Resources[1] = o.Resources[1], o.Resources[0]
			}
		}
		if u.captions != nil && i.Kind == media.Video {
			o.CaptionForms = *u.captions
			for _, track := range offered(i.Subtitles) {
				o.Captions = append(o.Captions, upnp.Caption{URL: u.subtitle(i.ID, track)})
			}
		}
		_, cover := i.Info.CoverStream()
		if i.Kind == media.Video || cover || i.Picture {
			o.Art = u.art(id)
		}
		return o
	}
	// Devices that can't show the original, or not at that size, can have a
	// JPEG instead.
	o.Resources[0].Duration, o.Resources[0].BitRate = 0, 0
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
	// We can only move around in an original by bytes, as we say in its
	// protocolInfo. Sending the start instead would confuse the device.
	if r.Header.Get("Range") == "" && (r.Header.Get("TimeSeekRange.dlna.org") != "" || r.Header.Get("PlaySpeed.dlna.org") != "") {
		http.Error(w, "use Range to seek", http.StatusNotAcceptable)
		return false
	}
	return agree(w, r, p)
}

// agree is the part of negotiate that's the same for what's converted.
func agree(w http.ResponseWriter, r *http.Request, p upnp.ProtocolInfo) bool {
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
	if !negotiate(w, r, upnp.Original(f.Path, info)) {
		return
	}
	if u := s.urlsFor(r); u.captions != nil {
		if tracks := offered(f.Subtitles); len(tracks) > 0 {
			mentionCaption(w, r, u.subtitle(id.key, tracks[0]))
		}
	}
	if r.Method == http.MethodGet {
		defer s.Uses.Begin(filepath.Join(lib.Root, filepath.FromSlash(f.Path)), "played by "+inSentence(visitor(r).Name))()
	}
	if err := stream.FileAs(w, r, lib.Root, f.Path, visitor(r).Profile.MIMEType(media.MIMEType(f.Path))); err != nil {
		s.fail(w, r, err)
	}
}

// inSentence returns the name of a device as it is in the middle of a
// sentence.
func inSentence(name string) string {
	if rest, ok := strings.CutPrefix(name, "A device at "); ok {
		return "a device at " + rest
	}
	return name
}

// clientName returns the address of a device.
func clientName(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "an unknown address"
	}
	return host
}

// CastPath is where the files are that users play on devices. What follows is
// a token, then a slash, and then CastFile or CastPicture. So the token is like
// a folder, and can hold other files that go with it.
const (
	CastPath    = "/cast/"
	CastPicture = "art.jpg"
	// CastPlaylist is for something that's converted to HLS. The parts that it
	// lists are beside it.
	CastPlaylist = "index.m3u8"
)

// Cast is something that a user plays on a device.
type Cast struct {
	ID      string // the same until the user plays something else there
	Device  string // its name
	Item    store.Item
	Library store.Library
	File    store.File
	Info    *media.Info
	// Plan says how to convert it, and Start from where. Without a plan, it's
	// sent as it is. Job is the ID of the conversion.
	Plan  *playback.Decision
	Start time.Duration
	Job   string
	// Copy is what's sent instead of the file, if it was prepared beforehand.
	Copy *store.Copy
	// Subtitle is the track of text that goes beside it, or nil.
	Subtitle *media.Subtitle
	// Profile is that of the device that it's for. It was told what kind of
	// file to expect, whatever part of it fetches that. It may be nil.
	Profile *device.Profile
}

func (c Cast) mimeType(usual string) string {
	if c.Profile == nil {
		return usual
	}
	return c.Profile.MIMEType(usual)
}

// Owner identifies whoever plays it to the converter.
func (c Cast) Owner() string { return "cast:" + c.ID }

// Request returns what to ask of the converter. Asking the same again joins in
// with what is there.
func (c Cast) Request() transcode.Request {
	return transcode.Request{
		Owner:  transcode.Owner{ID: c.Owner(), Name: c.Device, Jobs: 1, Keep: true},
		Source: transcode.Source{ItemID: c.Item.ID, Title: c.Item.Title, Root: c.Library.Root, Path: c.File.Path, Info: c.Info},
		Plan:   *c.Plan, Start: c.Start,
	}
}

// Name returns what to call the file. The extension is only there because some
// devices go by it.
func (c Cast) Name() string {
	if c.Plan != nil {
		if c.Plan.Container == media.HLS {
			return CastPlaylist
		}
		return "converted" + media.Extension(c.Plan.Container)
	}
	if c.Copy != nil {
		return "prepared" + path.Ext(c.Copy.Name)
	}
	return CastFile(c.File.Path)
}

// CastFile returns the name to use for a file. The extension is only there
// because some devices go by it.
func CastFile(name string) string { return "media" + strings.ToLower(path.Ext(name)) }

// cast sends a file that a user is playing on a device.
func (s *Server) cast(w http.ResponseWriter, r *http.Request) {
	c, err := s.Cast(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	openToPages(w.Header())
	name := r.PathValue("name")
	if name == c.Name() && c.Subtitle != nil && s.Subtitles != nil {
		mentionCaption(w, r, s.urlsFor(r).base+CastPath+r.PathValue("token")+"/"+CastSubtitles)
	}
	switch {
	case (name == c.Name() || hlsPart(name)) && c.Plan != nil && c.Plan.Container == media.HLS:
		err = s.castHLS(w, r, c, name)
	case name == c.Name() && c.Plan != nil:
		s.play(w, r, c.Request(), c.Item.Duration, c.mimeType)
	case name == c.Name() && c.Copy != nil:
		if !negotiate(w, r, upnp.Prepared(c.Copy.Name, c.Copy.Info)) {
			return
		}
		err = s.sendCopy(w, r, c.Copy, c.mimeType)
	case name == c.Name():
		if !negotiate(w, r, upnp.Original(c.File.Path, c.Info)) {
			return
		}
		err = stream.FileAs(w, r, c.Library.Root, c.File.Path, c.mimeType(media.MIMEType(c.File.Path)))
	case name == CastPicture:
		if !negotiate(w, r, scaled(small)) {
			return
		}
		err = stream.Artwork(w, r, s.Artwork, s.ChosenPicture, c.Library.Root, c.File, c.Info, sizes[small])
	case (name == CastSubtitles || name == CastWebVTT) && c.Subtitle != nil && s.Subtitles != nil:
		err = s.castSubtitles(w, r, c, name == CastWebVTT)
	default:
		err = store.ErrNotFound
	}
	if err != nil {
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
	var err error
	switch id.what {
	case 'c':
		items, err = s.Library.Representatives(r.Context(), id.key)
	case 'p':
		items, err = s.Library.PlaylistRepresentatives(r.Context(), id.key)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !negotiate(w, r, scaled(r.PathValue("size"))) {
		return
	}
	if id.what == 'c' {
		poster, err := s.Library.Poster(r.Context(), id.key, items)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if poster != "" && stream.Online(w, r, s.Artwork, poster, size) == nil {
			return
		}
	}
	for _, item := range items {
		lib, f, info, err := s.Library.ItemFile(r.Context(), item)
		if err == nil {
			err = stream.Artwork(w, r, s.Artwork, s.Library.Picture, lib.Root, f, info, size)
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
	delete(w.Header(), "TimeSeekRange.dlna.org")
	delete(w.Header(), captionHeader)
	switch {
	case r.Context().Err() != nil: // the device has gone
	case busy(w, err):
		s.Log.Info("can't convert something for a device", "path", loggable(r), "error", err)
	case errors.Is(err, subtitle.ErrStopping):
		w.Header().Set("Retry-After", "60")
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, stream.ErrGone), errors.Is(err, artwork.ErrNone), errors.Is(err, subtitle.ErrNothing):
		s.Log.Debug("nothing to send to a device", "path", loggable(r), "error", err)
		http.NotFound(w, r)
	default:
		s.Log.Error("couldn't send a file to a device", "path", loggable(r), "error", err)
		http.Error(w, "something went wrong", http.StatusInternalServerError)
	}
}

package mediaserver

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// openToPages lets a web page from anywhere have what it's about to be sent. A
// Chromecast plays things in one, from Google, and so do some FCast receivers,
// from a file of their own.
//
// Only what's at an address with a valid token may have this. Whoever knows
// that may have the file anyway. Everything else here stays closed to pages, or
// any website could look through a visitor's libraries.
func openToPages(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin") // instead of same-origin, from protect
}

// castOptions answers a page's browser, which asks before it asks for part of a
// file.
func (s *Server) castOptions(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Cast(r.Context(), r.PathValue("token")); err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	openToPages(h)
	h.Set("Access-Control-Allow-Methods", "GET, HEAD")
	h.Set("Access-Control-Allow-Headers", "Accept-Encoding, Content-Type, Range") // as Google's documents ask for
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// hlsPart reports whether a name is like those in our playlists.
func hlsPart(name string) bool {
	return strings.HasSuffix(name, ".m4s") || (strings.HasPrefix(name, "start-") && strings.HasSuffix(name, ".mp4"))
}

// castHLS sends the playlist of something that's being converted for a device,
// or a part of it. The conversion was started before the device was told.
func (s *Server) castHLS(w http.ResponseWriter, r *http.Request, c Cast, name string) (err error) {
	defer func() {
		// Unlike a TV that browses, a player should give up on this.
		if errors.Is(err, transcode.ErrNotFound) {
			err = store.ErrNotFound
		}
	}()
	job, err := s.Convert.Find(c.Job)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store") // it's gone from here before long
	if name == CastPlaylist {
		list, err := job.Playlist(r.Context())
		if err != nil {
			return err
		}
		h.Set("Content-Type", media.PlaylistType)
		_, _ = w.Write(list)
		return nil
	}
	part, err := job.Segment(name)
	if err != nil {
		return err
	}
	defer part.Close()
	h.Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "", time.Time{}, part)
	return nil
}

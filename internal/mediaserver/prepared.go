package mediaserver

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// preparedPath is where the copies of shared films are. An address has the ID
// of the film and not that of the copy, as devices remember it.
const preparedPath = "/prepared/"

// watchedFor is how long a device has to be sent a film for before that counts
// as playing it. Many only look at the start of each one in a list.
const watchedFor = time.Minute

// Copies is what a prepared.Manager does for us. It's only ever given what
// store.Shared or a valid token led to.
type Copies interface {
	// Usable returns what to tell playback.Decide about a copy, or nil.
	Usable(*store.Copy) *playback.Copy
	// Send answers a request with a copy.
	Send(w http.ResponseWriter, r *http.Request, c *store.Copy, named func(string) string) error
	// Played says that a copy is being played.
	Played(context.Context, *store.Copy)
	// Missed says that a film is being converted, for want of a copy.
	Missed(context.Context, store.File, playback.Media, playback.Capabilities, playback.Preferences)
}

func (s *Server) copyOf(c *store.Copy) *playback.Copy {
	if s.Copies == nil || c == nil {
		return nil
	}
	return s.Copies.Usable(c)
}

// prepared sends the copy of a film to a device that found it by browsing.
func (s *Server) prepared(w http.ResponseWriter, r *http.Request) {
	id, ok := fileID(r.PathValue("name"))
	if !ok || id.what != 'i' {
		http.NotFound(w, r)
		return
	}
	lib, f, _, err := s.Library.ItemFile(r.Context(), id.key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.Copies == nil || f.Copy == nil {
		http.NotFound(w, r) // the list that has this address is out of date, which we've said
		return
	}
	if s.Copies.Usable(f.Copy) == nil {
		// Its drive isn't there. A device may remember that something wasn't
		// found, so don't say that.
		w.Header().Set("Retry-After", "60")
		http.Error(w, "it isn't available just now", http.StatusServiceUnavailable)
		return
	}
	if !negotiate(w, r, upnp.Prepared(f.Copy.Name, f.Copy.Info)) {
		return
	}
	if u := s.urlsFor(r); u.captions != nil {
		if tracks := offered(f.Subtitles); len(tracks) > 0 {
			mentionCaption(w, r, u.subtitle(id.key, tracks[0]))
		}
	}
	who := visitor(r)
	if r.Method == http.MethodGet {
		by := "played by " + inSentence(who.Name)
		defer s.Uses.Begin(filepath.Join(lib.Root, filepath.FromSlash(f.Path)), by)()
		defer s.Uses.Begin(filepath.Join(f.Copy.Folder, f.Copy.Name), by)()
	}
	if err := s.sendCopy(w, r, f.Copy, who.Profile.MIMEType); err != nil {
		s.fail(w, r, err)
	}
}

func (s *Server) sendCopy(w http.ResponseWriter, r *http.Request, c *store.Copy, named func(string) string) error {
	if s.Copies == nil {
		return store.ErrNotFound
	}
	if r.Method == http.MethodGet {
		s.Copies.Played(r.Context(), c)
	}
	return s.Copies.Send(w, r, c, named)
}

// watched calls do once a device has been sent something for a while. Call the
// result when that has ended.
func (s *Server) watched(ctx context.Context, do func(context.Context)) (end func()) {
	wait := s.watchedFor
	if wait == 0 {
		wait = watchedFor
	}
	timer := time.AfterFunc(wait, func() {
		if ctx.Err() == nil {
			do(ctx)
		}
	})
	return func() { timer.Stop() }
}

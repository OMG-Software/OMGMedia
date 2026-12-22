package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// PublishOnline tells browsers that there's news about pictures from the
// internet, and whether any thing has another picture now. It's meant for
// online.Manager's Changed.
func (s *Server) PublishOnline(pictures bool) {
	s.Events.Publish(events.Event{Type: "online", Data: struct{}{}})
	if pictures { // which everyone hears, guests included
		s.Events.Publish(events.Event{Type: itemsChanged, Data: itemsJSON{Pictures: true}})
	}
}

const noPhotosOnline = "Photos don't get pictures from the internet."

// onlineCountsJSON counts the films, series and albums in a library that have no
// picture of their own, by what came of looking for one.
type onlineCountsJSON struct {
	ID      int64 `json:"id"`
	Found   int   `json:"found"`
	None    int   `json:"none"`     // there's none, or it isn't certain which it is
	Refused int   `json:"refused"`  // by a user
	Failed  int   `json:"failed"`   // tried again later
	Waiting int   `json:"waiting"`  // to be looked for
	NeedKey int   `json:"need_key"` // films, which can't be looked for without a key
}

// online says how it's going with pictures from the internet.
func (s *Server) online(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	counts, err := s.Store.OnlineCounts(r.Context())
	if err != nil {
		return err
	}
	st := s.Online.Status()
	libraries := []*onlineCountsJSON{}
	for _, c := range counts { // in order of the libraries
		if n := len(libraries); n == 0 || libraries[n-1].ID != c.LibraryID {
			libraries = append(libraries, &onlineCountsJSON{ID: c.LibraryID})
		}
		l := libraries[len(libraries)-1]
		switch c.State {
		case store.OnlineFound:
			l.Found += c.Count
		case store.OnlineNone, store.OnlineUnsure:
			l.None += c.Count
		case store.OnlineRefused:
			l.Refused += c.Count
		case store.OnlineFailed:
			l.Failed += c.Count
		case store.OnlineWaiting:
			if c.Kind == store.OnlineFilm && !st.Key {
				l.NeedKey += c.Count
			} else {
				l.Waiting += c.Count
			}
		}
	}
	return send(w, http.StatusOK, struct {
		Key       bool                `json:"key"` // whether there's one for TMDB, which is never shown
		Problems  []string            `json:"problems"`
		Libraries []*onlineCountsJSON `json:"libraries"`
	}{st.Key, append([]string{}, st.Problems...), libraries})
}

// setOnlineKey tests a key for TMDB, and keeps it.
func (s *Server) setOnlineKey(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Key string `json:"key"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if err := s.Online.SetKey(r.Context(), in.Key); err != nil {
		return err
	}
	return done(w)
}

func (s *Server) removeOnlineKey(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if err := s.Online.RemoveKey(context.WithoutCancel(r.Context())); err != nil {
		return err
	}
	return done(w)
}

// lookAgain looks again for everything in a library that wasn't found.
func (s *Server) lookAgain(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	if err := s.Online.AgainFor(r.Context(), lib.ID); err != nil {
		return err
	}
	return done(w)
}

// question finds what was asked about an item or a container.
func (s *Server) question(r *http.Request, container bool) (store.OnlineQuestion, error) {
	id, err := pathID(r)
	if err != nil {
		return store.OnlineQuestion{}, err
	}
	if container {
		return s.Store.OnlineQuestionOf(r.Context(), 0, id)
	}
	return s.Store.OnlineQuestionOf(r.Context(), id, 0)
}

// onlineRoute makes a handler for items, and one for containers.
func onlineRoute(h func(http.ResponseWriter, *http.Request, bool) error, container bool) func(http.ResponseWriter, *http.Request, auth.Session) error {
	return func(w http.ResponseWriter, r *http.Request, _ auth.Session) error { return h(w, r, container) }
}

// onlinePicture says what came of looking for a picture. For a song, that's the
// cover of its album. The state is empty if nobody has looked for one.
func (s *Server) onlinePicture(w http.ResponseWriter, r *http.Request, container bool) error {
	q, err := s.question(r, container)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return send(w, http.StatusOK, struct {
		State   store.OnlineState `json:"state"`
		Kind    store.OnlineKind  `json:"kind"`
		Picture bool              `json:"picture"` // whether there's one now
		Error   string            `json:"error"`
		NeedKey bool              `json:"need_key"`
	}{q.State, q.Kind, q.Hash != "", q.Error, q.Kind == store.OnlineFilm && !s.Online.Status().Key})
}

// refusePicture says that a picture from the internet is of something else.
func (s *Server) refusePicture(w http.ResponseWriter, r *http.Request, container bool) error {
	q, err := s.question(r, container)
	if err == nil {
		err = s.Online.Refuse(r.Context(), q.ID)
	}
	if err != nil {
		return err
	}
	return done(w)
}

func (s *Server) findPicture(w http.ResponseWriter, r *http.Request, container bool) error {
	q, err := s.question(r, container)
	if err == nil {
		err = s.Online.Again(r.Context(), q.ID)
	}
	if err != nil {
		return err
	}
	return done(w)
}

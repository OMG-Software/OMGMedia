package api

import (
	"net/http"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// apiPath is what the path of every route starts with, apart from /healthz.
const apiPath = "/api/v1"

// guestMay checks that what a request is about is public. Handler lists the
// routes that guests may use, and this has to know every kind of ID in those,
// or they get nothing. It says that private things don't exist, as with those
// that really don't.
func (s *Server) guestMay(r *http.Request) error {
	_, path, _ := strings.Cut(r.Pattern, apiPath+"/")
	what, rest, _ := strings.Cut(path, "/")
	if !strings.HasPrefix(rest, "{id}") {
		if strings.Contains(rest, "{id}") {
			return store.ErrNotFound
		}
		return nil // it isn't about anything in particular
	}
	var public bool
	var err error
	if what == "streams" {
		job, err := s.Convert.Find(r.PathValue("id"))
		if err != nil {
			return err
		}
		public, err = s.Store.PublicItem(r.Context(), job.ItemID())
		if err != nil {
			return err
		}
	} else {
		var id int64
		if id, err = pathID(r); err != nil {
			return err
		}
		switch what {
		case "libraries":
			public, err = s.Store.PublicLibrary(r.Context(), id)
		case "containers":
			public, err = s.Store.PublicContainer(r.Context(), id)
		case "items":
			public, err = s.Store.PublicItem(r.Context(), id)
		}
	}
	if err == nil && !public {
		err = store.ErrNotFound
	}
	return err
}

// guestNews reports whether a guest may hear of an event. What others play, and
// on which device, is none of their business.
func (s *Server) guestNews(r *http.Request, e events.Event) (bool, error) {
	switch data := e.Data.(type) {
	case scanJSON:
		return s.Store.PublicLibrary(r.Context(), data.LibraryID)
	default:
		return e.Type == itemsChanged, nil // which says nothing about them
	}
}

type guestsJSON struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) guests(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	on, err := s.Store.GuestAccess(r.Context())
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, guestsJSON{on})
}

func (s *Server) setGuests(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return invalid("Say whether guest access is enabled.")
	}
	if err := s.Store.SetGuestAccess(r.Context(), *in.Enabled); err != nil {
		return err
	}
	s.Log.Info("guest access changed", "enabled", *in.Enabled, "admin", who.User.Name)
	s.PublishItems() // so that the pages of guests look again, and find that they can't
	return send(w, http.StatusOK, guestsJSON{*in.Enabled})
}

// beGuest lets someone whose login has run out go on without one.
func (s *Server) beGuest(w http.ResponseWriter, r *http.Request) error {
	session, err := s.Auth.Guest(r.Context())
	if err != nil {
		return err
	}
	setCookie(w, r, "", 0)
	return send(w, http.StatusOK, toUser(session.User))
}

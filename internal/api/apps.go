package api

import (
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// appJSON is an app password. What the password itself is, nobody gets to see
// a second time.
type appJSON struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created"`           // Unix seconds
	Used    int64  `json:"used,omitempty"`    // to within an hour
	UsedBy  string `json:"used_by,omitempty"` // what the app calls itself
	Works   bool   `json:"works"`             // it doesn't once the server has lost its key
}

func (s *Server) toApp(p store.AppPassword) appJSON {
	out := appJSON{ID: p.ID, Name: p.Name, Created: p.Created.Unix(), UsedBy: p.UsedBy, Works: s.Apps.Works(p)}
	if !p.Used.IsZero() {
		out.Used = p.Used.Unix()
	}
	return out
}

func (s *Server) apps(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	all, err := s.Store.AppPasswords(r.Context(), who.User.ID)
	if err != nil {
		return err
	}
	addresses := []string{}
	if s.Addresses != nil {
		addresses = append(addresses, s.Addresses()...)
	}
	return send(w, http.StatusOK, struct {
		Apps []appJSON `json:"apps"`
		// Addresses are what the server can be reached at from elsewhere on the
		// network, for a browser that's on the same machine.
		Addresses []string `json:"addresses"`
	}{convert(all, s.toApp), addresses})
}

func (s *Server) addApp(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	password, p, err := s.Apps.Add(r.Context(), who.User.ID, in.Name)
	if err != nil {
		return err
	}
	s.PublishApps(who.User.ID)
	return send(w, http.StatusCreated, struct {
		appJSON
		Password string `json:"password"`
	}{s.toApp(p), password})
}

func (s *Server) removeApp(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteAppPassword(r.Context(), who.User.ID, id); err != nil {
		return err
	}
	if s.Music != nil {
		s.Music.Disconnect(id)
	}
	s.PublishApps(who.User.ID)
	return done(w)
}

// PublishApps tells a user's browsers that there's something new about their
// app passwords, and PublishStars that they gave or took stars. Both are meant
// for a subsonic.Server.
func (s *Server) PublishApps(userID int64) {
	s.Events.Publish(events.Event{Type: "apps", UserID: userID, Data: struct{}{}})
}

func (s *Server) PublishStars(userID int64) {
	s.Events.Publish(events.Event{Type: "stars", UserID: userID, Data: struct{}{}})
}

func (s *Server) starItem(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	return s.star(w, r, who, func(id int64) ([]int64, []int64) { return []int64{id}, nil })
}

func (s *Server) starContainer(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	return s.star(w, r, who, func(id int64) ([]int64, []int64) { return nil, []int64{id} })
}

// star gives something a star or takes it away. what puts its ID with those of
// items, or with those of containers.
func (s *Server) star(w http.ResponseWriter, r *http.Request, who auth.Session, what func(int64) (items, containers []int64)) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Starred bool `json:"starred"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	items, containers := what(id)
	if err := s.Store.SetStars(r.Context(), who.User.ID, items, containers, in.Starred); err != nil {
		return err
	}
	s.PublishStars(who.User.ID)
	return done(w)
}

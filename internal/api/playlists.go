package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

type playlistJSON struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Owner  string `json:"owner"`
	Mine   bool   `json:"mine"`   // only the owner can change it
	Shared bool   `json:"shared"` // with every user, and with devices
	Items  int    `json:"items"`  // that can be played now
}

func toPlaylist(p store.Playlist, who auth.Session) playlistJSON {
	return playlistJSON{p.ID, p.Name, p.Owner, p.OwnerID == who.User.ID, p.Shared, p.Items}
}

// playlistIn finds the playlist in a request, if this user can play it.
// Others' private ones don't exist as far as they're told.
func (s *Server) playlistIn(r *http.Request, who auth.Session) (store.Playlist, error) {
	id, err := pathID(r)
	if err != nil {
		return store.Playlist{}, err
	}
	return s.Store.Playlist(r.Context(), who.User.ID, id)
}

// ownPlaylist finds the playlist in a request, if this user can change it.
func (s *Server) ownPlaylist(r *http.Request, who auth.Session) (store.Playlist, error) {
	p, err := s.playlistIn(r, who)
	if err == nil && p.OwnerID != who.User.ID {
		return p, &requestError{http.StatusForbidden, "not_yours", "Only " + p.Owner + " can change that playlist."}
	}
	return p, err
}

// publishPlaylist tells the browsers of those who can see a playlist that it
// has changed.
func (s *Server) publishPlaylist(p store.Playlist, everyone bool) {
	e := events.Event{Type: "playlist", UserID: p.OwnerID, Data: map[string]int64{"playlist_id": p.ID}}
	if everyone {
		e.UserID = 0
	}
	s.Events.Publish(e)
}

func playlistName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 100 {
		return "", invalid("Give the playlist a name of up to 100 characters.")
	}
	return name, nil
}

func (s *Server) playlists(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	all, err := s.Store.Playlists(r.Context(), who.User.ID)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string][]playlistJSON{
		"playlists": convert(all, func(p store.Playlist) playlistJSON { return toPlaylist(p, who) }),
	})
}

func (s *Server) sendPlaylist(w http.ResponseWriter, r *http.Request, who auth.Session, status int, id int64) error {
	p, err := s.Store.Playlist(r.Context(), who.User.ID, id)
	if err != nil {
		return err
	}
	return send(w, status, toPlaylist(p, who))
}

func (s *Server) addPlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Name string `json:"name"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	name, err := playlistName(in.Name)
	if err != nil {
		return err
	}
	id, err := s.Store.AddPlaylist(r.Context(), who.User.ID, name)
	if err != nil {
		return err
	}
	s.publishPlaylist(store.Playlist{ID: id, OwnerID: who.User.ID}, false)
	return s.sendPlaylist(w, r, who, http.StatusCreated, id)
}

func (s *Server) playlist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.playlistIn(r, who)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, toPlaylist(p, who))
}

func (s *Server) updatePlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.ownPlaylist(r, who)
	if err != nil {
		return err
	}
	var in struct {
		Name   *string `json:"name"`
		Shared *bool   `json:"shared"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	before := p.Shared
	if in.Name != nil {
		if p.Name, err = playlistName(*in.Name); err != nil {
			return err
		}
	}
	if in.Shared != nil {
		p.Shared = *in.Shared
	}
	if err := s.Store.UpdatePlaylist(r.Context(), p); err != nil {
		return err
	}
	s.publishPlaylist(p, before || p.Shared)
	return s.sendPlaylist(w, r, who, http.StatusOK, p.ID)
}

func (s *Server) deletePlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.ownPlaylist(r, who)
	if err != nil {
		return err
	}
	if err := s.Store.DeletePlaylist(r.Context(), p.ID); err != nil {
		return err
	}
	s.publishPlaylist(p, p.Shared)
	return done(w)
}

// shuffled returns the seed of the random order that a list is wanted in, or
// nil for its own order.
func shuffled(r *http.Request) (*int64, error) {
	text := r.URL.Query().Get("shuffle")
	if text == "" {
		return nil, nil
	}
	seed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return nil, invalid("shuffle must be a whole number.")
	}
	return &seed, nil
}

func (s *Server) playlistItems(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	list, err := s.playlistIn(r, who)
	if err != nil {
		return err
	}
	p, err := page(r)
	if err != nil {
		return err
	}
	seed, err := shuffled(r)
	if err != nil {
		return err
	}
	l, err := s.Store.PlaylistItems(r.Context(), list.ID, seed, p)
	if err != nil {
		return err
	}
	return s.sendList(w, r, who, l)
}

func (s *Server) addToPlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.ownPlaylist(r, who)
	if err != nil {
		return err
	}
	var in struct {
		ItemIDs     []int64 `json:"item_ids"`
		ContainerID int64   `json:"container_id"` // everything in it, such as an album
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	items := in.ItemIDs
	if in.ContainerID != 0 {
		inside, err := s.Store.ItemsInside(r.Context(), in.ContainerID, store.MaxEntries+1)
		if err != nil {
			return err
		}
		items = append(items, inside...)
	}
	if len(items) == 0 {
		return invalid("Say what to add, with item_ids or container_id.")
	}
	added, err := s.Store.AddToPlaylist(r.Context(), p.ID, items)
	if err != nil {
		return err
	}
	s.publishPlaylist(p, p.Shared)
	return send(w, http.StatusOK, map[string]int{"added": added})
}

// removeFromPlaylist takes entries out. Items may be there more than once, so
// they're not what's asked for.
func (s *Server) removeFromPlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.ownPlaylist(r, who)
	if err != nil {
		return err
	}
	var in struct {
		Entries []int64 `json:"entries"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if err := s.Store.RemoveFromPlaylist(r.Context(), p.ID, in.Entries); err != nil {
		return err
	}
	s.publishPlaylist(p, p.Shared)
	return done(w)
}

func (s *Server) moveInPlaylist(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.ownPlaylist(r, who)
	if err != nil {
		return err
	}
	var in struct {
		Entry  int64 `json:"entry"`
		Before int64 `json:"before"` // another entry, or 0 for the end
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if err := s.Store.MoveInPlaylist(r.Context(), p.ID, in.Entry, in.Before); err != nil {
		return err
	}
	s.publishPlaylist(p, p.Shared)
	return done(w)
}

func (s *Server) playlistArtwork(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	p, err := s.playlistIn(r, who)
	if err != nil {
		return err
	}
	items, err := s.Store.PlaylistRepresentatives(r.Context(), p.ID)
	if err != nil {
		return err
	}
	return s.firstArtwork(w, r, items)
}

// firstArtwork answers with the first picture that any of some items has.
func (s *Server) firstArtwork(w http.ResponseWriter, r *http.Request, items []int64) error {
	for _, item := range items {
		if err := s.sendArtwork(w, r, item); !errors.Is(err, artwork.ErrNone) {
			return err
		}
	}
	return artwork.ErrNone
}

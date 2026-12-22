package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// PublishPrepared tells browsers that something about the prepared copies has
// changed, besides how far one has got. It's meant for prepared.Manager's
// Changed.
func (s *Server) PublishPrepared() {
	s.Events.Publish(events.Event{Type: "prepared", Data: struct{}{}})
}

// itemCopy sends the prepared copy of a film. Its ID is in the address, so that
// a browser never puts two of them together.
func (s *Server) itemCopy(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	lib, f, _, err := s.itemFile(r)
	if err != nil {
		return err
	}
	if f.Copy == nil || strconv.FormatInt(f.Copy.ID, 10) != r.PathValue("copy") {
		return store.ErrNotFound
	}
	if r.Method == http.MethodGet {
		defer s.Uses.Begin(fullPath(lib, f), playedBy(who))()
		defer s.Uses.Begin(prepared.Path(f.Copy), playedBy(who))()
		s.Copies.Played(r.Context(), f.Copy)
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return s.Copies.Send(w, r, f.Copy, nil)
}

type makingJSON struct {
	ItemID   int64         `json:"item_id"`
	Title    string        `json:"title"`
	Step     prepared.Step `json:"step"`
	Reached  float64       `json:"reached"`  // the place in the film, in seconds
	Duration float64       `json:"duration"` // of the film
	Speed    float64       `json:"speed"`    // times as fast as playing, or 0 if it's not known yet
}

func toMaking(m *prepared.Making) *makingJSON {
	if m == nil {
		return nil
	}
	return &makingJSON{m.ItemID, m.Title, m.Step, m.Reached.Seconds(), m.Duration.Seconds(), m.Speed}
}

// copies says how things are with the prepared copies.
func (s *Server) copies(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	st, err := s.Copies.Status(r.Context())
	if err != nil {
		return err
	}
	var free *int64
	if st.Free >= 0 {
		free = &st.Free
	}
	return send(w, http.StatusOK, struct {
		On      bool        `json:"on"` // whether any are made
		Folder  string      `json:"folder"`
		Problem string      `json:"problem"` // why the folder can't be used, or ""
		Limit   int64       `json:"limit"`   // bytes, as are the others
		Used    int64       `json:"used"`
		Free    *int64      `json:"free"` // on the drive, for copies; null if that isn't known
		Ready   int         `json:"ready"`
		Waiting int         `json:"waiting"`
		Failed  int         `json:"failed"`
		Making  *makingJSON `json:"making"` // or null
	}{st.On, st.Folder, st.Problem, st.Limit, st.Used, free, st.Ready, st.Waiting, st.Failed, toMaking(st.Making)})
}

// copyJSON is about the copy of a film, which needn't be there.
type copyJSON struct {
	State store.PreparedState `json:"state"`
	Error string              `json:"error,omitempty"` // why it failed
	Note  string              `json:"note,omitempty"`  // why it can't be made for now
	Size  int64               `json:"size,omitempty"`
	Made  string              `json:"made,omitempty"`
	// Played is when it was last played, if it ever was.
	Played string      `json:"played,omitempty"`
	Making *makingJSON `json:"making,omitempty"`
}

func (s *Server) toCopy(p store.Prepared) copyJSON {
	out := copyJSON{State: p.State, Error: strings.ToValidUTF8(p.Error, "\uFFFD"), Size: p.Size}
	if p.State == store.CopyWaiting {
		out.Note, out.Making = s.Copies.Note(p.ID), toMaking(s.Copies.Progress(p.ID))
	}
	if !p.Made.IsZero() {
		out.Made = p.Made.UTC().Format(time.RFC3339)
	}
	if !p.Played.IsZero() {
		out.Played = p.Played.UTC().Format(time.RFC3339)
	}
	return out
}

// copyList lists the copies that are ready, or waiting to be made, or that
// failed.
func (s *Server) copyList(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	state := store.PreparedState(r.PathValue("state"))
	switch state {
	case store.CopyReady, store.CopyWaiting, store.CopyFailed:
	default:
		return store.ErrNotFound
	}
	p, err := page(r)
	if err != nil {
		return err
	}
	all, total, err := s.Store.PreparedIn(r.Context(), state, p)
	if err != nil {
		return err
	}
	type entryJSON struct {
		ItemID    int64  `json:"item_id,omitempty"` // left out if the film has been forgotten
		LibraryID int64  `json:"library_id,omitempty"`
		Title     string `json:"title"`
		copyJSON
	}
	return send(w, http.StatusOK, map[string]any{"total": total, "copies": convert(all, func(p store.Prepared) entryJSON {
		return entryJSON{p.ItemID, p.LibraryID, p.Title, s.toCopy(p)}
	})})
}

// aboutCopyJSON is what admins see of an item's copy.
type aboutCopyJSON struct {
	// Needed means that common devices can't play the original.
	Needed bool      `json:"needed"`
	Copy   *copyJSON `json:"copy"` // or null, if there's nothing to say
}

func (s *Server) aboutCopy(ctx context.Context, kind media.Kind, f store.File, info *media.Info) (*aboutCopyJSON, error) {
	if s.Copies == nil || kind != media.Video {
		return nil, nil
	}
	out := &aboutCopyJSON{Needed: prepared.Needed(kind, f.Path, info)}
	p, err := s.Store.Prepared(ctx, f.ID)
	if err == store.ErrNotFound {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	c := s.toCopy(p)
	out.Copy = &c
	return out, nil
}

// makeCopy asks for a copy of a film.
func (s *Server) makeCopy(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	_, f, info, err := s.itemFile(r)
	if err != nil {
		return err
	}
	if err := s.Copies.Ask(r.Context(), f, media.KindOf(f.Path), info); err != nil {
		return err
	}
	return done(w)
}

// deleteCopy deletes the copy of a film, or stops it from being made.
func (s *Server) deleteCopy(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	// The film itself may be missing.
	p, err := s.Store.PreparedOf(r.Context(), id)
	if err != nil {
		return err
	}
	// Having begun, finish even if the browser goes away.
	if err := s.Copies.Delete(context.WithoutCancel(r.Context()), p.FileID); err != nil {
		return err
	}
	s.Log.Info("an admin deleted a prepared copy", "item", id, "admin", who.User.Name)
	return done(w)
}

// deleteCopies deletes all copies but those that are being played.
func (s *Server) deleteCopies(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	deleted, inUse, err := s.Copies.DeleteAll(context.WithoutCancel(r.Context()))
	if err != nil {
		return err
	}
	s.Log.Info("an admin deleted the prepared copies", "deleted", deleted, "in_use", inUse, "admin", who.User.Name)
	return send(w, http.StatusOK, map[string]int{"deleted": deleted, "in_use": inUse})
}

// clash fails if a new library would have our copies in it.
func (s *Server) clash(root string) error {
	if !s.Copies.Clashes(filepath.Clean(root)) {
		return nil
	}
	return invalid("Prepared copies are kept in that folder, so it can't be a library. Choose another, or change the setting prepared.dir.")
}

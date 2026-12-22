package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

func (s *Server) itemStream(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, f, _, err := s.itemFile(r)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return stream.File(w, r, lib.Root, f.Path)
}

// playback tells a browser how to play an item.
func (s *Server) playback(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	var in struct {
		// Capabilities may be left out by a client that doesn't know them.
		Capabilities *playback.Capabilities `json:"capabilities"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	_, f, info, err := s.itemFile(r)
	if err != nil {
		return err
	}
	caps := playback.Browser
	if in.Capabilities != nil {
		caps = *in.Capabilities
	}
	d := playback.Decide(playback.Media{Kind: media.KindOf(f.Path), Container: media.Container(f.Path, info), Info: info}, caps)

	progress, err := s.Store.Progress(r.Context(), session.User.ID, []int64{f.ItemID})
	if err != nil {
		return err
	}
	out := struct {
		Method   playback.Method `json:"method"`
		URL      string          `json:"url,omitempty"`
		MIMEType string          `json:"mime_type,omitempty"`
		Reasons  []string        `json:"reasons"`
		Position float64         `json:"position"` // where to resume, in seconds
	}{Method: d.Method, Reasons: convert(d.Reasons, func(r string) string { return r }), Position: progress[f.ItemID].Position.Seconds()}
	if d.Method == playback.Direct {
		out.URL = fmt.Sprintf("/api/v1/items/%d/stream", f.ItemID)
		out.MIMEType = media.MIMEType(f.Path)
	}
	return send(w, http.StatusOK, out)
}

// finished is how much of an item counts as all of it, allowing for credits.
const finished = 0.95

func (s *Server) setProgress(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Position *float64 `json:"position"` // seconds
		// Completed marks it as watched or not. Left out, it's worked out.
		Completed *bool `json:"completed"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Position == nil && in.Completed == nil {
		return invalid("Give a position, completed, or both.")
	}
	if in.Position != nil && (*in.Position < 0 || *in.Position > 1e7) {
		return invalid("The position must be a number of seconds from the start.")
	}
	item, err := s.Store.Item(r.Context(), id)
	if err != nil {
		return err
	}
	old, err := s.Store.Progress(r.Context(), session.User.ID, []int64{id})
	if err != nil {
		return err
	}
	p := old[id]
	if in.Position != nil {
		p.Position = time.Duration(*in.Position * float64(time.Second)).Round(time.Millisecond)
		if item.Duration > 0 && p.Position.Seconds() >= item.Duration.Seconds()*finished {
			p = store.Progress{Completed: true}
		}
	}
	if in.Completed != nil {
		p.Completed = *in.Completed
		if in.Position == nil {
			p.Position = 0
		}
	}
	if err := s.Store.SetProgress(r.Context(), session.User.ID, id, p); err != nil {
		return err
	}
	out := toProgress(p)
	// The user's other browsers will want to know.
	s.Events.Publish(events.Event{Type: "progress", UserID: session.User.ID, Data: struct {
		ItemID int64 `json:"item_id"`
		progressJSON
	}{id, out}})
	return send(w, http.StatusOK, out)
}

type scanJSON struct {
	LibraryID   int64  `json:"library_id"`
	Scanning    bool   `json:"scanning"`
	LastScan    string `json:"last_scan,omitempty"`
	Failed      bool   `json:"failed"`
	Unavailable bool   `json:"unavailable"`
}

func toScan(st library.Status) scanJSON {
	out := scanJSON{LibraryID: st.LibraryID, Scanning: st.Scanning, Failed: st.Failed, Unavailable: st.Unavailable}
	if !st.LastScan.IsZero() {
		out.LastScan = st.LastScan.UTC().Format(time.RFC3339)
	}
	return out
}

// PublishScan passes on a library's status to browsers. It's meant for
// library.Manager's Changed.
func (s *Server) PublishScan(st library.Status) {
	s.Events.Publish(events.Event{Type: "scan", Data: toScan(st)})
}

const (
	heartbeat    = 25 * time.Second // keeps proxies from closing a quiet connection
	eventTimeout = 30 * time.Second // for a browser to accept an event
)

// events sends news as it happens, as server-sent events. The first is always
// "state", with everything a browser needs to start, or start again, from.
func (s *Server) events(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	// Subscribe first, so nothing can happen in between and be missed.
	sub := s.Events.Subscribe(session.User.ID)
	defer sub.Close()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no") // tells nginx to pass events on at once
	control := http.NewResponseController(w)
	write := func(text string) bool {
		_ = control.SetWriteDeadline(time.Now().Add(eventTimeout))
		// Left in place, it could cut off a film sent on the same connection.
		defer control.SetWriteDeadline(time.Time{})
		_, err := w.Write([]byte(text))
		return err == nil && control.Flush() == nil
	}
	event := func(e events.Event) bool {
		data, err := json.Marshal(e.Data)
		if err != nil {
			s.Log.Error("event can't be sent", "type", e.Type, "error", err)
			return true
		}
		return write(fmt.Sprintf("event: %s\ndata: %s\n\n", e.Type, data))
	}
	state := map[string]any{"scans": convert(s.Libraries.Status(), toScan)}
	if !event(events.Event{Type: "state", Data: state}) {
		return nil
	}

	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	stopping := s.stopping(r.Context())
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-stopping:
			return nil
		case e, ok := <-sub.C:
			if !ok || !event(e) {
				return nil // the browser reconnects by itself
			}
		case <-beat.C:
			// Logging out has to end this too.
			if cookie, err := r.Cookie(cookieName); err != nil {
				return nil
			} else if _, err := s.Auth.Session(r.Context(), cookie.Value); err != nil {
				return nil
			}
			if !write(": still here\n\n") {
				return nil
			}
		}
	}
}

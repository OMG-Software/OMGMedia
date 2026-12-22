package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

func (s *Server) itemStream(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	lib, f, _, err := s.itemFile(r)
	if err != nil {
		return err
	}
	if r.Method == http.MethodGet && media.KindOf(f.Path) != media.Photo {
		defer s.Uses.Begin(fullPath(lib, f), playedBy(who))()
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return stream.File(w, r, lib.Root, f.Path)
}

func fullPath(lib store.Library, f store.File) string {
	return filepath.Join(lib.Root, filepath.FromSlash(f.Path))
}

func playedBy(who auth.Session) string { return "played by " + who.User.Name }

// playingFor is how long a file counts as being played after a browser says
// so. The web interface repeats it every 30 seconds.
const playingFor = 75 * time.Second

// setPlaying lets a browser say that it's playing a file, even if it has
// fetched all of it, or that it has stopped. Until then nobody can move or
// delete the file.
func (s *Server) setPlaying(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Playing bool `json:"playing"`
		// Prepared means that it's the copy.
		Prepared bool `json:"prepared"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	lib, f, _, err := s.itemFile(r)
	if err != nil {
		return err
	}
	d := playingFor
	if !in.Playing {
		d = 0
	}
	s.Uses.Playing(fullPath(lib, f), playedBy(who), d)
	if in.Prepared && f.Copy != nil {
		s.Uses.Playing(prepared.Path(f.Copy), playedBy(who), d)
	}
	return done(w)
}

// worthResuming is how far someone must have got for a browser to go on from
// there. The web interface has the same rule.
const worthResuming = 10 * time.Second

// playback tells a browser how to play an item.
func (s *Server) playback(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	var in struct {
		// Capabilities may be left out by a client that doesn't know them.
		Capabilities *playback.Capabilities `json:"capabilities"`
		// Quality names the most to send, such as 720p. Left out, there's no
		// limit.
		Quality string `json:"quality"`
		// Failed means that the browser couldn't play the original.
		Failed bool `json:"failed"`
		// CopyFailed means that it couldn't play the prepared copy.
		CopyFailed bool `json:"copy_failed"`
		// Position is where to start, in seconds, if it has to be converted.
		// Left out, it's where the user got to.
		Position *float64 `json:"position"`
		// Player is a name that a page makes up. Something new for the same
		// player ends what was being converted for it.
		Player string `json:"player"`
		// Subtitle is the ID of the track to show, or "off". Left out, it's
		// whatever suits what the user chose last.
		Subtitle string `json:"subtitle"`
		// Sound is the ID of the sound track to play. Left out, it's one in the
		// language that the user chose last, if there is one.
		Sound string `json:"sound"`
		// Draw means to draw text onto the picture, as when its look matters.
		Draw bool `json:"draw"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	quality, ok := playback.QualityNamed(in.Quality)
	if !ok {
		return invalid("There's no such quality.")
	}
	player, err := owner(session, in.Player)
	if err != nil {
		return err
	}
	lib, f, info, err := s.itemFile(r)
	if err != nil {
		return err
	}
	caps := playback.Browser
	if in.Capabilities != nil {
		caps = *in.Capabilities
	}
	what := playback.Media{Kind: media.KindOf(f.Path), Container: media.Container(f.Path, info), Info: info, Copy: s.Copies.Ready(f.Copy)}
	prefs := playback.Preferences{Outputs: s.Convert.Outputs(true), Quality: quality, Failed: in.Failed, CopyFailed: in.CopyFailed, Draw: in.Draw, CantDraw: s.Convert.CantDraw()}
	if what.Kind == media.Video {
		sound, ok := media.SoundNamed(info, in.Sound)
		if !ok { // or the file has changed since the page asked
			language := "" // guests have no choices to remember
			if !session.Guest() {
				if language, err = s.Store.SoundChoice(r.Context(), session.User.ID); err != nil {
					return err
				}
			}
			sound, ok = media.ChooseSound(info, language)
		}
		if ok {
			prefs.Sound = &sound
		}
	}
	tracks := media.Subtitles(info, f.Subtitles)
	if in.Subtitle != media.NoSubtitles && len(tracks) > 0 {
		track, ok := media.SubtitleNamed(tracks, in.Subtitle)
		if !ok { // or its file has gone since the page asked
			var choice media.SubtitleChoice
			if !session.Guest() {
				if choice, err = s.Store.SubtitleChoice(r.Context(), session.User.ID); err != nil {
					return err
				}
			}
			track, ok = media.Choose(tracks, prefs.Spoken(), choice)
		}
		if ok {
			prefs.Subtitle = &track
		}
	}
	d := playback.Decide(what, caps, prefs)

	progress, err := s.Store.Progress(r.Context(), session.User.ID, []int64{f.ItemID})
	if err != nil {
		return err
	}
	out := struct {
		Method   playback.Method `json:"method"`
		URL      string          `json:"url,omitempty"`
		MIMEType string          `json:"mime_type,omitempty"`
		Reasons  []string        `json:"reasons"`
		Position float64         `json:"position"` // where the user got to, in seconds
		// Offset is the place in the item where what's at the URL starts, in
		// seconds.
		Offset float64    `json:"offset"`
		Video  *trackJSON `json:"video,omitempty"` // if it's converted
		Audio  *trackJSON `json:"audio,omitempty"`
		// Subtitle is the track that's shown, or null. Subtitles are all that
		// there are.
		Subtitle  *shownJSON   `json:"subtitle"`
		Subtitles []optionJSON `json:"subtitles"`
		// Sound is the track that's heard, or null. Sounds are all that there
		// are.
		Sound  *heardJSON  `json:"sound"`
		Sounds []soundJSON `json:"sounds"`
	}{Sound: toHeard(d), Sounds: convert(info.Sounds(), toSound), Subtitle: toShown(d.Subtitle), Subtitles: options(what, caps, prefs, tracks), Method: d.Method, Reasons: convert(d.Reasons, same), Position: progress[f.ItemID].Position.Seconds()}
	switch d.Method {
	case playback.Direct:
		out.URL = fmt.Sprintf("/api/v1/items/%d/stream", f.ItemID)
		out.MIMEType = media.MIMEType(f.Path)
	case playback.Prepared:
		out.URL = fmt.Sprintf("/api/v1/items/%d/prepared/%d", f.ItemID, f.Copy.ID)
		out.MIMEType = media.MIMEType(f.Copy.Name)
	case playback.Remux, playback.Transcode:
		at := progress[f.ItemID].Position
		if at < worthResuming {
			at = 0
		}
		if in.Position != nil {
			if at, err = seconds(*in.Position); err != nil {
				return err
			}
		}
		if info.Duration > 0 {
			at = min(at, max(0, info.Duration-2*time.Second)) // there's nothing to convert at the end
		}
		job, err := s.prepare(r.Context(), player, lib, f, info, d, at)
		if drawn := d.Drawn(); errors.Is(err, context.DeadlineExceeded) && drawn != nil && drawn.Text() && !drawn.Beside() {
			return &requestError{http.StatusServiceUnavailable, "too_slow", "The subtitles in this film are still being read. Try again in a few minutes, or don't have them drawn onto the picture."}
		}
		if err != nil {
			return err
		}
		if !session.Guest() { // or anyone could keep the server busy, and fill its drive
			s.Copies.Missed(r.Context(), f, what, caps, prefs)
		}
		out.URL = "/api/v1/streams/" + job.ID + "/index.m3u8"
		out.MIMEType = media.PlaylistType
		out.Offset = job.Start.Seconds()
		out.Video, out.Audio = toTrack(d.Video), toTrack(d.Audio)
	}
	if d.Method != playback.Remux && d.Method != playback.Transcode {
		s.Convert.Release(player.ID) // it's done with whatever that was
	}
	return send(w, http.StatusOK, out)
}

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
	var position time.Duration
	if in.Position != nil {
		if position, err = seconds(*in.Position); err != nil {
			return err
		}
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
		p = p.At(position, item.Duration)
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
	s.PublishProgress(session.User.ID, id, p)
	return send(w, http.StatusOK, toProgress(p))
}

// PublishProgress tells a user's browsers how far they've got with an item.
func (s *Server) PublishProgress(userID, itemID int64, p store.Progress) {
	s.Events.Publish(events.Event{Type: "progress", UserID: userID, Data: struct {
		ItemID int64 `json:"item_id"`
		progressJSON
	}{itemID, toProgress(p)}})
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

// itemsChanged is the type of the event that says to look at all items again.
const itemsChanged = "items"

// itemsJSON goes with it. Guests get it too, so it can't say which items.
type itemsJSON struct {
	Pictures bool `json:"pictures"` // whether they may have other pictures now, too
}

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
	scans, renderers, casts := convert(s.Libraries.Status(), toScan), renderersJSON{Renderers: []rendererJSON{}}, []castJSON{}
	if session.Guest() {
		mine := []scanJSON{}
		for _, scan := range scans {
			public, err := s.Store.PublicLibrary(r.Context(), scan.LibraryID)
			if err != nil {
				return err
			}
			if public {
				mine = append(mine, scan)
			}
		}
		scans = mine
	} else {
		renderers, casts = s.rendererList(), s.castList()
	}
	state := map[string]any{"scans": scans, "renderers": renderers, "casts": casts}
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
			if !ok {
				return nil // the browser reconnects by itself
			}
			if session.Guest() {
				if may, err := s.guestNews(r, e); err != nil {
					return nil
				} else if !may {
					continue
				}
			}
			if !event(e) {
				return nil
			}
		case <-beat.C:
			// Logging out has to end this too, and so does the end of guest access.
			if session.Guest() {
				if _, err := s.Auth.Guest(r.Context()); err != nil {
					return nil
				}
			} else if cookie, err := r.Cookie(cookieName); err != nil {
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

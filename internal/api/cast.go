package api

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/session"
)

type rendererJSON struct {
	ID    string        `json:"id"`
	Name  string        `json:"name"`
	Model string        `json:"model,omitempty"`
	Kind  renderer.Kind `json:"kind"`
	// SoundOnly is for speakers, which films can't be played on.
	SoundOnly bool `json:"sound_only,omitempty"`
}

// toRenderer describes a device by the name that an admin gave it, if any.
func (s *Server) toRenderer(i renderer.Info) rendererJSON {
	return rendererJSON{i.ID, s.Devices.Renderer(i).Name, i.Model, i.Kind, i.SoundOnly}
}

type renderersJSON struct {
	// Available is false if playing on other devices is turned off.
	Available bool           `json:"available"`
	Renderers []rendererJSON `json:"renderers"`
}

func (s *Server) rendererList() renderersJSON {
	if s.Renderers == nil {
		return renderersJSON{Renderers: []rendererJSON{}}
	}
	list := s.Renderers.List()
	list = slices.DeleteFunc(list, func(i renderer.Info) bool { return s.Devices.Renderer(i).Blocked })
	return renderersJSON{true, convert(list, s.toRenderer)}
}

func (s *Server) renderers(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	return send(w, http.StatusOK, s.rendererList())
}

// updateRenderer changes what users have chosen for a device.
func (s *Server) updateRenderer(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Quality *string `json:"quality"` // the most to send, or "" for no limit
		// DrawSubtitles is for a device that doesn't show them itself.
		DrawSubtitles *bool `json:"draw_subtitles"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Quality == nil && in.DrawSubtitles == nil {
		return invalid("Give a quality, draw_subtitles, or both.")
	}
	choices := session.Choices{DrawSubtitles: in.DrawSubtitles}
	if in.Quality != nil {
		q, ok := playback.QualityNamed(*in.Quality)
		if !ok {
			return invalid("There's no such quality.")
		}
		choices.Quality = &q
	}
	if s.Casts == nil {
		return session.ErrNoRenderer
	}
	if err := s.Casts.SetDevice(r.Context(), r.PathValue("id"), choices); err != nil {
		return err
	}
	return done(w)
}

type queueJSON struct {
	Path  string `json:"path"` // of a list in this API
	Index int    `json:"index"`
}

// castJSON is something playing on a device. The position is as of now, and
// moves on by itself while the status is playing.
type castJSON struct {
	ID       string          `json:"id"`
	User     string          `json:"user"` // who started it
	Renderer rendererJSON    `json:"renderer"`
	Item     itemJSON        `json:"item"`
	Queue    *queueJSON      `json:"queue,omitempty"`
	Previous bool            `json:"previous"` // whether there is one
	Next     bool            `json:"next"`
	Status   renderer.Status `json:"status"`
	Position float64         `json:"position"` // seconds
	Duration float64         `json:"duration"` // seconds, or 0 if it isn't known
	Volume   *int            `json:"volume"`   // percent, or null if it can't be changed
	Muted    bool            `json:"muted"`
	Quality  string          `json:"quality"` // the most to send to the device, or "" for no limit
	Method   playback.Method `json:"method"`
	Reasons  []string        `json:"reasons"` // why the file isn't sent as it is
	Sound    *heardJSON      `json:"sound"`   // the track that's heard, or null
	// Subtitle is the track that's shown, or null.
	Subtitle *shownJSON `json:"subtitle"`
	// DrawSubtitles means that they're always drawn onto the picture for this
	// device.
	DrawSubtitles bool   `json:"draw_subtitles"`
	Problem       string `json:"problem,omitempty"`
	// Revision goes up with every change. An answer and an event can arrive in
	// either order, and this tells which is newer.
	Revision int `json:"revision"`
}

func (s *Server) toCast(c session.Session) castJSON {
	out := castJSON{
		ID: c.ID, User: c.UserName, Renderer: s.toRenderer(c.Renderer), Item: toItem(c.Item), Previous: c.Previous, Next: c.Next,
		Status: c.Status, Position: c.Now().Seconds(), Duration: c.Duration.Seconds(), Muted: c.Muted, Problem: c.Problem, Revision: c.Revision,
		Quality: c.Quality, Method: c.Method, Reasons: []string{}, DrawSubtitles: c.DrawSubtitles,
	}
	if t := c.Subtitle; t.ID != "" {
		out.Subtitle = &shownJSON{t.ID, t.How, t.Reason, t.Unsure}
	}
	if c.Sound != "" {
		out.Sound = &heardJSON{c.Sound, c.SoundReason}
	}
	if c.Reasons != "" {
		out.Reasons = strings.Split(c.Reasons, "\n")
	}
	if c.Queue.List != "" {
		out.Queue = &queueJSON{c.Queue.List, c.Queue.Index}
	}
	if c.Volume >= 0 {
		out.Volume = &c.Volume
	}
	return out
}

func (s *Server) castList() []castJSON {
	if s.Casts == nil {
		return []castJSON{}
	}
	return convert(s.Casts.List(), s.toCast)
}

// casts lists what's playing on devices. Everyone who can log in may see and
// control all of it, like a remote control on the table.
func (s *Server) casts(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	return send(w, http.StatusOK, map[string][]castJSON{"sessions": s.castList()})
}

func (s *Server) cast(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if s.Casts == nil {
		return session.ErrNotFound
	}
	c, err := s.Casts.Get(r.PathValue("id"))
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, s.toCast(c))
}

// seconds checks a position from a request.
func seconds(position float64) (time.Duration, error) {
	if !(position >= 0 && position <= 1e7) {
		return 0, invalid("The position must be a number of seconds from the start.")
	}
	return time.Duration(position * float64(time.Second)), nil
}

func (s *Server) startCast(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		RendererID string `json:"renderer_id"`
		ItemID     int64  `json:"item_id"`
		// Position is in seconds. Left out, it's where the user got to.
		Position *float64 `json:"position"`
		// Queue is the list that the item was in, to carry on with.
		Queue *queueJSON `json:"queue"`
		// Subtitle is the ID of the track to show, or "off". Left out, it's
		// whatever suits what the user chose last.
		Subtitle string `json:"subtitle"`
		// Sound is the ID of the sound track. Left out, it's one in the language
		// that the user chose last, if there is one.
		Sound string `json:"sound"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if s.Casts == nil {
		return &requestError{http.StatusConflict, "off", "Playing on other devices is turned off, along with everything else for DLNA."}
	}
	q := session.Request{User: who.User, Renderer: in.RendererID, ItemID: in.ItemID, Subtitle: in.Subtitle, Sound: in.Sound}
	if in.Position != nil {
		at, err := seconds(*in.Position)
		if err != nil {
			return err
		}
		q.Position = &at
	}
	if in.Queue != nil {
		q.Queue = session.Place{List: in.Queue.Path, Index: in.Queue.Index}
	}
	c, err := s.Casts.Start(r.Context(), q)
	if err != nil {
		return err
	}
	return send(w, http.StatusCreated, s.toCast(c))
}

func (s *Server) commandCast(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Command  string   `json:"command"`
		Position *float64 `json:"position"` // seconds, for seek
		Volume   *int     `json:"volume"`   // percent, for volume
		Muted    *bool    `json:"muted"`    // for mute
		Subtitle *string  `json:"subtitle"` // the ID of a track, or "off", for subtitle
		Sound    string   `json:"sound"`    // the ID of a track, for sound
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if s.Casts == nil {
		return session.ErrNotFound
	}
	ctx, id := r.Context(), r.PathValue("id")
	var c session.Session
	var err error
	switch in.Command {
	case "play":
		c, err = s.Casts.Play(ctx, id)
	case "pause":
		c, err = s.Casts.Pause(ctx, id)
	case "stop": // and this answers with how it was at the end
		c, err = s.Casts.Stop(ctx, id)
	case "next":
		c, err = s.Casts.Skip(ctx, id, 1)
	case "previous":
		c, err = s.Casts.Skip(ctx, id, -1)
	case "seek":
		if in.Position == nil {
			return invalid("Give a position to seek to.")
		}
		at, bad := seconds(*in.Position)
		if bad != nil {
			return bad
		}
		c, err = s.Casts.Seek(ctx, id, at)
	case "volume":
		if in.Volume == nil || *in.Volume < 0 || *in.Volume > 100 {
			return invalid("The volume must be from 0 to 100.")
		}
		c, err = s.Casts.SetVolume(ctx, id, *in.Volume)
	case "mute":
		if in.Muted == nil {
			return invalid("Say whether it should be muted.")
		}
		c, err = s.Casts.SetMute(ctx, id, *in.Muted)
	case "subtitle":
		if in.Subtitle == nil || *in.Subtitle == "" {
			return invalid("Say which subtitles, or off.")
		}
		c, err = s.Casts.SetSubtitle(ctx, id, *in.Subtitle)
	case "sound":
		if in.Sound == "" {
			return invalid("Say which sound track.")
		}
		c, err = s.Casts.SetSound(ctx, id, in.Sound)
	default:
		return invalid("The command must be play, pause, stop, seek, next, previous, volume, mute, subtitle or sound.")
	}
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, s.toCast(c))
}

// PublishRenderers tells browsers which devices there are. It's meant for
// renderer.Registry's Changed.
func (s *Server) PublishRenderers() {
	s.publishing.Lock()
	defer s.publishing.Unlock()
	s.Events.Publish(events.Event{Type: "renderers", Data: s.rendererList()})
}

// PublishCasts tells browsers what's playing on devices. It's meant for
// session.Manager's Changed.
func (s *Server) PublishCasts() {
	s.publishing.Lock()
	defer s.publishing.Unlock()
	s.Events.Publish(events.Event{Type: "casts", Data: s.castList()})
}

// PublishCastEnded tells browsers why something is no longer playing. It's
// meant for session.Manager's Ended.
func (s *Server) PublishCastEnded(c session.Session, why session.Reason) {
	s.Events.Publish(events.Event{Type: "cast_ended", Data: struct {
		castJSON
		Reason session.Reason `json:"reason"`
	}{s.toCast(c), why}})
}

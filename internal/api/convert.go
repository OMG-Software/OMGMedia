package api

import (
	"context"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// prepareTime is how long to wait for the first few seconds of something.
const prepareTime = 45 * time.Second

// owner identifies a player in a browser. A page makes up a name for its own,
// and can only do anything to those of the same user.
func owner(who auth.Session, player string) (transcode.Owner, error) {
	if utf8.RuneCountInString(player) > 64 {
		return transcode.Owner{}, invalid("The player's name is too long.")
	}
	return transcode.Owner{ID: "web:" + strconv.FormatInt(who.User.ID, 10) + ":" + player, Name: who.User.Name, Jobs: 1, Guest: who.Guest()}, nil
}

// trackJSON says what's done to the picture or the sound.
type trackJSON struct {
	Codec     string `json:"codec"`
	Converted bool   `json:"converted"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	ToneMap   bool   `json:"tone_map,omitempty"` // from HDR to normal
	Channels  int    `json:"channels,omitempty"`
}

func toTrack(t *playback.Track) *trackJSON {
	if t == nil {
		return nil
	}
	return &trackJSON{t.Codec, !t.Copy, t.Width, t.Height, t.ToneMap, t.Channels}
}

func same(s string) string { return s }

// stream sends the playlist of something that's being converted for a browser,
// or a part of it.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	job, err := s.Convert.Find(r.PathValue("id"))
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store") // it's gone from here before long
	name := r.PathValue("name")
	if name == "index.m3u8" {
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

// closePlayer ends what's being converted for a player.
func (s *Server) closePlayer(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	o, err := owner(who, r.PathValue("player"))
	if err != nil {
		return err
	}
	s.Convert.Release(o.ID)
	return done(w)
}

type transcodeJSON struct {
	ID        string          `json:"id"`
	ItemID    int64           `json:"item_id"`
	Title     string          `json:"title"`
	For       []string        `json:"for"` // users and devices
	Method    playback.Method `json:"method"`
	Reasons   []string        `json:"reasons"`
	Container string          `json:"container"`
	Video     *trackJSON      `json:"video,omitempty"`
	Audio     *trackJSON      `json:"audio,omitempty"`
	Encoder   string          `json:"encoder,omitempty"` // for the picture
	State     transcode.State `json:"state"`
	Start     float64         `json:"start"`    // seconds
	Reached   float64         `json:"reached"`  // the place in the film
	Duration  float64         `json:"duration"` // of the film
	Speed     float64         `json:"speed"`    // times as fast as playing, or 0 if it's not known yet
}

func (s *Server) transcodes(w http.ResponseWriter, _ *http.Request, _ auth.Session) error {
	hardware, known := s.Convert.Hardware()
	return send(w, http.StatusOK, struct {
		// Limit is how many can run at once, or 0 if converting is turned off.
		Limit    int             `json:"limit"`
		Hardware []string        `json:"hardware"` // that can convert pictures, best first
		Checked  bool            `json:"checked"`  // whether that's known yet
		Jobs     []transcodeJSON `json:"jobs"`
	}{s.Convert.Limit(), convert(hardware, same), known, convert(s.Convert.List(), func(j transcode.Status) transcodeJSON {
		return transcodeJSON{
			ID: j.ID, ItemID: j.ItemID, Title: j.Title, For: convert(j.For, same), Method: j.Decision.Method, Reasons: convert(j.Decision.Reasons, same),
			Container: j.Decision.Container, Video: toTrack(j.Decision.Video), Audio: toTrack(j.Decision.Audio), Encoder: j.Encoder, State: j.State,
			Start: j.Start.Seconds(), Reached: j.Reached.Seconds(), Duration: j.Duration.Seconds(), Speed: j.Speed,
		}
	})})
}

func (s *Server) stopTranscode(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	if err := s.Convert.Stop(r.PathValue("id")); err != nil {
		return err
	}
	s.Log.Info("an admin stopped a conversion", "admin", who.User.Name)
	return done(w)
}

// prepare starts to convert an item for a browser.
func (s *Server) prepare(ctx context.Context, o transcode.Owner, lib store.Library, f store.File, info *media.Info, plan playback.Decision, at time.Duration) (*transcode.Job, error) {
	item, err := s.Store.Item(ctx, f.ItemID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, prepareTime)
	defer cancel()
	return s.Convert.Open(ctx, transcode.Request{
		Owner: o, Source: transcode.Source{ItemID: item.ID, Title: item.Title, Root: lib.Root, Path: f.Path, Info: info}, Plan: plan, Start: at,
	})
}

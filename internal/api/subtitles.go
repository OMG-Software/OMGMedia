package api

import (
	"errors"
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

// subtitleJSON is a track of subtitles, in a film or in a file beside it.
type subtitleJSON struct {
	ID string `json:"id"` // unique within the item
	// Language is a BCP 47 tag, such as pt-BR, or "" if it isn't known.
	Language        string `json:"language"`
	Title           string `json:"title,omitempty"`
	Forced          bool   `json:"forced"` // only what isn't in the film's own language
	HearingImpaired bool   `json:"hearing_impaired"`
	Pictures        bool   `json:"pictures"` // rather than text
	Styled          bool   `json:"styled"`   // it loses its look unless it's drawn onto the picture
	File            bool   `json:"file"`     // beside the film, rather than in it
}

func toSubtitle(s media.Subtitle) subtitleJSON {
	return subtitleJSON{s.ID, media.Language(s.Language), s.Title, s.Forced, s.HearingImpaired, s.Pictures(), s.Styled(), s.Beside()}
}

// shownJSON says how a track is shown.
type shownJSON struct {
	ID string `json:"id"`
	// Method is text if the player shows it, draw if it's part of the picture,
	// or hidden if it can't be seen.
	Method playback.SubtitleMethod `json:"method"`
	Reason string                  `json:"reason,omitempty"`
	// Unsure means that the player doesn't say whether it shows text.
	Unsure bool `json:"unsure,omitempty"`
}

func toShown(s *playback.Subtitle) *shownJSON {
	if s == nil {
		return nil
	}
	return &shownJSON{s.Track.ID, s.How, s.Reason, s.Unsure}
}

// optionJSON is a track that a player can choose.
type optionJSON struct {
	subtitleJSON
	Method playback.SubtitleMethod `json:"method"` // unless it's drawn by choice
	Reason string                  `json:"reason,omitempty"`
	// Drawable means that it can be drawn onto the picture.
	Drawable bool `json:"drawable"`
}

// options says how a player could show each track.
func options(m playback.Media, caps playback.Capabilities, prefs playback.Preferences, all []media.Subtitle) []optionJSON {
	return convert(all, func(s media.Subtitle) optionJSON {
		prefs.Subtitle, prefs.Draw = &s, false
		usual := playback.Decide(m, caps, prefs).Subtitle
		prefs.Draw = true
		out := optionJSON{subtitleJSON: toSubtitle(s), Method: playback.Hidden, Drawable: playback.Decide(m, caps, prefs).Drawn() != nil}
		if usual != nil {
			out.Method, out.Reason = usual.How, usual.Reason
		}
		return out
	})
}

type cueJSON struct {
	Start float64 `json:"start"` // seconds, in the film
	End   float64 `json:"end"`
	Text  string  `json:"text"` // as WebVTT has it
	Top   bool    `json:"top,omitempty"`
}

// subtitles returns the text of a track. A browser could load WebVTT by itself,
// but not while it's still being read from the film, nor for a film that
// starts further on.
func (s *Server) subtitles(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, f, info, err := s.itemFile(r)
	if err != nil {
		return err
	}
	track, ok := media.SubtitleNamed(media.Subtitles(info, f.Subtitles), r.PathValue("track"))
	if !ok || s.Subtitles == nil {
		return store.ErrNotFound
	}
	cues, complete, err := s.Subtitles.Cues(r.Context(), subtitle.Film{Root: lib.Root, Path: f.Path, Info: info}, track)
	if errors.Is(err, subtitle.ErrPictures) {
		return &requestError{http.StatusConflict, "pictures", "Those subtitles are pictures, so they can only be drawn onto the film."}
	}
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	return send(w, http.StatusOK, struct {
		// Complete is false while the rest is still being read from the film.
		// Ask again for more.
		Complete bool      `json:"complete"`
		Cues     []cueJSON `json:"cues"`
	}{complete, convert(cues, func(c subtitle.Cue) cueJSON {
		return cueJSON{c.Start.Seconds(), c.End.Seconds(), c.VTTText(), c.Top}
	})})
}

// setSubtitles remembers the subtitles that a user chose, for what they play
// next.
func (s *Server) setSubtitles(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	var in struct {
		// Language is that of the track, "und" if that isn't known, "off" for
		// none, or "" for only those that are forced.
		Language        *string `json:"language"`
		HearingImpaired bool    `json:"hearing_impaired"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Language == nil {
		return invalid("Give a language.")
	}
	switch l := *in.Language; l {
	case "", media.NoSubtitles, media.UnknownLanguage:
	default:
		if media.Language(l) != l {
			return invalid("That isn't a language.")
		}
	}
	if err := s.Store.SetSubtitleChoice(r.Context(), session.User.ID, media.SubtitleChoice{Language: *in.Language, HearingImpaired: in.HearingImpaired}); err != nil {
		return err
	}
	return done(w)
}

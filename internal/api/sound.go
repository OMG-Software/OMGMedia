package api

import (
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

// soundJSON is a sound track of a film.
type soundJSON struct {
	ID string `json:"id"` // unique within the item
	// Language is a BCP 47 tag, such as pt-BR, or "" if it isn't known.
	Language string `json:"language"`
	Title    string `json:"title,omitempty"`
	Codec    string `json:"codec"`
	Channels int    `json:"channels,omitempty"`
}

func toSound(s media.Stream) soundJSON {
	return soundJSON{s.SoundID(), media.Language(s.Language), s.Title, s.Codec, s.Channels}
}

// heardJSON says which sound track plays.
type heardJSON struct {
	ID string `json:"id"`
	// Reason is why it isn't the one that was chosen.
	Reason string `json:"reason,omitempty"`
}

func toHeard(d playback.Decision) *heardJSON {
	if d.Sound == nil {
		return nil
	}
	return &heardJSON{d.Sound.SoundID(), d.SoundReason}
}

// setSound remembers the language of the sound that a user chose, for what they
// play next.
func (s *Server) setSound(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	var in struct {
		// Language is that of the track, or "" for whatever a film has.
		Language *string `json:"language"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Language == nil || media.Language(*in.Language) != *in.Language {
		return invalid("Give a language.")
	}
	if err := s.Store.SetSoundChoice(r.Context(), session.User.ID, *in.Language); err != nil {
		return err
	}
	return done(w)
}

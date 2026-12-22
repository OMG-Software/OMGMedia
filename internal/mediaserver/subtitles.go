package mediaserver

import (
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	subtitlePath = "/subtitles/"

	// These are beside CastFile. Devices get the first, and a Chromecast needs
	// the second.
	CastSubtitles = "subtitles.srt"
	CastWebVTT    = "subtitles.vtt"

	// maxCaptions is how many to mention for one film.
	maxCaptions = 20

	// captionHeader is how Samsung's devices find the subtitles of a film once
	// they're playing it. They ask with getCaptionInfo.sec: 1.
	captionHeader = "CaptionInfo.sec"
)

// captionRules say how devices want to hear about subtitles, by what their
// User-Agent contains. The first that fits counts. They come from the source
// of MiniDLNA.
var captionRules = []struct {
	agent string
	forms upnp.CaptionForms
}{
	{"SEC_HHP_[PC]", upnp.CaptionForms{Resource: true}}, // Samsung's software for computers
	{"SEC_HHP_BD", upnp.CaptionForms{Resource: true}},   // its disc players
	{"SEC_HHP_", upnp.CaptionForms{Resource: true, Samsung: true}},
	{"LGE_DLNA_SDK/1.6.0", upnp.CaptionForms{Resource: true}},
	{"LGE_DLNA_SDK", upnp.CaptionForms{Resource: true, Dot: true}},
	{"", upnp.CaptionForms{Resource: true}}, // and whatever it names in its Filter
}

func captionForms(agent string) upnp.CaptionForms {
	for _, rule := range captionRules {
		if strings.Contains(agent, rule.agent) {
			return rule.forms
		}
	}
	return upnp.CaptionForms{}
}

// offered returns the tracks to mention to a device that browses, best first.
// Those inside a film aren't, as it can find them there by itself, and taking
// them out means reading all of every film that it only looks at.
func offered(beside []media.Subtitle) []media.Subtitle {
	tracks := slices.DeleteFunc(slices.Clone(beside), func(s media.Subtitle) bool { return !s.Text() })
	rank := func(s media.Subtitle) int {
		switch {
		case s.Forced:
			return 2 // it leaves out nearly everything
		case !s.Default:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(tracks, func(a, b media.Subtitle) int { return rank(a) - rank(b) })
	return tracks[:min(len(tracks), maxCaptions)]
}

func (u urls) subtitle(item int64, track media.Subtitle) string {
	return u.base + subtitlePath + objectID{'i', item, ""}.String() + "/" + track.ID + ".srt"
}

// mentionCaption tells a device that asks where the subtitles are.
func mentionCaption(w http.ResponseWriter, r *http.Request, url string) {
	if r.Header.Get("getCaptionInfo.sec") == "1" {
		w.Header()[captionHeader] = []string{url} // Header.Set would change its case
	}
}

// subtitles sends a file that's beside a film, as SRT.
func (s *Server) subtitles(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r.PathValue("item"))
	name, isSRT := strings.CutSuffix(r.PathValue("name"), ".srt")
	if !ok || id.what != 'i' || !isSRT {
		http.NotFound(w, r)
		return
	}
	lib, f, info, err := s.Library.ItemFile(r.Context(), id.key)
	if err == nil {
		track, ok := media.SubtitleNamed(offered(f.Subtitles), name)
		if !ok {
			err = store.ErrNotFound
		} else {
			err = s.sendSubtitles(w, r, subtitle.Film{Root: lib.Root, Path: f.Path, Info: info}, track, 0, false)
		}
	}
	if err != nil {
		s.fail(w, r, err)
	}
}

// castSubtitles sends the subtitles that go with what a user plays. Their
// times count from where that starts.
func (s *Server) castSubtitles(w http.ResponseWriter, r *http.Request, c Cast, webVTT bool) error {
	return s.sendSubtitles(w, r, subtitle.Film{Root: c.Library.Root, Path: c.File.Path, Info: c.Info}, *c.Subtitle, c.Start, webVTT)
}

func (s *Server) sendSubtitles(w http.ResponseWriter, r *http.Request, f subtitle.Film, track media.Subtitle, from time.Duration, webVTT bool) error {
	cues, err := s.Subtitles.All(r.Context(), f, track)
	if err != nil {
		return err
	}
	cues = subtitle.Shift(cues, from)
	text, mimeType := "", upnp.CaptionType
	if webVTT {
		text, mimeType = subtitle.VTT(cues), "text/vtt; charset=utf-8"
	} else {
		text = subtitle.SRT(cues)
	}
	// It has no protocolInfo of its own that could promise anything, so take
	// whatever mode is asked for.
	mode := upnp.Interactive
	for _, known := range []string{upnp.Streaming, upnp.Background} {
		if strings.EqualFold(r.Header.Get("transferMode.dlna.org"), known) {
			mode = known
		}
	}
	h := w.Header()
	h["transferMode.dlna.org"] = []string{mode}
	h.Set("Content-Type", mimeType)
	h.Set("Cache-Control", "no-store") // the next film's may have the same address
	http.ServeContent(w, r, path.Base(r.URL.Path), time.Time{}, strings.NewReader(text))
	return nil
}

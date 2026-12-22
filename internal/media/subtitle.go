package media

import (
	"slices"
	"strconv"
	"strings"
)

// Subtitle is one track of subtitles: inside a film, or in a file beside it.
type Subtitle struct {
	// ID is unique within the item. For a track inside the film it's an e and
	// ffmpeg's number for it, and for a file it's an s and its database key.
	ID    string
	Codec string // by ffmpeg's names, such as subrip, ass or hdmv_pgs_subtitle

	Index int // ffmpeg's number for a track inside the film
	// The rest is for a file beside it. Path is relative to the library, or ""
	// for a track inside the film.
	Path    string
	Size    int64
	ModTime int64 // Unix nanoseconds

	Language        string // as in the file; see Language
	Title           string // chosen by whoever made it
	Default         bool
	Forced          bool // only what isn't in the film's own language
	HearingImpaired bool
}

// textSubtitles are the codecs that hold text, which we can turn into other
// kinds of text. The others are pictures, or nothing that we can read.
var textSubtitles = []string{"subrip", "ass", "ssa", "webvtt", "mov_text", "text", "microdvd"}

// imageSubtitles are the codecs that hold pictures, which can only be drawn on
// top of the film.
var imageSubtitles = []string{"hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "xsub"}

// Text reports whether the track holds text.
func (s Subtitle) Text() bool { return slices.Contains(textSubtitles, s.Codec) }

// Pictures reports whether the track holds pictures of text.
func (s Subtitle) Pictures() bool { return slices.Contains(imageSubtitles, s.Codec) }

// Styled reports whether the track says exactly where and how each line is
// drawn, which is lost when it's sent as plain text.
func (s Subtitle) Styled() bool { return s.Codec == "ass" || s.Codec == "ssa" }

// Beside reports whether the track is in a file of its own.
func (s Subtitle) Beside() bool { return s.Path != "" }

// Subtitles returns the tracks of a film, given what's inside it and the files
// beside it. Those come first, as someone put them there on purpose.
func Subtitles(info *Info, beside []Subtitle) []Subtitle {
	all := slices.Clone(beside)
	if info == nil {
		return all
	}
	for _, s := range info.Streams {
		if s.Type != SubtitleStream {
			continue
		}
		all = append(all, Subtitle{
			ID: "e" + strconv.Itoa(s.Index), Codec: s.Codec, Index: s.Index, Language: s.Language, Title: s.Title,
			Default: s.Default, Forced: s.Forced || forcedTitle(s.Title), HearingImpaired: s.HearingImpaired || impairedTitle(s.Title),
		})
	}
	return all
}

// Many files say it in the title, and leave the flag alone.
func forcedTitle(title string) bool { return slices.Contains(words(title), "forced") }

func impairedTitle(title string) bool {
	return slices.ContainsFunc(words(title), func(w string) bool { return w == "sdh" || w == "cc" }) ||
		strings.Contains(strings.ToLower(title), "hearing impaired")
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" ()[]-_.,/:", r) })
}

// SubtitleNamed finds a track by its ID.
func SubtitleNamed(all []Subtitle, id string) (Subtitle, bool) {
	i := slices.IndexFunc(all, func(s Subtitle) bool { return s.ID == id })
	if i < 0 {
		return Subtitle{}, false
	}
	return all[i], true
}

// SubtitleChoice is what someone chose for one film, to do the same for the
// next.
type SubtitleChoice struct {
	// Language is a tag that Language returns, UnknownLanguage, NoSubtitles, or
	// "" if they never chose.
	Language        string
	HearingImpaired bool
}

const (
	NoSubtitles     = "off"
	UnknownLanguage = "und"
)

// ChoiceOf returns what to remember when someone chooses a track.
func ChoiceOf(s Subtitle) SubtitleChoice {
	if s.Forced {
		return SubtitleChoice{} // which is to have only these
	}
	c := SubtitleChoice{Language(s.Language), s.HearingImpaired}
	if c.Language == "" {
		c.Language = UnknownLanguage
	}
	return c
}

// Choose picks the track to start with, or none. sound is the language that's
// spoken.
//
// Tracks that only translate what isn't in that language are shown to everyone
// who doesn't want more, as the film can't be followed without. But not if
// they are pictures, as those mean converting the whole film: that's only for
// someone who asked.
func Choose(all []Subtitle, sound string, c SubtitleChoice) (Subtitle, bool) {
	best, most := -1, 0
	if c.Language != "" && c.Language != NoSubtitles {
		for i, s := range all {
			language := Language(s.Language)
			if s.Forced || !(s.Text() || s.Pictures()) ||
				!(SameLanguage(language, c.Language) || (language == "" && c.Language == UnknownLanguage)) {
				continue
			}
			score := 1
			for _, better := range []struct {
				is     bool
				points int
			}{{s.Text(), 16}, {s.HearingImpaired == c.HearingImpaired, 8}, {language == c.Language, 4}, {s.Default, 2}, {!s.Styled(), 1}} {
				if better.is {
					score += better.points
				}
			}
			if score > most {
				best, most = i, score
			}
		}
	}
	if best < 0 {
		best = slices.IndexFunc(all, func(s Subtitle) bool {
			return s.Forced && s.Text() && (SameLanguage(s.Language, sound) || Language(s.Language) == "" || Language(sound) == "")
		})
	}
	if best < 0 {
		return Subtitle{}, false
	}
	return all[best], true
}

package media

import (
	"slices"
	"strconv"
	"strings"
)

// Main returns the track of a type that plays unless another is chosen: the
// first one marked as the default, or else the first.
func (i *Info) Main(t StreamType) (Stream, bool) {
	all := i.tracks(t)
	if len(all) == 0 {
		return Stream{}, false
	}
	return all[max(0, slices.IndexFunc(all, func(s Stream) bool { return s.Default }))], true
}

// Sounds returns the sound tracks, in the order that they're in the file.
func (i *Info) Sounds() []Stream { return i.tracks(AudioStream) }

func (i *Info) tracks(t StreamType) []Stream {
	if i == nil {
		return nil
	}
	var all []Stream
	for _, s := range i.Streams {
		if s.Type == t && !s.Cover {
			all = append(all, s)
		}
	}
	return all
}

// SoundID returns the ID of a sound track, which is unique within the item.
func (s Stream) SoundID() string { return "a" + strconv.Itoa(s.Index) }

// SoundNamed finds a sound track by its ID.
func SoundNamed(info *Info, id string) (Stream, bool) {
	all := info.Sounds()
	i := slices.IndexFunc(all, func(s Stream) bool { return s.SoundID() == id })
	if i < 0 {
		return Stream{}, false
	}
	return all[i], true
}

// SoundChoice returns what to remember when someone chooses a sound track, to
// do the same for the next film: its language, or "" if that isn't known.
func SoundChoice(s Stream) string { return Language(s.Language) }

// ChooseSound picks the sound track to start with, for someone who wants a
// language, or "" if they never chose one. That's the film's own track unless
// it's in another language and there's one that isn't.
func ChooseSound(info *Info, language string) (Stream, bool) {
	own, ok := info.Main(AudioStream)
	if !ok || language == "" || (SameLanguage(own.Language, language) && !own.extra()) {
		return own, ok
	}
	best, most := own, 0
	for _, s := range info.Sounds() {
		if !SameLanguage(s.Language, language) {
			continue
		}
		score := 1
		if !s.extra() {
			score += 2
		}
		if Language(s.Language) == language { // the region too
			score++
		}
		if score > most {
			best, most = s, score
		}
	}
	return best, true
}

// extra reports whether a sound track isn't simply the film's: someone talks
// about it, or describes the picture. Files only say so in the title.
func (s Stream) extra() bool {
	title := strings.ToLower(s.Title)
	return slices.ContainsFunc(words(title), func(w string) bool {
		return w == "commentary" || w == "kommentar" || w == "commentaire" || w == "descriptive" || w == "ad"
	}) || strings.Contains(title, "audio description") || strings.Contains(title, "described")
}

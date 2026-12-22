// Package subtitle finds, reads and converts subtitles.
//
// Files beside a film come from anywhere, so nothing in one is trusted. What's
// read becomes plain text with a few simple styles, and only that is ever
// written out again.
package subtitle

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// codecs maps the extensions of files with subtitles to what they usually
// hold, by ffmpeg's names. What's really in one is seen when it's read.
var codecs = map[string]string{
	".srt": "subrip", ".vtt": "webvtt", ".ass": "ass", ".ssa": "ssa", ".sub": "microdvd",
}

// IsFile reports whether a name is that of a file with subtitles that we can
// read.
func IsFile(name string) bool { return codecs[strings.ToLower(path.Ext(name))] != "" }

// IsFolder reports whether a folder with this name, next to films, holds their
// subtitles.
func IsFolder(name string) bool {
	switch strings.ToLower(name) {
	case "subs", "sub", "subtitles", "subtitle":
		return true
	}
	return false
}

// Files are the names of what could be subtitles for the films in one folder.
type Files struct {
	Beside []string // next to the films
	// Folder holds those in a folder for subtitles. Paths are relative to it,
	// and may have one more folder in them, named after the film.
	Folder []string
}

// For picks the files that belong to a film. film is its name, and only means
// that it's the only one there. It returns how each file is found: its path
// within Beside or Folder, and what the name says about it.
func (f Files) For(film string, only bool) (beside, folder []media.Subtitle) {
	stem := strings.TrimSuffix(film, path.Ext(film))
	for _, name := range f.Beside {
		if rest, ok := after(name, stem); ok {
			beside = append(beside, describe(name, rest))
		}
	}
	for _, name := range f.Folder {
		dir, base := path.Split(name)
		// "Subs/Film.en.srt" and "Subs/Film/2_English.srt" are both common. With
		// only one film, all in the folder must be for it.
		if rest, ok := after(base, stem); ok {
			folder = append(folder, describe(name, rest))
		} else if strings.EqualFold(strings.TrimSuffix(dir, "/"), stem) || (only && dir == "") {
			folder = append(folder, describe(name, strings.TrimSuffix(base, path.Ext(base))))
		}
	}
	for _, list := range [][]media.Subtitle{beside, folder} {
		slices.SortFunc(list, func(a, b media.Subtitle) int { return strings.Compare(a.Path, b.Path) })
	}
	return beside, folder
}

// after returns what a file's name says besides the film's name. It fails if
// the file is for something else: "Film 2.srt" isn't for "Film.mkv".
func after(name, stem string) (string, bool) {
	name = strings.TrimSuffix(name, path.Ext(name))
	if len(name) < len(stem) || !strings.EqualFold(name[:len(stem)], stem) {
		return "", false
	}
	rest := name[len(stem):]
	return rest, rest == "" || strings.ContainsRune("._-[(", rune(rest[0])) || spoken(rest)
}

// spoken reports whether all that follows a space is about subtitles, as in
// "Film English.srt" or "Film (forced).srt".
func spoken(rest string) bool {
	if rest[0] != ' ' {
		return false
	}
	_, unknown := read(rest)
	return len(unknown) == 0
}

func describe(name, about string) media.Subtitle {
	s, unknown := read(about)
	s.Path, s.Codec = name, codecs[strings.ToLower(path.Ext(name))]
	// What isn't understood may help someone to choose.
	unknown = slices.DeleteFunc(unknown, func(w string) bool { return strings.Trim(w, "0123456789") == "" })
	s.Title = strings.ToValidUTF8(strings.Join(unknown, " "), "\uFFFD")
	return s
}

// underscored matches languages written as pt_BR, as an underscore otherwise
// separates words.
var underscored = regexp.MustCompile(`(?i)\b(pt|en|es|fr|zh)_(br|pt|us|gb|uk|es|mx|ca|fr|cn|tw|hk|hans|hant)\b`)

// read finds the language and the flags in the part of a name that follows the
// film's, such as ".en.forced" or "2_English [SDH]". It also returns the words
// that it doesn't understand.
func read(about string) (s media.Subtitle, unknown []string) {
	about = underscored.ReplaceAllString(about, "$1-$2")
	words := strings.FieldsFunc(about, func(r rune) bool { return strings.ContainsRune(" ._[]()+,", r) })
	for i, word := range words {
		// "pt-BR" is one word, and "en-forced" two.
		parts := []string{word}
		if strings.Contains(word, "-") && !isTag(word) {
			parts = strings.FieldsFunc(word, func(r rune) bool { return r == '-' })
		}
		for _, w := range parts {
			switch lower := strings.ToLower(w); lower {
			case "forced", "foreign":
				s.Forced = true
				continue
			case "sdh", "cc":
				s.HearingImpaired = true
				continue
			case "hi":
				// This is also Hindi, if there's no other language.
				if s.Language != "" || anyLanguage(words[i+1:]) {
					s.HearingImpaired = true
					continue
				}
			case "default":
				s.Default = true
				continue
			case "full", "sub", "subs", "subtitle", "subtitles", "utf8", "utf-8", "utf", "track":
				continue
			}
			if language := media.Language(w); language != "" && s.Language == "" {
				s.Language = language
				continue
			}
			unknown = append(unknown, w)
		}
	}
	return s, unknown
}

func isTag(word string) bool {
	first, region, _ := strings.Cut(word, "-")
	tag := media.Language(word)
	return tag != "" && len(first) <= 3 && strings.EqualFold(tag[strings.IndexByte(tag+"-", '-'):], "-"+region)
}

func anyLanguage(words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool {
		w = strings.ToLower(w)
		return w != "hi" && media.Language(w) != ""
	})
}

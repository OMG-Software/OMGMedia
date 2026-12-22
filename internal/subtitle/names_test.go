package subtitle

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// short puts what a name said in short.
func short(s media.Subtitle) string {
	parts := []string{s.Codec, s.Language}
	for _, f := range []struct {
		is   bool
		name string
	}{{s.Forced, "forced"}, {s.HearingImpaired, "hi"}, {s.Default, "default"}} {
		if f.is {
			parts = append(parts, f.name)
		}
	}
	if s.Title != "" {
		parts = append(parts, fmt.Sprintf("%q", s.Title))
	}
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " ")
}

func TestNames(t *testing.T) {
	const film = "A Film (2020).mkv"
	for name, want := range map[string]string{
		"A Film (2020).srt":                    "subrip",
		"a film (2020).SRT":                    "subrip",
		"A Film (2020).en.srt":                 "subrip en",
		"A Film (2020).eng.srt":                "subrip en",
		"A Film (2020).English.srt":            "subrip en",
		"A Film (2020)-en.srt":                 "subrip en",
		"A Film (2020)_fre.srt":                "subrip fr",
		"A Film (2020) English.srt":            "subrip en",
		"A Film (2020) [German].ass":           "ass de",
		"A Film (2020).pt-BR.srt":              "subrip pt-BR",
		"A Film (2020).pt_br.srt":              "subrip pt-BR",
		"A Film (2020).zh-Hans.srt":            "subrip zh-Hans",
		"A Film (2020).chs.srt":                "subrip zh-Hans",
		"A Film (2020).en.forced.srt":          "subrip en forced",
		"A Film (2020).forced.en.srt":          "subrip en forced",
		"A Film (2020).en-forced.srt":          "subrip en forced",
		"A Film (2020).forced.srt":             "subrip forced",
		"A Film (2020).en.sdh.srt":             "subrip en hi",
		"A Film (2020).en.hi.srt":              "subrip en hi",
		"A Film (2020).hi.en.srt":              "subrip en hi",
		"A Film (2020).en.cc.vtt":              "webvtt en hi",
		"A Film (2020).hi.srt":                 "subrip hi", // Hindi
		"A Film (2020).hi.sdh.srt":             "subrip hi hi",
		"A Film (2020).default.en.forced.srt":  "subrip en forced default",
		"A Film (2020).en.Commentary.srt":      `subrip en "Commentary"`,
		"A Film (2020).Director's cut.en.srt":  `subrip en "Director's cut"`,
		"A Film (2020).2.en.srt":               "subrip en",
		"A Film (2020).en.ssa":                 "ssa en",
		"A Film (2020).sub":                    "microdvd",
		"A Film (2020).español.srt":            "subrip es",
		"A Film (2020) 2.srt":                  "-", // another film
		"A Film (2020) Part Two.srt":           "-",
		"A Film (2020)b.srt":                   "-",
		"A Film.srt":                           "-",
		"Another.en.srt":                       "-",
		"Subs/A Film (2020).en.srt":            "subrip en",
		"Subs/A Film (2020)/2_English.srt":     "subrip en",
		"Subs/A Film (2020)/3_English,SDH.srt": "subrip en hi",
		"Subs/Another/2_English.srt":           "-",
		"Subs/English.srt":                     "-", // there could be another film
	} {
		files := Files{Beside: []string{name}}
		if rest, ok := strings.CutPrefix(name, "Subs/"); ok {
			files = Files{Folder: []string{rest}}
		}
		beside, folder := files.For(film, false)
		got := "-"
		if all := append(beside, folder...); len(all) > 0 {
			got = short(all[0])
		}
		if got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	if _, folder := (Files{Folder: []string{"2_English.srt", "French.forced.srt"}}).For(film, true); len(folder) != 2 ||
		short(folder[0]) != "subrip en" || short(folder[1]) != "subrip fr forced" {
		t.Errorf("a folder for one film: %+v", folder)
	}
}

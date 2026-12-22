package subtitle

import (
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func FuzzFileNames(f *testing.F) {
	f.Add("Film.mkv", "Film.en.forced.srt", "Film/2_English [SDH].srt")
	f.Add(".", "..srt", "/")
	f.Fuzz(func(t *testing.T, film, beside, folder string) {
		files := Files{Beside: []string{beside}, Folder: []string{folder}}
		for _, only := range []bool{false, true} {
			a, b := files.For(film, only)
			for _, s := range append(a, b...) {
				if s.Path != beside && s.Path != folder {
					t.Errorf("found %q", s.Path)
				}
				if s.Language != media.Language(s.Language) {
					t.Errorf("%q has the language %q", s.Path, s.Language)
				}
			}
		}
	})
}

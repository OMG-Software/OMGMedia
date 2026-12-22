package media

import "testing"

func FuzzTags(f *testing.F) {
	f.Add("English")
	f.Add("pt_BR")
	f.Add("a; A;;b")
	f.Fuzz(func(t *testing.T, s string) {
		if tag := Language(s); Language(tag) != tag {
			t.Errorf("%q is %q, and that's %q", s, tag, Language(tag))
		}
		for _, g := range Genres(s) {
			if g == "" {
				t.Errorf("%q has a genre without a name", s)
			}
		}
	})
}

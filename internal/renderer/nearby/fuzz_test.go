package nearby

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzPlain(f *testing.F) {
	f.Add("Living\x00 room\u202e\xff")
	f.Fuzz(func(t *testing.T, s string) {
		out := Plain(s)
		if !utf8.ValidString(out) || utf8.RuneCountInString(out) > maxName {
			t.Errorf("%q became %q", s, out)
		}
		for _, r := range out {
			if unicode.IsControl(r) {
				t.Errorf("%q became %q", s, out)
			}
		}
	})
}

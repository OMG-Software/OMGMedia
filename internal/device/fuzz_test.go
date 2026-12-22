package device

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzClean(f *testing.F) {
	f.Add("DLNADOC/1.50 \x1b[31m\xff\u202e")
	f.Fuzz(func(t *testing.T, s string) {
		out := clean(s)
		if len(out) > maxText || !utf8.ValidString(out) {
			t.Errorf("%q became %q", s, out)
		}
		for _, r := range out {
			if !unicode.IsPrint(r) {
				t.Errorf("%q became %q", s, out)
			}
		}
	})
}

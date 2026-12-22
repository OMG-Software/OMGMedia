package store

import (
	"path/filepath"
	"testing"
)

// Whatever is typed, it's searched for, and never read as an instruction to
// SQLite.
func FuzzSearch(f *testing.F) {
	for _, s := range []string{`a" OR title:*`, "NEAR(a b)", "ａ ß İ", "\x00", "a* -b ^c", "\xff", `"`, "é\u0301"} {
		f.Add(s)
	}
	db, err := Open(f.Context(), filepath.Join(f.TempDir(), "test.db"))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { db.Close() })
	f.Fuzz(func(t *testing.T, text string) {
		if _, err := db.Search(t.Context(), text, Page{Limit: 5}); err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if len(wordsOf(plain(text))) > 0 && !hasWords(text, text) {
			t.Errorf("%q doesn't have its own words", text)
		}
	})
}

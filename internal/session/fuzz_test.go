package session

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

func FuzzListAt(f *testing.F) {
	for _, s := range []string{"/libraries/1/items?shuffle=5", "/containers/2/children", "/playlists/3/items", "/search?q=\"a", "http://x/search?q=a", "//x/search", "/libraries/-1/items", "%zz"} {
		f.Add(s)
	}
	db, err := store.Open(f.Context(), filepath.Join(f.TempDir(), "test.db"))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { db.Close() })
	f.Fuzz(func(t *testing.T, path string) {
		list, err := listAt(db, 1, path)
		if err != nil {
			return
		}
		// There's nothing in it, but asking has to work, whatever is searched for.
		if got, err := list(t.Context(), store.Page{Limit: 5}); len(got.Items) > 0 || (err != nil && !errors.Is(err, store.ErrNotFound)) {
			t.Errorf("%q: %v, %v", path, got, err)
		}
	})
}

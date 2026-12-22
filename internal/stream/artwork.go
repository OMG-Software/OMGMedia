package stream

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Pictures finds a picture that a user chose, by its hash.
type Pictures func(ctx context.Context, hash string) ([]byte, error)

// Artwork answers a request with a JPEG picture for one of a library's files:
// the one that a user chose, or else the best that there is. If it returns an
// error, nothing has been sent.
func Artwork(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, chosen Pictures, root string, f store.File, info *media.Info, size artwork.Size) error {
	full := func(name string) string {
		if name == "" {
			return ""
		}
		return filepath.Join(root, filepath.FromSlash(name))
	}
	var src artwork.Source
	if f.Picture != "" {
		src = artwork.Chosen(f.Picture, func(ctx context.Context) ([]byte, error) { return chosen(ctx, f.Picture) })
	} else {
		var err error
		if src, err = artwork.Find(media.KindOf(f.Path), full(f.Path), f.Fingerprint, full(f.Sidecar), info); err != nil {
			return err
		}
	}
	path, err := cache.Get(r.Context(), src, size)
	if err != nil {
		return err
	}
	picture, err := os.Open(path)
	if err != nil {
		return err
	}
	defer picture.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "private, no-cache") // keep it, but check it's still right
	h.Set("ETag", `"`+strings.TrimSuffix(filepath.Base(path), ".jpg")+`"`)
	http.ServeContent(w, r, "", time.Time{}, picture)
	return nil
}

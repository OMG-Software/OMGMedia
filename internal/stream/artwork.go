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
// the one that a user chose, or else one beside or in the file, then one from the
// internet, and then a frame of the video. If it returns an error, nothing has
// been sent.
func Artwork(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, chosen Pictures, root string, f store.File, info *media.Info, size artwork.Size) error {
	if f.Picture != "" {
		return send(w, r, cache, artwork.Chosen(f.Picture, func(ctx context.Context) ([]byte, error) { return chosen(ctx, f.Picture) }), size)
	}
	src, err := artwork.Find(media.KindOf(f.Path), root, f.Path, f.Fingerprint, f.Sidecar, info)
	if f.Online != "" && (err != nil || src.Frame()) {
		sent := Online(w, r, cache, f.Online, size)
		if sent == nil || r.Context().Err() != nil {
			return sent
		}
		// It has just gone, so do without.
	}
	if err != nil {
		return err
	}
	return send(w, r, cache, src, size)
}

// Online answers a request with a picture from the internet.
func Online(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, hash string, size artwork.Size) error {
	return send(w, r, cache, cache.Online.Source(hash), size)
}

func send(w http.ResponseWriter, r *http.Request, cache *artwork.Cache, src artwork.Source, size artwork.Size) error {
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

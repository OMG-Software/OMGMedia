// Package stream sends media files over HTTP.
package stream

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// ErrGone means the file isn't there to send, whatever the database says.
var ErrGone = errors.New("the file isn't available")

// File answers a GET or HEAD request with a library's file, including any
// ranges asked for. If it returns an error, nothing has been sent.
//
// There is deliberately no write timeout. A paused player stops reading, and
// many TVs can't reconnect.
func File(w http.ResponseWriter, r *http.Request, root, name string) error {
	// os.Root refuses paths and links that lead out of the library.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	defer dir.Close()
	name = filepath.FromSlash(name)
	// Look before opening, since opening a pipe would wait for ever.
	stat, err := dir.Lstat(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	if !stat.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", ErrGone)
	}
	f, err := dir.Open(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	defer f.Close()
	if stat, err = f.Stat(); err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}

	h := w.Header()
	h.Set("Content-Type", media.MIMEType(name))
	// Resuming must not join two versions of a file.
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, stat.Size(), stat.ModTime().UnixNano()))
	http.ServeContent(w, r, "", stat.ModTime(), f)
	return nil
}

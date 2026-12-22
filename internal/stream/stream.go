// Package stream sends media files over HTTP.
package stream

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// ErrGone means the file isn't there to send, whatever the database says.
var ErrGone = errors.New("the file isn't available")

// Open opens a library's file. The error is ErrGone if it can't.
func Open(root, name string) (*os.File, fs.FileInfo, error) {
	f, stat, err := open(root, filepath.FromSlash(name))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrGone, err)
	}
	return f, stat, nil
}

func open(root, name string) (*os.File, fs.FileInfo, error) {
	// os.Root refuses paths and links that lead out of the library.
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	// Look before opening, since opening a pipe would wait for ever.
	stat, err := dir.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, nil, err
	}
	if stat, err = f.Stat(); err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, stat, nil
}

// File answers a GET or HEAD request with a library's file, including any
// ranges asked for. If it returns an error, nothing has been sent.
//
// There is deliberately no write timeout. A paused player stops reading, and
// many TVs can't reconnect.
func File(w http.ResponseWriter, r *http.Request, root, name string) error {
	return FileAs(w, r, root, name, media.MIMEType(name))
}

// FileAs is File with another type than the usual one.
func FileAs(w http.ResponseWriter, r *http.Request, root, name, mimeType string) error {
	f, stat, err := Open(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", mimeType)
	// Resuming must not join two versions of a file.
	h.Set("ETag", fmt.Sprintf(`"%x-%x"`, stat.Size(), stat.ModTime().UnixNano()))
	http.ServeContent(w, r, "", stat.ModTime(), f)
	return nil
}

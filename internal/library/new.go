package library

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// New checks the details of a library and returns it, ready to be saved. An
// empty name becomes the folder's. The error is written for whoever chose
// them.
func New(name string, kind media.LibraryKind, root string, dlnaVisible bool) (store.Library, error) {
	switch kind {
	case media.Videos, media.Music, media.Photos:
	default:
		return store.Library{}, errors.New("the kind must be videos, music or photos")
	}
	if !filepath.IsAbs(root) {
		return store.Library{}, errors.New("the folder must be a full path")
	}
	root = filepath.Clean(root)
	if stat, err := os.Stat(root); err != nil {
		return store.Library{}, fmt.Errorf("the folder can't be used: %w", whoMayNot(err))
	} else if !stat.IsDir() {
		return store.Library{}, fmt.Errorf("%s is not a folder", root)
	}
	if err := look(root); err != nil {
		return store.Library{}, fmt.Errorf("the folder can't be used: %w", whoMayNot(err))
	}
	if name = strings.TrimSpace(printable(name)); name == "" {
		name = printable(filepath.Base(root))
	}
	return store.Library{Name: name, Kind: kind, Root: root, DLNAVisible: dlnaVisible}, nil
}

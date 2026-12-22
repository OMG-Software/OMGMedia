//go:build !linux

package manage

import (
	"errors"
	"io/fs"
	"os"
)

// renameNew renames a file, and fails with fs.ErrExist if there's anything at
// the new name. Making a link never replaces anything, so that comes first.
func renameNew(root *os.Root, from, to string) error {
	if err := root.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return errors.Join(errCantRename, err)
	}
	if err := root.Remove(from); err != nil {
		// Take back the new name, which we made a moment ago.
		return errors.Join(err, root.Remove(to))
	}
	return nil
}

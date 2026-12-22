//go:build !linux

package manage

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"runtime"
	"syscall"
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

// free isn't known here, so a full drive is only noticed when writing fails.
func free(*os.File) (int64, error) { return math.MaxInt64, nil }

// driveFull reports whether something couldn't be written for lack of room.
func driveFull(err error) bool {
	if runtime.GOOS == "windows" {
		const handleDiskFull, diskFull = syscall.Errno(39), syscall.Errno(112)
		return errors.Is(err, handleDiskFull) || errors.Is(err, diskFull)
	}
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

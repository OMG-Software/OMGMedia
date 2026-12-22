//go:build linux || darwin

package disk

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Free returns how many bytes can still be written to the drive that a folder
// is on.
func Free(folder *os.File) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(folder.Fd()), &s); err != nil {
		return 0, &os.PathError{Op: "find the room on", Path: folder.Name(), Err: err}
	}
	blocks, size := s.Bavail, uint64(max(s.Bsize, 1))
	if blocks > math.MaxInt64/size {
		return math.MaxInt64, nil
	}
	return int64(blocks * size), nil
}

// Full reports whether something couldn't be written for lack of room.
func Full(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}

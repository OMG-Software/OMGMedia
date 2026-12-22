//go:build !linux && !darwin && !windows

package disk

import (
	"errors"
	"math"
	"os"
	"syscall"
)

// Free isn't known here, so a full drive is only noticed when writing fails.
func Free(*os.File) (int64, error) { return math.MaxInt64, nil }

// Full reports whether something couldn't be written for lack of room.
func Full(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

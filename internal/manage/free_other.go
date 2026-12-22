//go:build !linux && !windows

package manage

import (
	"errors"
	"math"
	"os"
	"syscall"
)

// free isn't known here, so a full drive is only noticed when writing fails.
func free(*os.File) (int64, error) { return math.MaxInt64, nil }

// driveFull reports whether something couldn't be written for lack of room.
func driveFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

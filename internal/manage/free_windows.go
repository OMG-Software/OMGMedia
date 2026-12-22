package manage

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/windows"
)

// free returns how many bytes can still be written to the drive that a folder
// is on.
func free(folder *os.File) (int64, error) {
	name, err := windows.UTF16PtrFromString(folder.Name())
	if err != nil {
		return 0, err
	}
	var left uint64
	if err := windows.GetDiskFreeSpaceEx(name, &left, nil, nil); err != nil {
		return 0, &os.PathError{Op: "find the room on", Path: folder.Name(), Err: err}
	}
	return int64(min(left, math.MaxInt64)), nil
}

// driveFull reports whether something couldn't be written for lack of room.
func driveFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}

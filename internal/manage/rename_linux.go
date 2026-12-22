package manage

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// renameNew renames a file, and fails with fs.ErrExist if there's anything at
// the new name. There's no moment in which something could appear there and be
// lost. errCantRename means that the drive has no way to promise that.
//
// The folders are opened through root, so that nothing leads out of it, and
// the last part of a name is never followed if it's a link.
func renameNew(root *os.Root, from, to string) error {
	a, err := root.Open(path.Dir(from))
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := root.Open(path.Dir(to))
	if err != nil {
		return err
	}
	defer b.Close()
	source, target := int(a.Fd()), int(b.Fd())
	err = unix.Renameat2(source, path.Base(from), target, path.Base(to), unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		err = linkNew(source, path.Base(from), target, path.Base(to))
	}
	if err != nil {
		return &fs.PathError{Op: "rename", Path: from, Err: err}
	}
	return nil
}

// linkNew does the same on drives that can't rename in that way, such as NFS.
// For a moment the file has both names.
func linkNew(source int, from string, target int, to string) error {
	err := unix.Linkat(source, from, target, to, 0)
	switch {
	case errors.Is(err, unix.EPERM), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.EINVAL):
		return errCantRename
	case err != nil:
		return err
	}
	if err := unix.Unlinkat(source, from, 0); err != nil {
		// Take back the new name, which we made a moment ago.
		return errors.Join(err, unix.Unlinkat(target, to, 0))
	}
	return nil
}

// free returns how many bytes can still be written to the drive that a folder
// is on.
func free(folder *os.File) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(folder.Fd()), &s); err != nil {
		return 0, err
	}
	blocks, size := s.Bavail, uint64(max(s.Bsize, 1))
	if blocks > math.MaxInt64/size {
		return math.MaxInt64, nil
	}
	return int64(blocks * size), nil
}

// driveFull reports whether something couldn't be written for lack of room.
func driveFull(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}

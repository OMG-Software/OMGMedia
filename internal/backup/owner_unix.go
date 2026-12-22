//go:build unix

package backup

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// adopt gives everything in from to the owner of dir, if we're root. The server
// usually runs as another user, who has to be able to open it.
func adopt(dir, from string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	stat, err := os.Stat(dir)
	if err != nil {
		return err
	}
	owner, ok := stat.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return filepath.WalkDir(from, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(name, int(owner.Uid), int(owner.Gid))
	})
}

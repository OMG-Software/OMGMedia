// Package rootfile opens files in folders that others can change.
package rootfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

var errNotRegular = errors.New("not a regular file")

// Open opens a file in a folder, whatever has been put in its place meanwhile:
// a link that leads out of the folder is refused, and so is anything that isn't
// an ordinary file. It never waits, as opening a pipe usually would. name can
// have slashes in it.
func Open(folder, name string) (*os.File, fs.FileInfo, error) {
	dir, err := os.OpenRoot(folder)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	name = filepath.FromSlash(name)
	// Opening some devices does something, so look first.
	stat, err := dir.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, nil, errNotRegular
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|dontWait, 0)
	if err != nil {
		return nil, nil, err
	}
	stat, err = f.Stat()
	if err == nil && !stat.Mode().IsRegular() {
		err = errNotRegular
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, stat, nil
}

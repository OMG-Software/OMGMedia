package library

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// maxFolders is far more than anyone would look through.
const maxFolders = 2000

// Folders lists the folders inside one, to help someone choose a library's.
// An empty path means the user's home folder. It returns the path listed.
//
// Hidden folders are left out, as are names that aren't valid UTF-8, since
// a browser couldn't send them back.
func Folders(path string) (listed string, names []string, err error) {
	if path == "" {
		if path, err = os.UserHomeDir(); err != nil {
			path = string(filepath.Separator) // such as a service with no home
		}
	}
	if !filepath.IsAbs(path) {
		return "", nil, errors.New("the folder must be a full path")
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", nil, whoMayNot(err)
	}
	names = []string{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			// A library's own folder may be a link.
			stat, err := os.Stat(filepath.Join(path, name))
			isDir = err == nil && stat.IsDir()
		}
		if isDir {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return path, names[:min(len(names), maxFolders)], nil
}

// look checks that what's in a folder can be listed.
func look(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// whoMayNot adds who the server runs as to an error that says that something
// isn't allowed. That's often a user of its own, and not the person who's
// reading this, who can open the folder without any trouble.
func whoMayNot(err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	me, unknown := user.Current()
	if unknown != nil {
		return err
	}
	return fmt.Errorf("%w. The server runs as the user %s, who has to be allowed to open it", err, me.Username)
}

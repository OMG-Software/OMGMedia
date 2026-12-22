package library

import (
	"errors"
	"os"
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
		return "", nil, err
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

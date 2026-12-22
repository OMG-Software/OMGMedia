package library

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestFolders(t *testing.T) {
	dir := t.TempDir()
	made := []string{"music", "Films", ".hidden", "bad\xff"}
	if runtime.GOOS == "windows" {
		made = made[:3] // every name there is text
	}
	for _, name := range made {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{
		os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0o600),
		os.Symlink(filepath.Join(dir, "music"), filepath.Join(dir, "link")),
		os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "broken")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	path, names, err := Folders(filepath.Join(dir, "music", ".."))
	if err != nil || path != dir || !slices.Equal(names, []string{"Films", "link", "music"}) {
		t.Errorf("got %s, %q, %v", path, names, err)
	}
	if path, names, err := Folders(filepath.Join(dir, "music")); err != nil || names == nil || len(names) != 0 {
		t.Errorf("an empty folder: %s, %q, %v", path, names, err)
	}
	if path, _, err := Folders(""); err != nil || !filepath.IsAbs(path) {
		t.Errorf("home: %s, %v", path, err)
	}
	for _, bad := range []string{"music", filepath.Join(dir, "gone"), filepath.Join(dir, "file.txt")} {
		if _, _, err := Folders(bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

func TestForbiddenFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("nothing is forbidden here")
	}
	for _, mode := range []os.FileMode{0, 0o100} { // the second can be passed through, but not listed
		dir := t.TempDir()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		_, _, err := Folders(dir)
		_, err2 := New("", media.Videos, dir, false)
		for _, err := range []error{err, err2} {
			if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "The server runs as the user ") {
				t.Errorf("mode %o: %v", mode, err)
			}
		}
	}
}

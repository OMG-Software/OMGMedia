package manage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// Some drives, such as NFS, can't rename without the risk of replacing
// something.
func TestLinkNew(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"a": "a", "b": "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	fd := int(folder.Fd())
	if err := linkNew(fd, "a", fd, "b"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("over another: %v", err)
	}
	if err := linkNew(fd, "x", fd, "c"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("from nothing: %v", err)
	}
	if err := linkNew(fd, "a", fd, "c"); err != nil {
		t.Error(err)
	}
	for name, want := range map[string]string{"a": "", "b": "b", "c": "a"} {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s has %q, want %q", name, got, want)
		}
	}
	var stat unix.Stat_t
	if err := unix.Stat(filepath.Join(dir, "c"), &stat); err != nil || stat.Nlink != 1 {
		t.Errorf("c has %d links, %v", stat.Nlink, err)
	}
}

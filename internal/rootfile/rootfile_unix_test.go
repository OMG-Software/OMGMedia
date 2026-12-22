//go:build unix

package rootfile

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOpen(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(elsewhere, "secret"), []byte("secret"), 0o600))
	must(os.Mkdir(filepath.Join(root, "a"), 0o700))
	must(os.WriteFile(filepath.Join(root, "a", "film"), []byte("film"), 0o600))
	must(syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600))
	must(os.Symlink(filepath.Join(elsewhere, "secret"), filepath.Join(root, "link")))
	must(os.Symlink(elsewhere, filepath.Join(root, "folder")))

	f, stat, err := Open(root, "a/film")
	must(err)
	defer f.Close()
	if data, err := io.ReadAll(f); string(data) != "film" || stat.Size() != 4 || err != nil {
		t.Errorf("got %q, %v", data, err)
	}
	for _, name := range []string{"pipe", "link", "folder/secret", "a", "a/none", "../x"} {
		if f, _, err := Open(root, name); err == nil {
			f.Close()
			t.Errorf("%s was opened", name)
		}
	}
}

// Something can take a file's place at any moment, so this keeps changing it.
func TestOpenNeverWaits(t *testing.T) {
	root := t.TempDir()
	file, pipe, name := filepath.Join(root, "file"), filepath.Join(root, "pipe"), filepath.Join(root, "x")
	stop := make(chan struct{})
	changing := make(chan struct{})
	go func() {
		defer close(changing)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.WriteFile(file, nil, 0o600)
			_ = os.Rename(file, name)
			_ = syscall.Mkfifo(pipe, 0o600)
			_ = os.Rename(pipe, name)
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20_000 {
			if f, stat, err := Open(root, "x"); err == nil {
				if !stat.Mode().IsRegular() {
					t.Error("a pipe was opened")
				}
				f.Close()
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Error("it waits for a pipe")
	}
	close(stop)
	<-changing
}

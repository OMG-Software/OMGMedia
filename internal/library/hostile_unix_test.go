//go:build unix

package library

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Whoever can write to a library may put a pipe or a link where a file was, just
// after it was found. Reading a pipe would never end, and nothing else would be
// scanned until the server starts again.
func TestFilesThatTurnIntoOthers(t *testing.T) {
	f := newFixture(t, media.Music)
	elsewhere := filepath.Join(t.TempDir(), "secret.mp3")
	f.must(os.WriteFile(elsewhere, []byte("12345"), 0o600))
	f.write("a/pipe.mp3", "12345")
	f.write("a/link.mp3", "12345")
	f.write("b/song.mp3", "12345")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	var got Summary
	go func() {
		defer close(done)
		var err error
		got, err = f.scan.Scan(ctx, f.lib, func(dir string) {
			if filepath.Base(dir) != "b" {
				return
			}
			for _, name := range []string{"a/pipe.mp3", "a/link.mp3"} {
				f.must(os.Remove(filepath.Join(f.root, name)))
			}
			f.must(syscall.Mkfifo(filepath.Join(f.root, "a/pipe.mp3"), 0o600))
			f.must(os.Symlink(elsewhere, filepath.Join(f.root, "a/link.mp3")))
		})
		if err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the scan never ends")
	}
	if want := (Summary{Added: 1, Unsettled: 2}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

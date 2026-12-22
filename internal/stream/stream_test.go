package stream

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestRanges(t *testing.T) {
	root := t.TempDir()
	content := make([]byte, 300_000)
	for i := range content {
		content[i] = byte(i * 7 / 3)
	}
	if err := os.WriteFile(filepath.Join(root, "film.mkv"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := File(w, r, root, "film.mkv"); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	size := len(content)
	tests := []struct {
		name, method, ask string
		status, from, to  int // the bytes expected are from up to but not including to
	}{
		{"whole file", "GET", "", 200, 0, size},
		{"first bytes", "GET", "bytes=0-99", 206, 0, 100},
		{"one byte", "GET", "bytes=0-0", 206, 0, 1},
		{"middle", "GET", "bytes=1000-199999", 206, 1000, 200_000},
		{"open-ended", "GET", "bytes=299000-", 206, 299_000, size},
		{"everything as a range", "GET", "bytes=0-", 206, 0, size},
		{"last bytes", "GET", "bytes=-500", 206, size - 500, size},
		{"past the end is cut short", "GET", "bytes=299999-999999", 206, size - 1, size},
		{"beyond the end", "GET", "bytes=300000-", 416, 0, 0},
		{"head", "HEAD", "", 200, 0, size},
		{"head with a range", "HEAD", "bytes=10-19", 206, 10, 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.ask != "" {
				req.Header.Set("Range", tt.ask)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tt.status)
			}
			if tt.status == 416 {
				if got := resp.Header.Get("Content-Range"); got != "bytes */300000" {
					t.Errorf("Content-Range is %q", got)
				}
				return
			}
			want := content[tt.from:tt.to]
			if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(want)) {
				t.Errorf("Content-Length is %s, want %d", got, len(want))
			}
			if tt.method == "HEAD" {
				want = nil
			}
			if !bytes.Equal(body, want) {
				t.Errorf("got the wrong %d bytes", len(body))
			}
			if resp.Header.Get("Content-Type") != "video/x-matroska" || resp.Header.Get("Accept-Ranges") != "bytes" {
				t.Errorf("headers are %v", resp.Header)
			}
		})
	}

	t.Run("resuming a file that changed", func(t *testing.T) {
		req, _ := http.NewRequest("GET", server.URL, nil)
		req.Header.Set("Range", "bytes=10-19")
		req.Header.Set("If-Range", `"an-older-version"`)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Errorf("status %d, want the whole new file", resp.StatusCode)
		}
	})
}

func TestStaysInsideTheLibrary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "library")
	secret := filepath.Join(base, "secret.mp4")
	for _, err := range []error{
		os.Mkdir(root, 0o755), os.WriteFile(secret, []byte("secret"), 0o600),
		os.WriteFile(filepath.Join(root, "bad\xff.mp4"), []byte("odd name"), 0o600),
		os.Symlink(secret, filepath.Join(root, "link.mp4")), os.Symlink(base, filepath.Join(root, "dir")),
		os.Mkdir(filepath.Join(root, "folder.mp4"), 0o755),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	get := func(root, name string) (*httptest.ResponseRecorder, error) {
		w := httptest.NewRecorder()
		return w, File(w, httptest.NewRequest("GET", "/", nil), root, name)
	}
	for _, name := range []string{"../secret.mp4", secret, "link.mp4", "dir/secret.mp4", "folder.mp4", "nothing.mp4", ""} {
		if w, err := get(root, name); !errors.Is(err, ErrGone) || w.Body.Len() > 0 {
			t.Errorf("%q: sent %q, %v", name, w.Body, err)
		}
	}
	if _, err := get(filepath.Join(base, "unmounted"), "a.mp4"); !errors.Is(err, ErrGone) {
		t.Errorf("got %v", err)
	}
	if w, err := get(root, "bad\xff.mp4"); err != nil || w.Body.String() != "odd name" {
		t.Errorf("a name that isn't UTF-8: %q, %v", w.Body, err)
	}
}

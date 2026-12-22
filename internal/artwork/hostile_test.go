package artwork

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// png makes a picture that's all black. Each pixel is shape times as wide as
// it's high.
func png(width, height, shape uint32) []byte {
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&out, binary.BigEndian, uint32(len(data)))
		sum := crc32.NewIEEE()
		sum.Write([]byte(kind))
		sum.Write(data)
		out.WriteString(kind)
		out.Write(data)
		_ = binary.Write(&out, binary.BigEndian, sum.Sum32())
	}
	head := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, width), height)
	chunk("IHDR", append(head, 1, 0, 0, 0, 0))                                                            // one bit for each pixel
	chunk("pHYs", append(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, shape), 1), 0)) // as ffmpeg reads it
	var body bytes.Buffer
	z := zlib.NewWriter(&body)
	row := make([]byte, 1+(width+7)/8)
	for range height {
		_, _ = z.Write(row)
	}
	z.Close()
	chunk("IDAT", body.Bytes())
	chunk("IEND", nil)
	return out.Bytes()
}

// A picture of a megabyte can be one that takes gigabytes of memory.
func TestHugePictures(t *testing.T) {
	testmedia.Dir(t) // which skips this without ffmpeg
	root := t.TempDir()
	write := func(name string, data []byte) Source {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		src, err := Find(media.Photo, root, name, name, "", &media.Info{})
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	c := openCache(t, 1<<30)
	if _, err := c.Get(t.Context(), write("huge.png", png(16000, 16000, 1)), Thumbnail); err == nil {
		t.Error("a picture of 256 megapixels was opened")
	}

	// This one is small, but says that its pixels are 2500 times as wide as high.
	src := write("wide.png", png(8, 20000, 2500))
	path, err := c.Get(t.Context(), src, Thumbnail)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, path).Bounds(); b.Dx() != 160 || b.Dy() != 160 {
		t.Errorf("it's shown as %v", b)
	}
	if runtime.GOOS == "linux" { // where a program can be kept from using much
		sh, err := exec.LookPath("prlimit")
		if err != nil {
			t.Skip("needs prlimit")
		}
		wrapper := filepath.Join(t.TempDir(), "ffmpeg")
		script := "#!/bin/sh\nexec " + sh + " --data=900000000 ffmpeg -threads 1 \"$@\"\n"
		if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		c := openCache(t, 1<<30)
		c.program = wrapper
		if _, err := c.Get(t.Context(), src, Thumbnail); err != nil {
			t.Errorf("it takes too much memory: %v", err)
		}
	}
}

func TestFailuresAreRemembered(t *testing.T) {
	testmedia.Dir(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.jpg"), []byte("not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := Find(media.Photo, root, "a.jpg", "print", "", &media.Info{})
	if err != nil {
		t.Fatal(err)
	}
	c := openCache(t, 1<<30)
	_, first := c.Get(t.Context(), src, Small)
	if first == nil {
		t.Fatal("a file that isn't a picture became one")
	}
	c.program = "omgmedia-no-such-program"
	if _, err := c.Get(t.Context(), src, Small); err != first {
		t.Errorf("it was tried again: %v", err)
	}
	for name, f := range c.failed {
		f.until = time.Now()
		c.failed[name] = f
	}
	if _, err := c.Get(t.Context(), src, Small); err == first {
		t.Error("it's never tried again")
	}
}

// Whoever can write to a library could otherwise have it show them any picture
// that the server can read, wherever that is.
func TestLinksLeadNowhere(t *testing.T) {
	samples := testmedia.Dir(t)
	root := t.TempDir()
	if err := os.Symlink(samples, filepath.Join(root, "folder")); err != nil {
		t.Skip("there are no links here: ", err)
	}
	if err := os.Symlink(filepath.Join(samples, "photo.jpg"), filepath.Join(root, "link.jpg")); err != nil {
		t.Fatal(err)
	}
	c := openCache(t, 1<<30)
	for _, name := range []string{"link.jpg", "folder/photo.jpg", "folder/h264-aac.mp4"} {
		src, err := Find(media.KindOf(name), root, name, name, "", &media.Info{Duration: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Get(t.Context(), src, Small); !errors.Is(err, ErrNone) {
			t.Errorf("%s: got %v", name, err)
		}
		// Beside a film, it's as if it weren't there.
		if src, err := Find(media.Video, root, "film.mp4", "film", name, &media.Info{}); err != nil || strings.Contains(src.identity, name) {
			t.Errorf("%s: got %+v, %v", name, src, err)
		}
	}
}

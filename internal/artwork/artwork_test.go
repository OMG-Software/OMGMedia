package artwork

import (
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func decode(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func openCache(t *testing.T, limit int64) *Cache {
	t.Helper()
	c, err := OpenCache(filepath.Join(t.TempDir(), "cache"), limit, "ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestArtwork(t *testing.T) {
	samples := testmedia.Dir(t) // shared, since making it is the slow part
	find := func(t *testing.T, name, sidecar string) Source {
		t.Helper()
		path, kind := filepath.Join(samples, name), media.KindOf(name)
		info, err := probe.Prober{Program: "ffprobe"}.Probe(t.Context(), path, kind)
		if err != nil {
			t.Fatal(err)
		}
		if sidecar != "" {
			sidecar = filepath.Join(samples, sidecar)
		}
		src, err := Find(kind, path, name, sidecar, info)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}

	t.Run("sources and sizes", func(t *testing.T) {
		c := openCache(t, 1<<30)
		for _, tt := range []struct {
			name, sidecar string
			size          Size
			w, h          int
		}{
			{"h264-aac.mp4", "", Thumbnail, 160, 90},
			{"rotated.mp4", "", Thumbnail, 90, 160},
			{"hevc-hdr10-aac.mp4", "", Small, 320, 180}, // not enlarged
			{"tone.flac", "", Thumbnail, 160, 160},      // embedded cover
			{"tone.mp3", "", Medium, 300, 300},
			{"tone.m4a", "photo.png", Thumbnail, 160, 120},
			{"tone.mp3", "photo.jpg", Medium, 1024, 768}, // the sidecar wins
			{"photo.jpg", "", Small, 640, 480},
			{"photo-turned.jpg", "", Small, 360, 480},
			{"photo.png", "", Thumbnail, 160, 120},
		} {
			path, err := c.Get(t.Context(), find(t, tt.name, tt.sidecar), tt.size)
			if err != nil {
				t.Errorf("%s: %v", tt.name, err)
				continue
			}
			if b := decode(t, path).Bounds(); b.Dx() != tt.w || b.Dy() != tt.h {
				t.Errorf("%s: got %dx%d, want %dx%d", tt.name, b.Dx(), b.Dy(), tt.w, tt.h)
			}
		}
	})

	t.Run("orientation", func(t *testing.T) {
		c := openCache(t, 1<<30)
		get := func(name string) image.Image {
			path, err := c.Get(t.Context(), find(t, name, ""), Medium)
			if err != nil {
				t.Fatal(err)
			}
			return decode(t, path)
		}
		plain, turned := get("photo.jpg"), get("photo-turned.jpg")
		// Turned clockwise, the bottom left corner becomes the top left.
		b, tb := plain.Bounds(), turned.Bounds()
		r1, g1, b1, _ := plain.At(b.Min.X+20, b.Max.Y-20).RGBA()
		r2, g2, b2, _ := turned.At(tb.Min.X+15, tb.Min.Y+15).RGBA()
		for _, d := range []int{int(r1) - int(r2), int(g1) - int(g2), int(b1) - int(b2)} {
			if max(d, -d) > 0x3000 {
				t.Fatalf("corners differ: %x %x %x and %x %x %x", r1, g1, b1, r2, g2, b2)
			}
		}
	})

	t.Run("made once", func(t *testing.T) {
		c := openCache(t, 1<<30)
		src := find(t, "photo.jpg", "")
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				if _, err := c.Get(t.Context(), src, Small); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		files, err := c.files()
		if err != nil || len(files) != 1 || c.size != files[0].size {
			t.Errorf("cache holds %v (%d bytes), %v", files, c.size, err)
		}
		c.program = "omgmedia-no-such-program"
		if _, err := c.Get(t.Context(), src, Small); err != nil {
			t.Errorf("a cached thumbnail was made again: %v", err)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		c := openCache(t, 1<<30)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		src := find(t, "photo.jpg", "")
		if _, err := c.Get(ctx, src, Small); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
		if _, err := c.Get(t.Context(), src, Small); err != nil {
			t.Errorf("one caller giving up spoiled it for the next: %v", err)
		}
	})

	t.Run("size limit", func(t *testing.T) {
		c := openCache(t, 40_000)
		keep := filepath.Join(c.dir, "someone-elses.jpg")
		if err := os.WriteFile(keep, make([]byte, 50_000), 0o600); err != nil {
			t.Fatal(err)
		}
		src := find(t, "photo.jpg", "")
		used, err := c.Get(t.Context(), src, Thumbnail)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 30 {
			src.identity = "other" + string(rune('a'+i))
			if _, err := c.Get(t.Context(), src, Thumbnail); err != nil {
				t.Fatal(err)
			}
			now := time.Now() // stands in for being asked for again
			if err := os.Chtimes(used, now, now); err != nil {
				t.Fatalf("the most used thumbnail was dropped: %v", err)
			}
		}
		files, err := c.files()
		if err != nil {
			t.Fatal(err)
		}
		var total int64
		for _, f := range files {
			total += f.size
		}
		if total > c.limit || total != c.size || len(files) < 2 || len(files) > 29 {
			t.Errorf("%d files of %d bytes, counted as %d", len(files), total, c.size)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("deleted a file it doesn't own: %v", err)
		}
		again, err := OpenCache(c.dir, c.limit, "ffmpeg")
		if err != nil || again.size != total {
			t.Errorf("reopened at %d bytes, %v", again.size, err)
		}
	})
}

func TestNoArtwork(t *testing.T) {
	if _, err := Find(media.Audio, "/a.mp3", "x", "", &media.Info{}); !errors.Is(err, ErrNone) {
		t.Errorf("got %v", err)
	}
}

package transcode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// copyOf makes a copy of a file, as the prepared package does.
func (f *fixture) copyOf(name string) string {
	f.t.Helper()
	src, m := f.source(name)
	plan, needed := playback.ForCopy(m)
	if !needed {
		f.t.Fatalf("%s: needs no copy", name)
	}
	dir := f.t.TempDir()
	part, err := os.Create(filepath.Join(dir, "part"))
	if err != nil {
		f.t.Fatal(err)
	}
	defer part.Close()
	p := &Preparation{}
	if err := f.Prepare(f.t.Context(), src, plan, part, p); err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
	if got := p.Progress(); !within(got.Reached-src.Info.Duration, time.Second) || got.Paused {
		f.t.Errorf("%s: %+v", name, got)
	}
	if err := f.Index(f.t.Context(), part, dir, "whole.mp4"); err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
	return filepath.Join(dir, "whole.mp4")
}

func TestPrepare(t *testing.T) {
	f := newFixture(t, nil)
	h264 := []string{"-c:v", "libx264", "-preset", "veryfast"}
	testmedia.Clock(t, filepath.Join(f.library, "dts.mkv"), 14, append(h264, "-c:a", "dca", "-strict", "-2", "-ac", "6")...)
	testmedia.Clock(t, filepath.Join(f.library, "hevc.mkv"), 14, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-c:a", "ac3", "-ac", "2")
	testmedia.Clock(t, filepath.Join(f.library, "aac.mkv"), 14, append(h264, "-c:a", "aac", "-ac", "2")...)
	run(t, "ffmpeg", "-v", "error", "-i", filepath.Join(f.library, "aac.mkv"), "-c", "copy", filepath.Join(f.library, "aac.ts"))
	testmedia.Clock(t, filepath.Join(f.library, "old.avi"), 14, "-c:v", "mpeg4", "-c:a", "libmp3lame", "-ac", "2")
	for _, name := range []string{"dts.mkv", "hevc.mkv", "aac.mkv", "aac.ts", "old.avi"} {
		path := f.copyOf(name)
		var codecs []string
		for _, s := range look(t, path).Streams {
			if codecs = append(codecs, s.Codec); s.Channels > 2 {
				t.Errorf("%s: %d channels", name, s.Channels)
			}
		}
		if got := strings.Join(codecs, " "); got != "h264 aac" {
			t.Errorf("%s became %s", name, got)
		}
		if start, late := clock(t, path); !within(start, 80*time.Millisecond) || !within(late, 80*time.Millisecond) {
			t.Errorf("%s: it starts at %s, with the sound %s late", name, start, late)
		}
		data, err := os.ReadFile(path)
		if index, film := bytes.Index(data, []byte("moov")), bytes.Index(data, []byte("mdat")); err != nil || index < 0 || index > film {
			t.Errorf("%s: the index is at %d and the film at %d, %v", name, index, film, err)
		}
		if bytes.Contains(data, []byte("moof")) {
			t.Errorf("%s: it's still in pieces", name)
		}
	}
}

// counter counts what's written to it.
type counter struct{ n atomic.Int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return len(p), nil
}

func TestPreparingMakesWay(t *testing.T) {
	f := newFixture(t, func(m *Manager) { m.DiskLimit = 6 << 20 }) // so that it soon has enough
	noisy := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24:duration=60,noise=alls=40:allf=t", "-c:v", "mpeg4", "-q:v", "3"}
	run(t, "ffmpeg", append(noisy, filepath.Join(f.library, "live.avi"))...)
	run(t, "ffmpeg", append(noisy, filepath.Join(f.library, "later.avi"))...)
	src, m := f.source("later.avi")
	plan, _ := playback.ForCopy(m)

	// As if someone was waiting for something.
	other := &Job{}
	f.live.set(other, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, out, done := &Preparation{}, &counter{}, make(chan error, 1)
	go func() { done <- f.Prepare(ctx, src, plan, out, p) }()
	wait := func(what string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(time.Minute); !ready(); {
			if time.Now().After(deadline) {
				t.Fatalf("it never %s: %+v", what, p.Progress())
			}
			select {
			case err := <-done:
				t.Fatalf("it ended before it %s: %v", what, err)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	wait("waits before it starts", func() bool { return p.Progress().Paused })
	if out.n.Load() != 0 {
		t.Error("it started while someone was waiting")
	}
	f.live.set(other, false)
	wait("starts", func() bool { return out.n.Load() > 0 })

	// A real conversion, which stops once it has enough.
	j := f.open(f.request("live.avi", playback.Browser, hls, 0))
	wait("stands still while a film is converted", func() bool { return p.Progress().Paused || j.status().State == Waiting })
	wait("goes on once the film waits for the player", func() bool { return j.status().State == Waiting && !p.Progress().Paused })
	before := out.n.Load()
	wait("really goes on", func() bool { return out.n.Load() > before })
	f.Release("me")

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelling it gives %v", err)
	}
	if f.live.closed() != nil {
		<-j.done
		if f.live.closed() != nil {
			t.Error("something that has ended is still in the way")
		}
	}
}

func TestWhatCantBePrepared(t *testing.T) {
	f := newFixture(t, func(m *Manager) { m.DiskLimit = 1 << 30 })
	testmedia.Clock(t, filepath.Join(f.library, "a.avi"), 4, "-c:v", "mpeg4", "-c:a", "libmp3lame")
	src, m := f.source("a.avi")
	plan, _ := playback.ForCopy(m)
	try := func(src Source, plan playback.Decision) error {
		return f.Prepare(t.Context(), src, plan, io.Discard, &Preparation{})
	}
	if err := try(src, plan); err != nil {
		t.Fatal(err)
	}
	cant := func(err error) bool { _, ok := errors.AsType[*CantPrepareError](err); return ok }
	set := func(change func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		change()
	}
	hdr := plan
	video := *plan.Video
	video.ToneMap = true
	hdr.Video = &video
	set(func() { f.toneMap = false })
	if err := try(src, hdr); !cant(err) {
		t.Errorf("HDR without zscale: %v", err)
	}
	set(func() { f.noSoftware = true })
	if err := try(src, plan); !cant(err) {
		t.Errorf("without libx264: %v", err)
	}
	kept := playback.Decision{Method: playback.Remux, Container: media.MP4, Video: &playback.Track{Index: 0, Copy: true, Codec: "mpeg4"}}
	if err := try(src, kept); err != nil {
		t.Errorf("a picture that's kept: %v", err)
	}
	set(func() { f.noSoftware = false })
	if err := os.WriteFile(filepath.Join(f.library, "a.avi"), []byte("not a film"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := try(src, plan); err == nil || cant(err) {
		t.Errorf("a file that's broken: %v", err)
	}
	src.Path = "gone.avi"
	if err := try(src, plan); err == nil {
		t.Error("a file that's gone could be converted")
	}
	if err := (&Manager{}).Prepare(t.Context(), src, plan, io.Discard, &Preparation{}); !errors.Is(err, ErrOff) {
		t.Errorf("turned off: %v", err)
	}
}

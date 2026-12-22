package transcode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

// A film can say that its pictures take no time, and then there would never be
// enough of them for a piece.
func TestPicturesThatTakeNoTime(t *testing.T) {
	testmedia.Needed(t)
	data := run(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=20,noise=alls=60:allf=t",
		"-c:v", "libx264", "-preset", "ultrafast", "-b:v", "3M", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-frag_duration", "500000", "-f", "mp4", "-")
	at := bytes.Index(data, []byte("mdhd"))
	copy(data[at+16:], "\xff\xff\xff\xff") // how many parts a second has

	for _, limit := range []int64{3 << 20, 30 << 10} {
		f := newFixture(t, func(m *Manager) { m.DiskLimit = limit })
		j := newJob(f.Manager, Request{Plan: playback.Decision{Container: media.HLS}}, "")
		if err := os.Mkdir(j.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- j.divide(bytes.NewReader(data)) }()
		if limit < 1<<20 {
			if err := <-done; !errors.Is(err, errTooLarge) {
				t.Errorf("got %v", err)
			}
		} else {
			if err := j.await(t.Context(), 20*time.Second, func() bool { return j.size > f.allowance() }); err != nil {
				t.Fatal(err)
			}
			j.mu.Lock()
			size, pieces := j.size, len(j.pieces)
			j.mu.Unlock()
			if size > 2*f.allowance() || pieces < 2 {
				t.Errorf("%d bytes in %d pieces", size, pieces)
			}
			select {
			case err := <-done:
				t.Errorf("it didn't wait: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			j.cancel(errUnwanted)
			<-done
		}
		if err := os.RemoveAll(j.dir); err != nil {
			t.Fatal(err)
		}
	}
}

// Before a conversion starts, ffprobe looks for a place to start from. The limit
// on conversions doesn't count that, and it can take a while.
func TestManySeeks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ffprobe is a shell script here")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "ffprobe")
	script := fmt.Sprintf("#!/bin/sh\nmkdir '%[1]s'/run.$$\nls '%[1]s' | grep -c run >> '%[1]s/log'\nsleep 0.05\nrmdir '%[1]s'/run.$$\nexit 1\n", dir)
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, nil)
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 5, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2")
	r := f.request("a.mkv", playback.Browser, hls, 2*time.Second)
	if !r.Plan.Video.Copy {
		t.Fatal("it doesn't need to look")
	}
	f.FFprobe = program
	r.Owner.Guest = true
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			r := r
			r.Owner.ID = fmt.Sprint(i)
			r.Start += time.Duration(i) * time.Millisecond
			_, _ = f.Open(t.Context(), r)
		})
	}
	wg.Wait()
	data, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	counts := strings.Fields(string(data))
	if len(counts) != 40 {
		t.Errorf("it ran %d times", len(counts))
	}
	for _, n := range counts {
		if n != "1" && n != "2" {
			t.Errorf("%s ran at once", n)
		}
	}

	// Whoever gives up doesn't keep a place, and guests don't take those of users.
	for range maxSeeks {
		f.guestSeeks <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := f.Open(ctx, r); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	r.Owner = Owner{ID: "ann"}
	if _, err := f.Open(t.Context(), r); err != nil {
		t.Error(err)
	}
}

// One device may not keep others from watching, when it has more than one film.
func TestGuestsShare(t *testing.T) {
	f := newFixture(t, nil)
	testmedia.Clock(t, filepath.Join(f.library, "a.mkv"), 14, "-c:v", "libx264", "-preset", "veryfast", "-c:a", "dca", "-strict", "-2")
	r := f.request("a.mkv", playback.Browser, hls, 0)
	open := func(id string, start time.Duration) (*Job, error) {
		r := r
		r.Owner, r.Start = Owner{ID: id, Jobs: 2, Guest: true}, start
		return f.Open(t.Context(), r)
	}
	first, err := open("greedy", 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := open("greedy", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	first.change(func() { first.used = time.Now() })
	second.change(func() { second.used = time.Now().Add(-time.Second) }) // as Windows' clock has large steps
	if _, err := open("tv", 9*time.Second); err != nil {
		t.Fatal(err)
	}
	if first.ctx.Err() != nil || second.ctx.Err() == nil {
		t.Error("the wrong one was ended")
	}
	// Now each has one, and that's how it stays.
	if _, err := open("other", 12500*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Errorf("got %v", err)
	}
}

// Package testmedia generates small media files for tests, using ffmpeg's
// built-in test sources so that nothing copyrighted is involved.
package testmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
)

// probe is the part of ffprobe's output that the sample checks need.
type probe struct {
	Format struct {
		Name string `json:"format_name"`
	} `json:"format"`
	Streams []struct {
		Type           string         `json:"codec_type"`
		Codec          string         `json:"codec_name"`
		PixFmt         string         `json:"pix_fmt"`
		ColorTransfer  string         `json:"color_transfer"`
		ColorPrimaries string         `json:"color_primaries"`
		AvgFrameRate   string         `json:"avg_frame_rate"`
		Disposition    map[string]int `json:"disposition"`
		SideData       []struct {
			Rotation float64 `json:"rotation"`
		} `json:"side_data_list"`
	} `json:"streams"`
}

const subtitleText = `1
00:00:00,200 --> 00:00:00,900
First line: <i>café</i> & "quotes"

2
00:00:01,000 --> 00:00:01,800
Second line
`

// Generate writes every sample to dir, which must exist, replacing files of
// the same names. It then checks that ffprobe sees what each should contain.
func Generate(ctx context.Context, dir string) error {
	work, err := os.MkdirTemp("", "omgmedia-samples-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := writeSources(ctx, work); err != nil {
		return err
	}

	// Files derived from others have to wait for them.
	for _, derived := range []bool{false, true} {
		err := each(Samples, func(s Sample) error {
			if (s.derive != nil) != derived {
				return nil
			}
			return s.create(ctx, dir, work)
		})
		if err != nil {
			return err
		}
	}
	return each(Samples, func(s Sample) error { return s.verify(ctx, dir) })
}

// each calls f for every sample, a few at a time, and joins the errors.
func each(samples []Sample, f func(Sample) error) error {
	limit := make(chan struct{}, max(1, runtime.NumCPU()/4)) // encoders use several threads
	errs := make([]error, len(samples))
	var wg sync.WaitGroup
	for i, s := range samples {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			if err := f(s); err != nil {
				errs[i] = fmt.Errorf("%s: %w", s.Name, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func writeSources(ctx context.Context, work string) error {
	if err := os.WriteFile(filepath.Join(work, "text.srt"), []byte(subtitleText), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "image.sup"), PGS(image.Pt(320, 180), image.Rect(80, 140, 240, 164), 200*time.Millisecond, 1800*time.Millisecond), 0o600); err != nil {
		return err
	}
	args := join([]string{"-f", "lavfi", "-i", picture}, h264...)
	return ffmpeg(ctx, append(args, filepath.Join(work, "plain.mp4"))...)
}

func (s Sample) create(ctx context.Context, dir, work string) error {
	path := filepath.Join(dir, s.Name)
	if s.derive == nil {
		args := slices.Clone(s.args)
		for i := range args {
			args[i] = strings.ReplaceAll(args[i], "{work}", work)
		}
		return ffmpeg(ctx, append(args, path)...)
	}
	var source []byte
	if s.from != "" {
		var err error
		if source, err = os.ReadFile(filepath.Join(dir, s.from)); err != nil {
			return err
		}
	}
	return os.WriteFile(path, s.derive(source), 0o644)
}

func (s Sample) verify(ctx context.Context, dir string) error {
	out, err := output(ctx, "ffprobe", "-v", "error", "-show_format", "-show_streams", "-of", "json", filepath.Join(dir, s.Name))
	if s.Broken {
		if err == nil {
			return errors.New("ffprobe can read it, but it should be broken")
		}
		return ctx.Err() // the failure must be the file's, not a cancellation
	}
	if err != nil {
		return err
	}
	var p probe
	if err := json.Unmarshal(out, &p); err != nil {
		return err
	}
	var streams []string
	for _, st := range p.Streams {
		streams = append(streams, st.Type+"/"+st.Codec)
	}
	if !slices.Equal(streams, s.Streams) {
		return fmt.Errorf("contains %v, want %v", streams, s.Streams)
	}
	if s.check != nil {
		return s.check(p)
	}
	return nil
}

func ffmpeg(ctx context.Context, args ...string) error {
	_, err := output(ctx, "ffmpeg", append([]string{"-nostdin", "-v", "error", "-y"}, args...)...)
	return err
}

func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stdout, stderr strings.Builder
	cmd := lifecycle.Command(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", name, err, strings.TrimSpace(stderr.String()))
	}
	return []byte(stdout.String()), nil
}

// Dir generates the samples for a test and returns their directory. Without
// ffmpeg the test is skipped, except in CI, where that's a failure.
func Dir(t testing.TB) string {
	t.Helper()
	Needed(t)
	dir := t.TempDir()
	if err := Generate(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Needed skips a test if there's no ffmpeg, except in CI.
func Needed(t testing.TB) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("CI must have %s installed", tool)
			}
			t.Skipf("needs %s", tool)
		}
	}
}

// Clock writes a film whose picture and sound tell the time, to check that
// converting and seeking keep them right. Its brightness is 20 at the start and
// 8 more after each second, and it beeps for a quarter of every fourth second.
// It has a whole picture every four seconds, and more says how to encode it.
func Clock(t testing.TB, path string, length int, more ...string) {
	t.Helper()
	args := []string{
		"-f", "lavfi", "-i", fmt.Sprintf("color=black:size=320x180:rate=24:duration=%d,geq=lum='20+8*floor(T+0.001)':cb=128:cr=128", length),
		"-f", "lavfi", "-i", fmt.Sprintf("aevalsrc='if(lt(mod(t,4),0.25),0.5*sin(880*PI*t),0)':sample_rate=48000:duration=%d", length),
		"-g", "96", "-keyint_min", "96", "-sc_threshold", "0",
	}
	if err := ffmpeg(t.Context(), append(append(args, more...), path)...); err != nil {
		t.Fatal(err)
	}
}

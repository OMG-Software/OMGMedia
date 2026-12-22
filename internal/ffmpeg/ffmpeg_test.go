package ffmpeg

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInputNeverAllowsFormatsThatOpenOtherFiles(t *testing.T) {
	for _, name := range []string{"concat", "hls", "dash", "image2", "imf", "sdp", "rtsp", "lavfi", "tee"} {
		if slices.Contains(strings.Split(formats, ","), name) {
			t.Errorf("%s is allowed", name)
		}
	}
}

func TestInputForcesPhotoFormat(t *testing.T) {
	if got := strings.Join(Input("/p/img%03d.JPG"), " "); !strings.HasSuffix(got, "-f jpeg_pipe -i file:/p/img%03d.JPG") {
		t.Errorf("got %s", got)
	}
	if got := Input("/v/-odd.mkv"); slices.Contains(got, "-f") || got[len(got)-1] != "file:/v/-odd.mkv" {
		t.Errorf("got %s", got)
	}
}

func TestRun(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs a POSIX shell")
	}
	sh := func(ctx context.Context, script string) ([]byte, error) {
		return Run(ctx, 100, "sh", "-c", script)
	}
	isExit := func(err error) bool {
		_, ok := errors.AsType[*ExitError](err)
		return ok
	}

	if out, err := sh(t.Context(), "echo hello"); err != nil || string(out) != "hello\n" {
		t.Errorf("got %q, %v", out, err)
	}
	if _, err := sh(t.Context(), "echo broken file >&2; exit 1"); !isExit(err) || !strings.Contains(err.Error(), "broken file") {
		t.Errorf("failure: got %v", err)
	}
	if _, err := sh(t.Context(), "while :; do echo spam; done"); !isExit(err) || !errors.Is(err, errTooMuchOutput) {
		t.Errorf("endless output: got %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := sh(ctx, "exec sleep 30"); isExit(err) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: got %v", err)
	}
	if _, err := Run(t.Context(), 100, "omgmedia-no-such-program"); err == nil || isExit(err) {
		t.Errorf("missing program: got %v", err)
	}
}

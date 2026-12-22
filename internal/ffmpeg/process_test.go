package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenInput(t *testing.T) {
	for format, want := range map[string]string{
		"matroska,webm": "matroska", "mov,mp4,m4a,3gp,3g2,mj2": "mov", "avi": "avi",
		// Whatever the database says, these must never be opened.
		"concat": "", "hls": "", "image2": "", "": "", "lavfi,avi": "",
	} {
		got := OpenInput(format)
		i := slices.Index(got, "-f")
		if (i < 0) != (want == "") || (i >= 0 && got[i+1] != want) || !slices.Contains(got, "-format_whitelist") ||
			!strings.HasPrefix(strings.Join(got, " "), "-protocol_whitelist "+openProtocol+" ") || got[len(got)-1] != openName {
			t.Errorf("%s: got %v", format, got)
		}
	}
}

// start runs a shell script in place of ffmpeg.
func start(t *testing.T, ctx context.Context, script string) *Process {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("ffmpeg is a shell script here")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "input")
	if err := os.WriteFile(input, []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(input)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := Start(ctx, program, f, nil, "-x")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProcess(t *testing.T) {
	p := start(t, t.Context(), `echo "$@"; cat <&3; echo out_time_us=nonsense >&4; echo out_time_us=1500000 >&4`)
	out, err := io.ReadAll(p.Output)
	if err != nil || string(out) != "-nostdin -v error -progress pipe:4 -x\ncontents" {
		t.Errorf("got %q, %v", out, err)
	}
	if err := p.Wait(); err != nil || p.Made() != 1500*time.Millisecond {
		t.Errorf("got %v, %s", err, p.Made())
	}

	// It says why it failed, at the end.
	p = start(t, t.Context(), `i=0; while [ $i -lt 400 ]; do echo "warning $i" >&2; i=$((i+1)); done; echo broken file >&2; exit 3`)
	_, _ = io.Copy(io.Discard, p.Output)
	err = p.Wait()
	if exit, ok := errors.AsType[*ExitError](err); !ok || !strings.HasSuffix(exit.Output, "broken file") || len(exit.Output) > tailSize {
		t.Errorf("failure: got %v", err)
	}

	// Nobody reads what it writes, so it's stuck, and has to stop all the same.
	ctx, cancel := context.WithCancel(t.Context())
	p = start(t, ctx, `while :; do echo spam; done`)
	if _, err := io.CopyN(io.Discard, p.Output, 10); err != nil {
		t.Error(err)
	}
	cancel()
	if err := p.Wait(); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v", err)
	}
	p = start(t, t.Context(), `while :; do echo spam || exit 1; done`)
	if err := p.Wait(); err == nil {
		t.Error("it should have failed, as nobody read the output")
	}
}

func TestTail(t *testing.T) {
	var got tail
	for range 300 {
		if n, err := got.Write([]byte("0123456789")); n != 10 || err != nil {
			t.Fatal(n, err)
		}
	}
	_, _ = got.Write(append(bytes.Repeat([]byte("x"), 3*tailSize), "end"...))
	if len(got.data) != tailSize || !bytes.HasSuffix(got.data, []byte("xend")) {
		t.Errorf("%d bytes are kept, ending with %q", len(got.data), got.data[len(got.data)-5:])
	}
}

func TestRewrite(t *testing.T) {
	program, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg")
	}
	dir := t.TempDir()
	made, err := Run(t.Context(), 1<<20, program, "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=5:duration=1",
		"-c:v", "mpeg4", "-movflags", "+frag_keyframe+empty_moov", "-f", "mp4", "pipe:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "from"), made, 0o600); err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(filepath.Join(dir, "from"))
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	args := append(OpenInput("mov"), "-c", "copy", "-movflags", "+faststart", "-f", "mp4")
	if err := Rewrite(t.Context(), program, from, dir, "to", args...); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "to"))
	if index, media := bytes.Index(data, []byte("moov")), bytes.Index(data, []byte("mdat")); err != nil || index < 0 || index > media {
		t.Errorf("the index is at %d and the film at %d, %v", index, media, err)
	}
	for _, name := range []string{"", "..", "../to", "a:b", "a%d", `a\b`} {
		if err := Rewrite(t.Context(), program, from, dir, name, args...); err == nil {
			t.Errorf("wrote to %q", name)
		}
	}
}

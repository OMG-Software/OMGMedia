package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
)

// TestMain lets the test binary stand in for the real one, so tests can send
// it signals.
func TestMain(m *testing.M) {
	if os.Getenv("OMGMEDIA_TEST_RUN_MAIN") == "1" {
		main()
	}
	os.Exit(m.Run())
}

func TestSignalsStopTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't send signals")
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			dataDir := filepath.Join(t.TempDir(), "new", "data")
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-data-dir", dataDir, "-log-format", "json")
			// Nothing is scanned, so any program will do.
			cmd.Env = append(os.Environ(), "OMGMEDIA_TEST_RUN_MAIN=1", "XDG_CONFIG_HOME="+t.TempDir(), "OMGMEDIA_FFPROBE_PATH="+os.Args[0],
				"OMGMEDIA_FFMPEG_PATH="+os.Args[0], "OMGMEDIA_WEB_LISTEN=127.0.0.1:0", "OMGMEDIA_DLNA_LISTEN=127.0.0.1:0")
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}

			lines := bufio.NewReader(stderr)
			first, err := lines.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var entry struct{ Msg string }
			if err := json.Unmarshal(first, &entry); err != nil || entry.Msg != "started" {
				t.Fatalf("first log line is %s (%v)", first, err)
			}

			start := time.Now()
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			rest, _ := io.ReadAll(lines) // ends when the process exits
			if err := cmd.Wait(); err != nil {
				t.Errorf("exit: %v\n%s", err, rest)
			}
			if took := time.Since(start); took > lifecycle.ShutdownTimeout {
				t.Errorf("took %s to stop", took)
			}

			info, err := os.Stat(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0o700 {
				t.Errorf("data directory has mode %o, want 700", perm)
			}
			// SQLite removes its WAL file only on a clean close.
			if _, err := os.Stat(filepath.Join(dataDir, "omgmedia.db-wal")); !os.IsNotExist(err) {
				t.Errorf("the database wasn't closed cleanly (%v)", err)
			}
		})
	}
}

func TestExitCodes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OMGMEDIA_WEB_LISTEN", "127.0.0.1:0")
	t.Setenv("OMGMEDIA_DLNA_LISTEN", "127.0.0.1:0") // announces it on this machine only
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	tests := []struct {
		name       string
		args       []string
		code       int
		wantOutput string
	}{
		{"version", []string{"-version"}, 0, "omgmedia "},
		{"help", []string{"-help"}, 0, "-data-dir"},
		{"bad setting", []string{"-log-level", "loud"}, 2, "log.level"},
		{"unknown flag", []string{"-nope"}, 2, "-nope"},
		{"unknown command", []string{"serve"}, 2, "serve"},
		{"no ffprobe", []string{"-data-dir", t.TempDir(), "-ffprobe-path", "omgmedia-no-such-program"}, 1, "ffprobe_path"},
		{"unusable data directory", []string{"-ffprobe-path", os.Args[0], "-ffmpeg-path", os.Args[0], "-data-dir", filepath.Join(blocker, "x")}, 1, "data directory"},
		{"port in use", []string{"-ffprobe-path", os.Args[0], "-ffmpeg-path", os.Args[0], "-data-dir", t.TempDir(), "-web-listen", taken.Addr().String()}, 1, "web.listen"},
		{"DLNA port in use", []string{"-ffprobe-path", os.Args[0], "-ffmpeg-path", os.Args[0], "-data-dir", t.TempDir(), "-dlna-listen", taken.Addr().String()}, 1, "dlna.enabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if code := run(t.Context(), tt.args, &out, &out); code != tt.code {
				t.Errorf("exit code %d, want %d", code, tt.code)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("output %q doesn't mention %q", &out, tt.wantOutput)
			}
		})
	}
}

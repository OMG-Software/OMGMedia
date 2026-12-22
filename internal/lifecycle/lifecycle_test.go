package lifecycle

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

var quiet = slog.New(slog.DiscardHandler)

func untilCancelled(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestRunStopsTasksWhenCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		cleanedUp := false
		start := time.Now()
		err := Run(ctx, quiet, ShutdownTimeout,
			Task{"plain", func(ctx context.Context) error { <-ctx.Done(); return nil }},
			Task{"cleanup", func(ctx context.Context) error {
				<-ctx.Done()
				time.Sleep(3 * time.Second)
				cleanedUp = true
				return nil
			}},
		)
		if err != nil {
			t.Errorf("clean shutdown returned %v", err)
		}
		if !cleanedUp {
			t.Error("returned before a task finished cleaning up")
		}
		if took := time.Since(start) - time.Hour; took != 3*time.Second {
			t.Errorf("shutdown took %s, want 3s", took)
		}
	})
}

func TestRunWaitsWithNoTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		start := time.Now()
		if err := Run(ctx, quiet, ShutdownTimeout); err != nil {
			t.Error(err)
		}
		if waited := time.Since(start); waited != time.Minute {
			t.Errorf("returned after %s", waited)
		}
	})
}

func TestRunFailureStopsTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom := errors.New("boom")
		finished := Task{"finished", func(context.Context) error { return nil }}
		failing := Task{"failing", func(context.Context) error { time.Sleep(time.Second); return boom }}
		err := Run(t.Context(), quiet, ShutdownTimeout, finished, failing, Task{"other", untilCancelled})
		if !errors.Is(err, boom) || err.Error() != "failing: boom" {
			t.Errorf("got %v", err)
		}
	})
}

func TestRunNamesTasksThatDoNotStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := time.Now()
		release := make(chan struct{})
		err := Run(ctx, quiet, ShutdownTimeout,
			Task{"good", untilCancelled},
			Task{"stuck", func(context.Context) error { <-release; return nil }},
		)
		if err == nil || !strings.Contains(err.Error(), "stuck") || strings.Contains(err.Error(), "good") {
			t.Errorf("got %v, want an error naming only stuck", err)
		}
		if took := time.Since(start); took != ShutdownTimeout {
			t.Errorf("gave up after %s, want %s", took, ShutdownTimeout)
		}
		close(release)
	})
}

func TestChildGraceFitsInShutdown(t *testing.T) {
	if childGrace*3/2 > ShutdownTimeout {
		t.Errorf("a child may take %s to stop, too close to the %s limit", childGrace, ShutdownTimeout)
	}
}

func TestCommandStopsChildren(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can't ask a program to stop")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("needs a POSIX shell")
	}
	tests := []struct {
		name, script string
		wantSignal   syscall.Signal
	}{
		{"asks first", `echo ready; exec sleep 60`, syscall.SIGTERM},
		// The shell's sleeps are short so none outlives the test for long.
		{"kills one that ignores it", `trap '' TERM; echo ready; while :; do sleep 0.05; done`, syscall.SIGKILL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd := Command(ctx, sh, "-c", tt.script)
			cmd.WaitDelay = 300 * time.Millisecond
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// Don't signal before the trap is in place.
			if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
				t.Fatal(err)
			}
			cancel()
			_ = cmd.Wait() // the exit status is checked below
			status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
			if !ok {
				t.Skip("no Unix wait status here")
			}
			if !status.Signaled() || status.Signal() != tt.wantSignal {
				t.Errorf("ended with %v, want signal %v", cmd.ProcessState, tt.wantSignal)
			}
		})
	}
}

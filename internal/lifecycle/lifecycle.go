// Package lifecycle runs the server's long-lived tasks and stops them, and
// any child processes, within a deadline.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	// ShutdownTimeout is how long tasks get to stop once shutdown begins.
	ShutdownTimeout = 10 * time.Second

	// childGrace is how long a child process gets between being asked to stop
	// and being killed. It must be well under ShutdownTimeout.
	childGrace = 5 * time.Second
)

// Task is a long-lived part of the server. Run must return once ctx is
// cancelled, after stopping everything it started.
type Task struct {
	Name string
	Run  func(ctx context.Context) error
}

// Run starts tasks and blocks until ctx is cancelled or a task fails. It then
// cancels the rest and waits up to timeout for them to return. A task that
// returns nil early is finished and doesn't stop the others.
//
// The error covers failed tasks and names any that didn't stop in time.
// Cancelling ctx is a normal shutdown, not an error.
func Run(ctx context.Context, log *slog.Logger, timeout time.Duration, tasks ...Task) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		index int
		err   error
	}
	results := make(chan result, len(tasks)) // buffered, so late tasks can't leak
	running := make([]bool, len(tasks))
	for i, task := range tasks {
		running[i] = true
		go func() { results <- result{i, task.Run(ctx)} }()
	}
	left := len(tasks)

	var errs []error
	finish := func(r result) {
		running[r.index] = false
		left--
		name := tasks[r.index].Name
		switch {
		case r.err == nil, ctx.Err() != nil && errors.Is(r.err, context.Canceled):
			log.Debug("task stopped", "task", name)
		default:
			errs = append(errs, fmt.Errorf("%s: %w", name, r.err))
		}
	}

	for ctx.Err() == nil && len(errs) == 0 {
		select {
		case <-ctx.Done():
		case r := <-results:
			finish(r)
		}
	}

	log.Info("shutting down", "tasks", left)
	cancel()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for left > 0 {
		select {
		case r := <-results:
			finish(r)
		case <-deadline.C:
			var names []string
			for i, task := range tasks {
				if running[i] {
					names = append(names, task.Name)
				}
			}
			errs = append(errs, fmt.Errorf("not stopped after %s: %s", timeout, strings.Join(names, ", ")))
			return errors.Join(errs...)
		}
	}
	return errors.Join(errs...)
}

// Command is exec.CommandContext for processes that need to stop cleanly.
// Cancelling ctx asks the process to stop, then kills it after a grace
// period. The caller must call Wait, or the process is never reaped.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error {
		err := cmd.Process.Signal(syscall.SIGTERM)
		if err == nil || errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return cmd.Process.Kill() // Windows can't send SIGTERM
	}
	cmd.WaitDelay = childGrace
	return cmd
}

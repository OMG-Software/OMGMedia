package ffmpeg

import (
	"os/exec"
	"runtime"

	"golang.org/x/sys/unix"
)

// startLow starts a program that lets every other go first.
func startLow(cmd *exec.Cmd) error {
	started := make(chan error)
	go func() {
		// Linux gives each thread a priority of its own, and a program gets that
		// of the thread that starts it. Setting it afterwards could miss some of
		// its threads. This one can't have its old priority back, so it's never
		// unlocked, and ends with the goroutine.
		runtime.LockOSThread()
		_ = unix.Setpriority(unix.PRIO_PROCESS, 0, lowest) // it only runs faster without
		started <- cmd.Start()
	}()
	return <-started
}

const lowest = 19

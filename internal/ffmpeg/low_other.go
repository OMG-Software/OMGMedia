//go:build !linux && !windows

package ffmpeg

import (
	"os/exec"
	"syscall"
)

// startLow starts a program that lets every other go first.
func startLow(cmd *exec.Cmd) error {
	err := cmd.Start()
	if err == nil {
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, lowest) // it only runs faster without
	}
	return err
}

const lowest = 19

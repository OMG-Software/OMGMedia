//go:build !windows

package ffmpeg

import (
	"os"
	"os/exec"
)

// The files that a program is given are 3, 4 and 5 there, after its input and
// its two outputs.
const (
	openProtocol = "file"
	openName     = "file:/dev/fd/3"
	progressPipe = "pipe:4"

	// OtherFile is what the arguments of a program call the second file that
	// it was given. It can go in a filter, as no name of ours or of a user is
	// in it.
	OtherFile = "/dev/fd/5"
)

// hand gives files to a program. Each can be nil. Progress goes to report.
func hand(cmd *exec.Cmd, file, report, other *os.File) error {
	cmd.ExtraFiles = []*os.File{file, report, other}
	for n := len(cmd.ExtraFiles); n > 0 && cmd.ExtraFiles[n-1] == nil; n-- {
		cmd.ExtraFiles = cmd.ExtraFiles[:n-1]
	}
	return nil
}

package ffmpeg

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// Windows only passes on a program's input and its two outputs. So the file is
// its input, progress is among the errors, and the other file goes by its name.
const (
	openProtocol = "fd" // needs ffmpeg 6. Unlike "pipe", it can seek
	openName     = "fd:"
	progressPipe = "pipe:2"

	// OtherFile is what the arguments of a program call the second file that
	// it was given. It can go in a filter, as no name of a user is in it. The
	// program runs in the file's folder, so that the path isn't either.
	OtherFile = OtherName
)

// hand gives files to a program. Each can be nil. Progress goes to report.
func hand(cmd *exec.Cmd, file, report, other *os.File) error {
	if file != nil {
		// It's really the same file, so it goes on from where we are.
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		cmd.Stdin = file
	}
	if report != nil {
		cmd.Stderr = report
	}
	if other != nil {
		if filepath.Base(other.Name()) != OtherName {
			return fmt.Errorf("a file for a program has to be called %s", OtherName)
		}
		path, err := filepath.Abs(cmd.Path) // or it would be looked for in the other folder
		if err != nil {
			return err
		}
		cmd.Path, cmd.Dir = path, filepath.Dir(other.Name())
	}
	return nil
}

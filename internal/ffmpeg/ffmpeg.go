// Package ffmpeg runs ffmpeg and ffprobe safely on files we don't trust.
package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
)

// formats are the only demuxers allowed to open library files. ffmpeg picks
// one by content as well as by name, so without this a playlist called
// film.avi could make it read other files. Never add concat, hls, dash, image2
// or anything else that opens files by name.
const formats = "aac,aiff,ape,asf,avi,flac,flv,matroska,mov,mp3,mpeg,mpegts,ogg,wav,wv," +
	"bmp_pipe,gif,jpeg_pipe,png_pipe,tiff_pipe,webp_pipe"

// photoFormats forces the demuxer for photos. Left to choose, ffmpeg uses
// image2, which treats a name like "img%03d.jpg" as a pattern.
var photoFormats = map[string]string{
	".bmp": "bmp_pipe", ".gif": "gif", ".jpeg": "jpeg_pipe", ".jpg": "jpeg_pipe",
	".png": "png_pipe", ".tif": "tiff_pipe", ".tiff": "tiff_pipe", ".webp": "webp_pipe",
}

// Input returns the arguments that open file as an input, for ffmpeg or
// ffprobe. Every library file must be opened this way.
func Input(file string) []string {
	args := []string{"-protocol_whitelist", "file", "-format_whitelist", formats, "-max_pixels", maxPixels}
	if f := PhotoFormat(file); f != "" {
		args = append(args, "-f", f)
	}
	return append(args, "-i", "file:"+file)
}

// maxPixels is the most in one picture. A small file can say that it has
// billions, and each takes up to 8 bytes of memory. This is a little more than
// what phones with 108 megapixels make.
const maxPixels = "134217728"

// PhotoFormat returns ffprobe's name for what a photo is, by the name of its
// file, or "" for anything else.
func PhotoFormat(file string) string { return photoFormats[strings.ToLower(path.Ext(file))] }

// OpenInput is Input for a file that's already open, and is handed to the
// program by RunOn or Start. Opening it ourselves means that a path can't lead
// out of its library, not even if it changes at the last moment. format is
// ffprobe's name for what the file was when it was scanned.
func OpenInput(format string) []string {
	args := []string{"-protocol_whitelist", openProtocol, "-format_whitelist", formats, "-max_pixels", maxPixels}
	if name, _, _ := strings.Cut(format, ","); slices.Contains(strings.Split(formats, ","), name) {
		args = append(args, "-f", name) // it can't turn out to be anything else
	}
	return append(args, "-i", openName)
}

// ExitError reports that the program ran and failed, which usually means
// something is wrong with the input file.
type ExitError struct {
	Program string
	Output  string // the start of what it printed
	err     error
}

func (e *ExitError) Error() string {
	if e.Output == "" {
		return fmt.Sprintf("%s: %v", e.Program, e.err)
	}
	return fmt.Sprintf("%s: %s", e.Program, e.Output)
}

func (e *ExitError) Unwrap() error { return e.err }

// DriveFull reports whether it failed because there was no room for what it
// wrote, which has nothing to do with the input. All we have to go by is what it
// printed.
func (e *ExitError) DriveFull() bool {
	return strings.Contains(e.Output, "No space left on device") || strings.Contains(e.Output, "Disk quota exceeded")
}

var errTooMuchOutput = errors.New("too much output")

// Run runs program and returns its standard output, up to limit bytes. The
// error is an *ExitError only if the program itself reported failure, not if
// it couldn't start or ctx ended.
func Run(ctx context.Context, limit int, program string, args ...string) ([]byte, error) {
	return RunOn(ctx, nil, nil, limit, program, args...)
}

// RunOn is Run with a file for the program, which its arguments refer to with
// OpenInput, and another, which they call OtherFile. Either can be nil. On some
// systems, the other must be called OtherName.
func RunOn(ctx context.Context, file, other *os.File, limit int, program string, args ...string) ([]byte, error) {
	return output(ctx, (*exec.Cmd).Start, file, other, limit, program, args...)
}

// RunLow is RunOn for something that nobody is waiting for. The program only gets
// the time that others leave.
func RunLow(ctx context.Context, file *os.File, limit int, program string, args ...string) ([]byte, error) {
	return output(ctx, startLow, file, nil, limit, program, args...)
}

// output is RunOn with a way to start the command.
func output(ctx context.Context, start func(*exec.Cmd) error, file, other *os.File, limit int, program string, args ...string) ([]byte, error) {
	stdout := capped{limit: limit, strict: true}
	stderr := capped{limit: 2048}
	cmd := lifecycle.Command(ctx, program, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := hand(cmd, file, nil, other); err != nil {
		return nil, err
	}
	err := start(cmd)
	if err == nil {
		err = cmd.Wait()
	}
	if stdout.exceeded && ctx.Err() == nil {
		return nil, &ExitError{Program: program, err: errTooMuchOutput}
	}
	if err = explain(ctx, program, stderr.data, err); err != nil {
		return nil, err
	}
	return stdout.data, nil
}

// explain turns the result of running a program into the error to return.
func explain(ctx context.Context, program string, stderr []byte, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", program, context.Cause(ctx))
	}
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return &ExitError{Program: program, Output: strings.TrimSpace(strings.ToValidUTF8(string(stderr), "?")), err: err}
	}
	return err
}

// capped keeps the first limit bytes. When strict, going over is an error,
// which closes the pipe and so ends the program.
type capped struct {
	data     []byte
	limit    int
	strict   bool
	exceeded bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := c.limit - len(c.data)
	if len(p) > room {
		c.exceeded = true
		if c.strict {
			return 0, errTooMuchOutput
		}
		c.data = append(c.data, p[:room]...)
		return len(p), nil
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

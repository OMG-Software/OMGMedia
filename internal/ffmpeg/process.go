package ffmpeg

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
)

// Process is an ffmpeg that's converting something. It only works as fast as
// its output is read, so it can be held back by not reading.
type Process struct {
	// Output is its standard output. It ends when the process does, or is
	// told to.
	Output io.Reader

	ctx     context.Context
	program string
	cmd     *exec.Cmd
	output  *os.File
	release func() bool
	errors  tail
	made    atomic.Int64
	reading sync.WaitGroup
}

// OtherName is what to call a file that a program is given as OtherFile.
const OtherName = "subtitles"

// Start starts an ffmpeg that reads file, which its arguments refer to with
// OpenInput, and writes to pipe:1. It may be given other, which they call
// OtherFile, or nil. Cancelling ctx stops it at once. The caller must call
// Wait, after reading all it wants of the output.
//
// If we're killed, its next write fails, and so it ends as well.
func Start(ctx context.Context, program string, file, other *os.File, args ...string) (*Process, error) {
	output, stdout, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer stdout.Close() // once started, it has its own
	progress, report, err := os.Pipe()
	if err != nil {
		output.Close()
		return nil, err
	}
	defer report.Close()

	p := &Process{Output: output, ctx: ctx, program: program, output: output}
	p.cmd = lifecycle.Command(ctx, program, append([]string{"-nostdin", "-v", "error", "-progress", progressPipe}, args...)...)
	p.cmd.Stdout, p.cmd.Stderr = stdout, &p.errors
	if err = hand(p.cmd, file, report, other); err == nil {
		err = p.cmd.Start()
	}
	if err != nil {
		output.Close()
		progress.Close()
		return nil, err
	}
	// One that's waiting for us to read doesn't notice that it should stop.
	p.release = context.AfterFunc(ctx, func() { output.Close() })
	p.reading.Go(func() {
		defer progress.Close()
		p.follow(progress)
	})
	return p, nil
}

// progressLine is one that ffmpeg writes for programs, like "fps=25.00".
var progressLine = regexp.MustCompile(`^[a-z0-9_]+=`)

// follow reads the reports that ffmpeg makes twice a second. On Windows, its
// errors are among them.
func (p *Process) follow(r io.Reader) {
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		if text, ok := strings.CutPrefix(lines.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil && us > 0 {
				p.made.Store(us)
			}
		} else if !progressLine.MatchString(lines.Text()) {
			_, _ = p.errors.Write(append(lines.Bytes(), '\n'))
		}
	}
	_, _ = io.Copy(io.Discard, r) // or it would wait for us
}

// Made returns how much it has converted.
func (p *Process) Made() time.Duration { return time.Duration(p.made.Load()) * time.Microsecond }

// Wait waits for the process to end, and frees what it used. The error is an
// *ExitError if it failed. If there's output that nobody has read, it's thrown
// away and the process fails.
func (p *Process) Wait() error {
	p.release()
	p.output.Close()
	err := p.cmd.Wait()
	p.reading.Wait()
	return explain(p.ctx, p.program, p.errors.data, err)
}

// tail keeps the end of what's written to it, as that's where a program says
// why it gave up.
type tail struct{ data []byte }

const tailSize = 2048

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p[max(0, len(p)-tailSize):]...)
	if extra := len(t.data) - tailSize; extra > 0 {
		t.data = append(t.data[:0], t.data[extra:]...)
	}
	return len(p), nil
}

// PID returns the number of the process.
func (p *Process) PID() int { return p.cmd.Process.Pid }

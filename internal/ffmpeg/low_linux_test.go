package ffmpeg

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

// Every thread of a background process must let others go first, and none of
// ours may end up like that.
func TestStartLow(t *testing.T) {
	program, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg")
	}
	p, err := StartLow(t.Context(), program, nil, "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24", "-c:v", "mpeg4", "-f", "mpegts", "pipe:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(p.Output, make([]byte, 100_000)); err != nil { // by now it has all its threads
		t.Fatal(err)
	}
	nice := func(pid int) (all []int) {
		tasks, err := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/task/*")
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			id, _ := strconv.Atoi(filepath.Base(task))
			if n, err := unix.Getpriority(unix.PRIO_PROCESS, id); err == nil {
				all = append(all, 20-n) // the system call gives it this way round
			}
		}
		return all
	}
	its := nice(p.PID())
	if len(its) < 2 {
		t.Errorf("only %d threads", len(its))
	}
	for _, n := range its {
		if n != lowest {
			t.Errorf("a thread of it has priority %d", n)
		}
	}
	_ = p.Wait() // it has more to say
	// The main thread is an exception: if it's the one that was used, Go parks it
	// for good instead of ending it.
	for i, n := range nice(os.Getpid()) {
		if n == lowest && i > 0 {
			t.Errorf("one of our own threads has priority %d", n)
		}
	}
}

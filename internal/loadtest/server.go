//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const cacheMB = 200 // for each cache

// films are made in different formats: some that everything plays, and some that
// have to be converted.
var films = map[string][]string{
	"Direct.mp4":    {"-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac", "-movflags", "+faststart"},
	"Old 1.mkv":     {"-c:v", "mpeg4", "-c:a", "pcm_s16le"},
	"Old 2.mkv":     {"-c:v", "mpeg4", "-c:a", "ac3"},
	"Old 3.avi":     {"-c:v", "mpeg4", "-c:a", "mp2"},
	"Container.mkv": {"-c:v", "libx264", "-preset", "veryfast", "-c:a", "flac"},
}

func makeMedia(ctx context.Context, dir string, songs int) error {
	old := time.Now().Add(-time.Hour) // files that are new are left alone for a while
	for _, name := range []string{"films", "music", "changing"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			return err
		}
	}
	make := func(name string, args ...string) error {
		args = append(append([]string{"-nostdin", "-v", "error"}, args...), name)
		if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("ffmpeg: %w: %s", err, out)
		}
		return os.Chtimes(name, old, old)
	}
	for name, codecs := range films {
		args := append([]string{"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=60", "-f", "lavfi", "-i", "sine=duration=60", "-g", "50"}, codecs...)
		if err := make(filepath.Join(dir, "films", name), args...); err != nil {
			return err
		}
	}
	sound := filepath.Join(dir, "sound.mp3")
	if err := make(sound, "-f", "lavfi", "-i", "sine=duration=2", "-b:a", "32k", "-write_xing", "0", "-id3v2_version", "0"); err != nil {
		return err
	}
	data, err := os.ReadFile(sound)
	if err != nil {
		return err
	}
	for i := range songs {
		folder := filepath.Join(dir, "music", fmt.Sprintf("Artist %03d", i/120), fmt.Sprintf("Album %04d", i/12))
		if i%12 == 0 {
			if err := os.MkdirAll(folder, 0o700); err != nil {
				return err
			}
		}
		if err := writeSong(filepath.Join(folder, fmt.Sprintf("%02d.mp3", i%12+1)), i, data); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// writeSong puts tags in front of a sound, so that each file is another song.
func writeSong(name string, i int, sound []byte) error {
	var tags bytes.Buffer
	for id, text := range map[string]string{
		"TIT2": fmt.Sprintf("Song number %d", i), "TPE1": fmt.Sprintf("Artist %03d", i/120), "TALB": fmt.Sprintf("Album %04d", i/12),
		"TRCK": strconv.Itoa(i%12 + 1), "TCON": "Genre " + strconv.Itoa(i%7),
	} {
		tags.WriteString(id)
		_ = binary.Write(&tags, binary.BigEndian, uint32(len(text)+1))
		tags.WriteString("\x00\x00\x03" + text)
	}
	n := tags.Len()
	head := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 127), byte(n >> 14 & 127), byte(n >> 7 & 127), byte(n & 127)}
	if err := os.WriteFile(name, append(append(head, tags.Bytes()...), sound...), 0o600); err != nil {
		return err
	}
	old := time.Now().Add(-time.Hour)
	return os.Chtimes(name, old, old)
}

// server is the program that's tried.
type server struct {
	web, dlna string // addresses
	data      string
	metrics   string
	process   *exec.Cmd
	done      chan struct{} // closed once it has ended
	err       error         // then

	once sync.Once
	mu   sync.Mutex
	last []string // lines of the log
	bad  []string // those that are errors
}

var started = regexp.MustCompile(`"msg":"started".*"web":"([^"]+)","dlna":"([^"]+)"`)

func start(ctx context.Context, dir, program string) (*server, error) {
	s := &server{data: filepath.Join(dir, "data"), metrics: filepath.Join(dir, "metrics"), done: make(chan struct{})}
	mb := strconv.Itoa(cacheMB)
	s.process = exec.Command(program, "-data-dir", s.data, "-web-listen", "127.0.0.1:0", "-dlna-listen", "127.0.0.1:0", "-log-format", "json",
		"-artwork-cache-mb", mb, "-subtitles-cache-mb", mb, "-transcode-cache-mb", "600", "-prepared-max-gb", "1", "-prepared-leave-gb", "0")
	// Not the settings of whoever runs this.
	config := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		return nil, err
	}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "OMGMEDIA_") {
			s.process.Env = append(s.process.Env, v)
		}
	}
	s.process.Env = append(s.process.Env, "OMGMEDIA_LOADTEST="+s.metrics, "OMGMEDIA_CONFIG="+config)
	s.process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL} // so Ctrl+C is ours
	out, err := s.process.StderrPipe()
	if err != nil {
		return nil, err
	}
	log, err := os.Create(filepath.Join(dir, "server.log"))
	if err != nil {
		return nil, err
	}
	if err := s.process.Start(); err != nil {
		return nil, err
	}
	ready := make(chan struct{})
	go func() {
		defer close(s.done)
		defer log.Close()
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 1<<20)
		waiting := true
		for lines.Scan() {
			line := lines.Text()
			fmt.Fprintln(log, line)
			s.mu.Lock()
			s.last = append(s.last, line)
			s.last = s.last[max(0, len(s.last)-15):]
			if strings.Contains(line, `"level":"ERROR"`) && len(s.bad) < 20 {
				s.bad = append(s.bad, line)
			}
			if m := started.FindStringSubmatch(line); m != nil && waiting {
				s.web, s.dlna, waiting = "http://"+m[1], "http://"+m[2], false
				close(ready)
			}
			s.mu.Unlock()
		}
		s.err = s.process.Wait()
	}()
	select {
	case <-ready:
		return s, nil
	case <-s.done:
		return nil, fmt.Errorf("the server didn't start\n%s", s.lastLines())
	case <-time.After(30 * time.Second):
	case <-ctx.Done():
	}
	_ = s.stop()
	return nil, fmt.Errorf("the server didn't start in time\n%s", s.lastLines())
}

func (s *server) lastLines() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.last, "\n")
}

func (s *server) errors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bad...)
}

func (s *server) stop() error {
	s.once.Do(func() { _ = s.process.Process.Signal(syscall.SIGTERM) })
	select {
	case <-s.done:
	case <-time.After(20 * time.Second):
		_ = s.process.Process.Kill()
		<-s.done
		return fmt.Errorf("it had to be killed")
	}
	return s.err
}

// measure looks at what the server holds now.
func (s *server) measure() (sample, error) {
	select {
	case <-s.done:
		return sample{}, fmt.Errorf("%w: %v", errGone, s.err)
	default:
	}
	pid := s.process.Process.Pid
	var m sample
	var inside struct {
		Goroutines int
		Heap       int64
		At         time.Time
	}
	data, err := os.ReadFile(s.metrics)
	if err == nil {
		err = json.Unmarshal(data, &inside)
	}
	if err != nil {
		return m, err
	}
	if time.Since(inside.At) > time.Minute {
		return m, fmt.Errorf("the server hasn't said anything for %s", time.Since(inside.At))
	}
	m.goroutines, m.heap = inside.Goroutines, inside.Heap
	m.memory = residentOf(pid)
	open, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return m, err
	}
	m.files = len(open)
	for _, child := range descendants(pid) {
		m.children++
		m.childMemory += residentOf(child)
	}
	err = filepath.WalkDir(s.data, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil // it may have just gone
		}
		if stat, err := d.Info(); err == nil {
			if strings.HasPrefix(d.Name(), "omgmedia.db") {
				m.database += stat.Size()
			} else {
				m.disk += stat.Size()
			}
		}
		return nil
	})
	return m, err
}

func residentOf(pid int) int64 {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if f := strings.Fields(string(data)); len(f) > 1 {
		pages, _ := strconv.ParseInt(f[1], 10, 64)
		return pages * int64(os.Getpagesize())
	}
	return 0
}

// descendants lists the programs that one has started, and those that they have.
// One that has ended but wasn't waited for counts too.
func descendants(pid int) (all []int) {
	parents := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		id, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		// The name is in brackets, and can have anything in it.
		if f := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:])); len(f) > 1 {
			parent, _ := strconv.Atoi(f[1])
			parents[parent] = append(parents[parent], id)
		}
	}
	for left := parents[pid]; len(left) > 0; left = left[1:] {
		all = append(all, left[0])
		left = append(left, parents[left[0]]...)
	}
	return all
}

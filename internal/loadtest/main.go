//go:build linux

// Command loadtest runs a real server on this machine, with a large library made
// for it, and has many pretend devices and browsers use it for hours. Now and
// then all of them stop. What the server still holds then has to be the same
// each time, or something leaks.
//
//	go run ./internal/loadtest -time 72h -dir /var/tmp/omgmedia-load
//
// The folder must not be there yet. It isn't part of the product. Everything
// stays on 127.0.0.1, so no real device is found or used.
package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	length := flag.Duration("time", 30*time.Minute, "how long to go on")
	dir := flag.String("dir", "", "a new folder for the media, the server's data and the results")
	songs := flag.Int("songs", 20_000, "how many songs to make")
	tvs := flag.Int("tvs", 40, "how many TVs browse and play at once")
	browsers := flag.Int("browsers", 12, "how many browsers do")
	round := flag.Duration("round", 0, "time between pauses (default a twelfth of the whole, from 4 minutes to an hour)")
	flag.Parse()
	if *dir == "" || flag.NArg() > 0 || *songs < 100 || *tvs < 1 || *browsers < 1 {
		flag.Usage()
		os.Exit(2)
	}
	if *round == 0 {
		*round = min(max(*length/12, 4*time.Minute), time.Hour)
	}
	ok, err := run(ctx, *dir, *length, *round, *songs, *tvs, *browsers)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
	if !ok {
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string, length, round time.Duration, songs, tvs, browsers int) (bool, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return false, err
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	program := filepath.Join(dir, "omgmedia")
	if out, err := exec.CommandContext(ctx, "go", "build", "-tags", "loadtest", "-o", program, "./cmd/omgmedia").CombinedOutput(); err != nil {
		return false, fmt.Errorf("build the server: %w\n%s", err, out)
	}
	fmt.Printf("making %d songs and some films in %s\n", songs, dir)
	if err := makeMedia(ctx, dir, songs); err != nil {
		return false, fmt.Errorf("make the media: %w", err)
	}
	s, err := start(ctx, dir, program)
	if err != nil {
		return false, err
	}
	defer s.stop()
	w := &world{server: s, dir: dir, counts: map[string]int{}, slowest: map[string]time.Duration{}, problems: map[string]int{}}
	if err := w.prepare(ctx, songs); err != nil {
		return false, fmt.Errorf("prepare: %w\n%s", err, s.lastLines())
	}

	file, err := os.Create(filepath.Join(dir, "samples.csv"))
	if err != nil {
		return false, err
	}
	defer file.Close()
	table := csv.NewWriter(file)
	begin := time.Now()
	record := func(m sample, quiet bool) {
		_ = table.Write([]string{
			time.Now().Format(time.RFC3339), strconv.FormatBool(quiet), strconv.Itoa(m.goroutines), strconv.FormatInt(m.heap>>10, 10), strconv.FormatInt(m.memory>>10, 10),
			strconv.Itoa(m.files), strconv.Itoa(m.children), strconv.FormatInt(m.childMemory>>10, 10), strconv.FormatInt(m.disk>>10, 10), strconv.FormatInt(m.database>>10, 10), strconv.Itoa(w.total()),
		})
		table.Flush()
	}
	_ = table.Write([]string{"time", "quiet", "goroutines", "heap_kb", "memory_kb", "open_files", "children", "children_memory_kb", "cache_disk_kb", "database_kb", "requests"})

	var quiet []sample
	var peak sample
	for n := 1; ctx.Err() == nil && time.Since(begin) < length; n++ {
		work, cancel := context.WithTimeout(ctx, min(round, max(length-time.Since(begin), time.Minute)))
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.everyone(work, tvs, browsers)
		}()
		tick := time.NewTicker(10 * time.Second)
	working:
		for {
			select {
			case <-tick.C:
				m, err := s.measure()
				if err != nil {
					cancel()
					<-done
					return false, fmt.Errorf("%w\n%s", err, s.lastLines())
				}
				peak = peak.highest(m)
				record(m, false)
			case <-done:
				break working
			}
		}
		tick.Stop()
		cancel()
		m, err := w.rest(ctx)
		if err != nil {
			return false, fmt.Errorf("%w\n%s", err, s.lastLines())
		}
		quiet = append(quiet, m)
		record(m, true)
		fmt.Printf("%s: round %d, %d requests. At rest: %s\n", time.Since(begin).Round(time.Second), n, w.total(), m)
	}
	errs := s.errors()
	stopErr := s.stop()
	fmt.Printf("\n%s after %d rounds. The most at once: %s\n", time.Since(begin).Round(time.Second), len(quiet), peak)
	w.report()

	var wrong []string
	if ctx.Err() != nil {
		wrong = append(wrong, "it was stopped early")
	}
	wrong = append(wrong, judge(quiet, peak)...)
	if n := w.failures(); n > 0 {
		wrong = append(wrong, fmt.Sprintf("%d requests went wrong", n))
	}
	for _, e := range errs {
		wrong = append(wrong, "the server logged: "+e)
	}
	if stopErr != nil {
		wrong = append(wrong, fmt.Sprintf("the server didn't stop as it should: %v", stopErr))
	}
	fmt.Printf("Measurements: %s\n", file.Name())
	if len(wrong) > 0 {
		fmt.Println("FAIL")
		for _, w := range wrong {
			fmt.Println("  -", w)
		}
		return false, nil
	}
	fmt.Printf("PASS: nothing grew in %s. This says nothing about longer runs, or about real devices.\n", time.Since(begin).Round(time.Second))
	return true, nil
}

var errGone = errors.New("the server has ended")

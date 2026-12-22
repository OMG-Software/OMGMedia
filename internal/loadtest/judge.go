//go:build linux

package main

import (
	"fmt"
	"slices"
)

// sample is what a server holds at one moment.
type sample struct {
	goroutines, files, children int
	heap, memory, childMemory   int64 // bytes
	disk, database              int64
}

func (s sample) String() string {
	return fmt.Sprintf("%d goroutines, %d MB heap, %d MB memory, %d open files, %d child processes (%d MB), %d MB of caches, %d MB database",
		s.goroutines, s.heap>>20, s.memory>>20, s.files, s.children, s.childMemory>>20, s.disk>>20, s.database>>20)
}

func (s sample) highest(o sample) sample {
	return sample{
		max(s.goroutines, o.goroutines), max(s.files, o.files), max(s.children, o.children),
		max(s.heap, o.heap), max(s.memory, o.memory), max(s.childMemory, o.childMemory), max(s.disk, o.disk), max(s.database, o.database),
	}
}

// What a server may hold at most, and what may be added between the first
// pauses and the last. The caches are limited by the settings in start.
const (
	mostFiles    = 900 // of the usual 1024
	mostChildren = 12
	mostMemory   = 1500 << 20
	mostDisk     = (cacheMB*3 + 1000 + 300) << 20

	moreGoroutines = 8
	moreFiles      = 8
	moreHeap       = 12 << 20
	moreMemory     = 150 << 20
	moreDatabase   = 30 << 20
)

// judge says what's wrong with what was measured. The first pause doesn't count,
// as caches still fill until then.
func judge(quiet []sample, peak sample) (wrong []string) {
	add := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	if peak.files > mostFiles {
		add("%d files were open at once", peak.files)
	}
	if peak.children > mostChildren {
		add("%d programs ran at once", peak.children)
	}
	if peak.memory > mostMemory {
		add("the server took %d MB", peak.memory>>20)
	}
	if peak.disk > mostDisk {
		add("the caches took %d MB", peak.disk>>20)
	}
	for i, s := range quiet {
		if s.children > 0 {
			add("%d programs still ran in pause %d", s.children, i+1)
		}
	}
	if len(quiet) < 4 {
		add("there were only %d pauses, which is too few to tell", len(quiet))
		return wrong
	}
	rest := quiet[1:]
	n := max(1, len(rest)/3)
	for _, c := range []struct {
		what  string
		of    func(sample) int64
		more  int64
		scale int64
	}{
		{"goroutines", func(s sample) int64 { return int64(s.goroutines) }, moreGoroutines, 1},
		{"open files", func(s sample) int64 { return int64(s.files) }, moreFiles, 1},
		{"MB of heap", func(s sample) int64 { return s.heap }, moreHeap, 1 << 20},
		{"MB of memory", func(s sample) int64 { return s.memory }, moreMemory, 1 << 20},
		{"MB of database", func(s sample) int64 { return s.database }, moreDatabase, 1 << 20},
	} {
		first, last := median(rest[:n], c.of), median(rest[len(rest)-n:], c.of)
		if last > first+c.more {
			add("%s went from %d to %d", c.what, first/c.scale, last/c.scale)
		}
	}
	return wrong
}

func median(all []sample, of func(sample) int64) int64 {
	var values []int64
	for _, s := range all {
		values = append(values, of(s))
	}
	slices.Sort(values)
	return values[len(values)/2]
}

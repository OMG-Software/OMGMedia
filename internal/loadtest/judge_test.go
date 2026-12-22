//go:build linux

package main

import (
	"strings"
	"testing"
)

func TestJudge(t *testing.T) {
	steady := func(n int) (all []sample) {
		for i := range n {
			all = append(all, sample{goroutines: 40 + i%3, files: 20, heap: 30 << 20, memory: 200 << 20})
		}
		return all
	}
	if wrong := judge(steady(12), sample{files: 200, memory: 500 << 20}); len(wrong) > 0 {
		t.Errorf("nothing leaks, but: %v", wrong)
	}
	for name, change := range map[string]func(*sample, int){
		"goroutines":     func(s *sample, i int) { s.goroutines += i * 2 },
		"open files":     func(s *sample, i int) { s.files += i * 2 },
		"heap":           func(s *sample, i int) { s.heap += int64(i) << 21 },
		"programs still": func(s *sample, i int) { s.children = i / 11 },
	} {
		all := steady(12)
		for i := range all {
			change(&all[i], i)
		}
		if wrong := strings.Join(judge(all, sample{}), "\n"); !strings.Contains(wrong, name) {
			t.Errorf("%s leaks, but: %q", name, wrong)
		}
	}
	if len(judge(steady(3), sample{})) == 0 {
		t.Error("it can tell from three pauses")
	}
	if len(judge(steady(12), sample{files: 1000})) == 0 {
		t.Error("it's fine for all files to be open")
	}
}

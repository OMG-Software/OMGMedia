package version

import (
	"regexp"
	"runtime/debug"
	"testing"
)

func TestDescribe(t *testing.T) {
	info := func(settings ...debug.BuildSetting) *debug.BuildInfo { return &debug.BuildInfo{Settings: settings} }
	commit := debug.BuildSetting{Key: "vcs.revision", Value: "1a2b3c4d5e6f7a8b9c0d"}
	for _, tt := range []struct {
		build string
		info  *debug.BuildInfo
		want  string
	}{
		{"", nil, "1.2.3"},
		{"57", info(), "1.2.3-57"},
		{"57", info(commit, debug.BuildSetting{Key: "vcs.modified", Value: "false"}), "1.2.3-57 (commit 1a2b3c4d5e6f)"},
		{"", info(commit, debug.BuildSetting{Key: "vcs.modified", Value: "true"}), "1.2.3 (commit 1a2b3c4d5e6f, with changes)"},
	} {
		if got := describe("1.2.3", tt.build, tt.info); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

// Packages need a plain version, which every system's own rules can sort.
func TestVersion(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(Version) {
		t.Errorf("got %q", Version)
	}
}

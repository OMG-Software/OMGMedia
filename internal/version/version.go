// Package version holds OMGMedia's release version.
package version

import "runtime/debug"

// Version is the release version, following semantic versioning. It's the only
// place that it's written down, so change it here and nowhere else.
const Version = "0.1.0"

// build is the number of the build, which CI sets with -ldflags. Each is higher
// than the last, so that a package replaces an older one.
var build string

// String returns the version, with the build and the commit if they're known,
// such as "0.1.0-57 (commit 1a2b3c4d5e6f)".
func String() string {
	info, _ := debug.ReadBuildInfo()
	return describe(Version, build, info)
}

func describe(version, build string, info *debug.BuildInfo) string {
	if build != "" {
		version += "-" + build
	}
	if info == nil {
		return version
	}
	var commit, changed string
	for _, s := range info.Settings {
		switch {
		case s.Key == "vcs.revision":
			commit = s.Value[:min(len(s.Value), 12)]
		case s.Key == "vcs.modified" && s.Value == "true":
			changed = ", with changes"
		}
	}
	if commit == "" {
		return version // like one that "go run" made
	}
	return version + " (commit " + commit + changed + ")"
}

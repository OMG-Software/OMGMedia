package media

import (
	"slices"
	"strings"
)

// Genres separates the genres in a tag. Files with several have them in one
// tag each, which ffprobe joins with a semicolon.
func Genres(tag string) []string {
	var all []string
	for g := range strings.SplitSeq(tag, ";") {
		g = strings.TrimSpace(g)
		if g != "" && !slices.ContainsFunc(all, func(other string) bool { return strings.EqualFold(g, other) }) {
			all = append(all, g)
		}
	}
	return all
}

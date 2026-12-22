package manage

import (
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func FuzzNames(f *testing.F) {
	for _, s := range []string{"a/b", "../a", "a/../b", "/", "a//b", "C:\\x", "COM1.txt", "a\x00b", "..", ".hidden", "a ", "NUL"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if folder, err := folderPath(s); err == nil && (!filepath.IsLocal(filepath.FromSlash(folder)) || path.Clean(folder) != folder) {
			t.Errorf("%q leads to %q", s, folder)
		}
		if checkName(s) == nil && (strings.ContainsAny(s, `/\`) || path.Base(s) != s || !filepath.IsLocal(s) || len(s) > maxName) {
			t.Errorf("%q was accepted", s)
		}
	})
}

// What goes along with a film has to end up beside it.
func FuzzFollow(f *testing.F) {
	f.Add("a", "Film", "en", "b/c", "New")
	f.Add(".", "Subs", "Subs", ".", "x")
	f.Fuzz(func(t *testing.T, dir, from, rest, into, to string) {
		for _, name := range []string{from, to, from + rest} {
			if checkName(name) != nil {
				return
			}
		}
		for _, folder := range []*string{&dir, &into} {
			var err error
			if *folder, err = folderPath(*folder); err != nil {
				return
			}
		}
		for _, companion := range []string{path.Join(dir, from+rest+".srt"), path.Join(dir, "Subs", from+rest+".srt")} {
			got := follow(companion, path.Join(dir, from+".mkv"), path.Join(into, to+".mkv"))
			if !filepath.IsLocal(filepath.FromSlash(got)) || (into != "." && !strings.HasPrefix(got, into+"/")) {
				t.Errorf("%q goes to %q", companion, got)
			}
		}
	})
}

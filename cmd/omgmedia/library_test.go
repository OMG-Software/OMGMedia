package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibraryCommands(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	data, folder := t.TempDir(), filepath.Join(t.TempDir())
	try := func(wantCode int, wantOutput string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		code := run(t.Context(), append([]string{"-data-dir", data, "library"}, args...), &out, &out)
		if code != wantCode || !strings.Contains(out.String(), wantOutput) {
			t.Errorf("%v: exit code %d, want %d and %q in:\n%s", args, code, wantCode, wantOutput, &out)
		}
	}
	try(0, "No libraries", "list")
	try(2, "-dlna must be", "add", "-kind", "music", folder) // sharing is never assumed
	try(2, "kind must be", "add", "-kind", "films", "-dlna", "no", folder)
	try(2, "one folder", "add", "-kind", "music", "-dlna", "no")
	try(2, "the folder can't be used", "add", "-kind", "music", "-dlna", "no", filepath.Join(folder, "nope"))
	try(0, `"Tunes"`, "add", "-kind", "music", "-dlna", "no", "-name", "Tunes", folder)
	try(1, "already", "add", "-kind", "music", "-dlna", "no", folder)
	try(0, "Tunes", "list")
	// Copies of films go into the data folder, and must never be taken for films.
	try(1, "prepared copies", "add", "-kind", "videos", "-dlna", "no", data)
	try(0, "Usage", "add", "-help")
	try(2, "unknown command", "remove")
}

package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// server makes the data directory of one that has been used.
func server(t *testing.T) (dir string, db *store.Store) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "data")
	must(t, os.MkdirAll(filepath.Join(dir, Profiles), 0o700))
	db, err := store.Open(t.Context(), filepath.Join(dir, Database))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.AddUser(t.Context(), store.User{Name: "Ann", PasswordHash: "hash", Role: store.Admin}, false)
	must(t, err)
	for name, text := range map[string]string{
		AppKey: "secret\n", TMDBKey: "another\n", "online/a.jpg": "fetched again", "profiles/tv.toml": "name = 'TV'", "profiles/notes.txt": "not one", "artwork/a.jpg": "made again", "prepared/x.mp4": "made again",
	} {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	return dir, db
}

func list(t *testing.T, dir string) (all []string) {
	t.Helper()
	must(t, filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			name, err = filepath.Rel(dir, name)
			all = append(all, filepath.ToSlash(name))
		}
		return err
	}))
	return all
}

func TestThereAndBack(t *testing.T) {
	dir, db := server(t) // which stays open, as when the server runs
	config := filepath.Join(t.TempDir(), "my.toml")
	must(t, os.WriteFile(config, []byte("[web]\n"), 0o600))
	out := t.TempDir()
	file := filepath.Join(out, "a.tar.gz")
	must(t, Write(t.Context(), dir, config, file))
	if left := list(t, out); !slices.Equal(left, []string{"a.tar.gz"}) {
		t.Errorf("left %v", left)
	}
	if stat, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && stat.Mode().Perm() != 0o600) {
		t.Errorf("%v, %v", stat.Mode(), err)
	}
	// What happens later isn't in it, and it's never replaced.
	_, err := db.AddUser(t.Context(), store.User{Name: "Bob", PasswordHash: "hash", Role: store.Viewer}, false)
	must(t, err)
	before, _ := os.ReadFile(file)
	if err := Write(t.Context(), dir, "", file); !errors.Is(err, fs.ErrExist) {
		t.Errorf("got %v", err)
	}
	if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
		t.Error("the backup has changed")
	}

	to := filepath.Join(t.TempDir(), "new", "data")
	settings, from, err := Restore(t.Context(), file, to)
	if err != nil || string(settings) != "[web]\n" || from == "" {
		t.Fatalf("%q, %q, %v", settings, from, err)
	}
	if got := list(t, to); !slices.Equal(got, []string{AppKey, Database, "profiles/tv.toml", TMDBKey}) {
		t.Errorf("restored %v", got)
	}
	if key, err := os.ReadFile(filepath.Join(to, AppKey)); string(key) != "secret\n" || err != nil {
		t.Errorf("the key is %q, %v", key, err)
	}
	again, err := store.Open(t.Context(), filepath.Join(to, Database))
	must(t, err)
	defer again.Close()
	users, err := again.Users(t.Context())
	if err != nil || len(users) != 1 || users[0].Name != "Ann" {
		t.Errorf("got %+v, %v", users, err)
	}

	// Nothing is ever put over what's there.
	for _, name := range []string{AppKey, TMDBKey, Database, "omgmedia.db-wal", Profiles} {
		used := t.TempDir()
		must(t, os.WriteFile(filepath.Join(used, name), []byte("mine"), 0o600))
		if _, _, err := Restore(t.Context(), file, used); err == nil || !strings.Contains(err.Error(), "already") {
			t.Errorf("%s: got %v", name, err)
		}
		if got := list(t, used); !slices.Equal(got, []string{name}) {
			t.Errorf("now there's %v", got)
		}
	}
}

func TestNothingToBackUp(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	if err := Write(t.Context(), dir, "", filepath.Join(out, "a")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
	if len(list(t, dir))+len(list(t, out)) > 0 {
		t.Error("it left something behind")
	}
}

func TestLinksArentFollowed(t *testing.T) {
	dir, _ := server(t)
	secret := filepath.Join(t.TempDir(), "secret")
	must(t, os.WriteFile(secret, []byte("secret"), 0o600))
	if err := os.Symlink(secret, filepath.Join(dir, "profiles", "link.toml")); err != nil {
		t.Skip("there are no links here: ", err)
	}
	if err := Write(t.Context(), dir, "", filepath.Join(t.TempDir(), "a")); err == nil {
		t.Error("it backed up something from elsewhere")
	}
}

type entry struct {
	name, text string
	kind       byte
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.text)), Typeflag: e.kind}
		if e.kind == tar.TypeSymlink {
			h.Size, h.Linkname = 0, e.text
		}
		must(t, w.WriteHeader(h))
		if h.Size > 0 {
			_, err := w.Write([]byte(e.text))
			must(t, err)
		}
	}
	must(t, errors.Join(w.Close(), z.Close()))
	return b.Bytes()
}

func TestBadBackups(t *testing.T) {
	dir, _ := server(t)
	file := filepath.Join(t.TempDir(), "good")
	must(t, Write(t.Context(), dir, "", file))
	good, err := os.ReadFile(file)
	must(t, err)

	database := func(change string) string {
		path := filepath.Join(t.TempDir(), "x.db")
		must(t, store.Snapshot(t.Context(), filepath.Join(dir, Database), path))
		db, err := sql.Open("sqlite", path)
		must(t, err)
		_, err = db.Exec(change)
		must(t, errors.Join(err, db.Close()))
		data, err := os.ReadFile(path)
		must(t, err)
		return string(data)
	}
	first := entry{label, `{"format":1,"version":"0.1.0"}`, tar.TypeReg}
	db := entry{Database, database("SELECT 1"), tar.TypeReg}
	changed := bytes.Clone(good)
	changed[len(changed)/2] ^= 0xff
	for name, tt := range map[string]struct {
		data []byte
		want string
	}{
		"nothing":            {nil, "isn't a backup"},
		"something else":     {[]byte("hello, this is a text"), "isn't a backup"},
		"cut off":            {good[:len(good)-20], "damaged"},
		"changed":            {changed, ""},
		"no label":           {archive(t, db), "isn't a backup"},
		"a newer backup":     {archive(t, entry{label, `{"format":2,"version":"9"}`, tar.TypeReg}, db), "newer version"},
		"a newer database":   {archive(t, first, entry{Database, database("PRAGMA user_version = 9999"), tar.TypeReg}), "newer"},
		"no database":        {archive(t, first), "no database"},
		"not a database":     {archive(t, first, entry{Database, "hello", tar.TypeReg}), "can't be used"},
		"two of them":        {archive(t, first, db, db), "isn't a backup"},
		"a link":             {archive(t, first, entry{AppKey, "/etc/passwd", tar.TypeSymlink}, db), "isn't a backup"},
		"a way out":          {archive(t, first, entry{"profiles/../../x.toml", "x", tar.TypeReg}, db), "isn't a backup"},
		"a full path":        {archive(t, first, entry{"/tmp/x.toml", "x", tar.TypeReg}, db), "isn't a backup"},
		"a way out, Windows": {archive(t, first, entry{`profiles/..\..\x.toml`, "x", tar.TypeReg}, db), "isn't a backup"},
		"a large key":        {archive(t, first, entry{AppKey, strings.Repeat("x", maxSmall+1), tar.TypeReg}, db), "too large"},
	} {
		file := filepath.Join(t.TempDir(), "bad")
		must(t, os.WriteFile(file, tt.data, 0o600))
		to := t.TempDir()
		if _, _, err := Restore(t.Context(), file, to); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v", name, err)
		}
		if left, _ := os.ReadDir(to); len(left) > 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := t.TempDir()
	if err := Write(ctx, dir, "", filepath.Join(out, "a")); err == nil || len(list(t, out)) > 0 {
		t.Errorf("cancelled: %v, and left %v", err, list(t, out))
	}
}

func FuzzUnpack(f *testing.F) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, name := range []string{label, Database, "profiles/a.toml"} {
		_ = w.WriteHeader(&tar.Header{Name: name, Size: 2, Mode: 0o600, Typeflag: tar.TypeReg})
		_, _ = fmt.Fprint(w, "{}")
	}
	_ = errors.Join(w.Close(), z.Close())
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		_, _, _ = unpack(t.Context(), bytes.NewReader(data), filepath.Join(dir, "a"))
		if entries, _ := os.ReadDir(dir); len(entries) > 1 {
			t.Errorf("it left the folder: %v", entries)
		}
	})
}

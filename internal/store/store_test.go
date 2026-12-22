package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func version(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenCreatesThenReopensUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "omgmedia.db")

	s := openStore(t, path)
	files, err := fs.Glob(embedded, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if v := version(t, s.db); v != len(files) || v == 0 {
		t.Errorf("new database is at version %d, want %d", v, len(files))
	}
	if _, err := s.db.Exec("INSERT INTO server_state VALUES ('device_uuid', 'abc')"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	s = openStore(t, path)
	var uuid string
	if err := s.db.QueryRow("SELECT value FROM server_state WHERE key = 'device_uuid'").Scan(&uuid); err != nil || uuid != "abc" {
		t.Errorf("got %q, %v", uuid, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, after) {
		t.Error("reopening changed the database file")
	}
}

func TestOpenHandlesAwkwardPaths(t *testing.T) {
	name := "a b?c#d%20é.db"
	if runtime.GOOS == "windows" {
		name = "a b#d%20é.db" // no file can have a ? there
	}
	path := filepath.Join(t.TempDir(), name)
	openStore(t, path)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database isn't where it was asked for: %v", err)
	}
}

func TestConnectionSettings(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	// Hold several connections, since settings apply to each separately.
	for range 3 {
		conn, err := s.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for pragma, want := range map[string]string{
			"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "5000", "synchronous": "1",
		} {
			var got string
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("%s = %q, %v; want %q", pragma, got, err, want)
			}
		}
	}
}

func TestReadersDoNotWaitForAWriter(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	write, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Rollback()
	if _, err := write.Exec("INSERT INTO server_state VALUES ('k', 'v')"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	read, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("a read transaction waited for the writer: %v", err)
	}
	defer read.Rollback()
	var n int
	if err := read.QueryRow("SELECT count(*) FROM server_state WHERE key = 'k'").Scan(&n); err != nil || n != 0 {
		t.Errorf("got %d rows, %v; want none before the commit", n, err)
	}
}

func file(sql string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(sql)} }

func TestMigrateAppliesOnlyWhatIsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	// Running the first migration twice would fail: the table would exist.
	migrations := fstest.MapFS{"0001_a.sql": file("CREATE TABLE a (x); INSERT INTO a VALUES (1);")}
	db, err := open(t.Context(), path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	migrations["0002_b.sql"] = file("ALTER TABLE a ADD COLUMN y; UPDATE a SET y = 2;")
	db, err = open(t.Context(), path, migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var x, y int
	if err := db.QueryRow("SELECT x, y FROM a").Scan(&x, &y); err != nil || x != 1 || y != 2 {
		t.Errorf("got %d, %d, %v", x, y, err)
	}
}

func TestFailedMigrationLeavesNothingBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	good := fstest.MapFS{"0001_a.sql": file("CREATE TABLE a (x);")}
	bad := fstest.MapFS{
		"0001_a.sql": good["0001_a.sql"],
		"0002_b.sql": file("CREATE TABLE b (x); INSERT INTO missing VALUES (1);"),
	}
	if _, err := open(t.Context(), path, bad); err == nil || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("got %v, want an error naming the migration", err)
	}

	db, err := open(t.Context(), path, good)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'b'").Scan(&tables); err != nil || tables != 0 {
		t.Errorf("half a migration was kept (%d, %v)", tables, err)
	}
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	newer := fstest.MapFS{"0001_a.sql": file("SELECT 1;"), "0002_b.sql": file("SELECT 1;")}
	db, err := open(t.Context(), path, newer)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	older := fstest.MapFS{"0001_a.sql": newer["0001_a.sql"]}
	if _, err := open(t.Context(), path, older); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("got %v, want a refusal", err)
	}
}

func TestMigrationNumbersMustBeContiguous(t *testing.T) {
	for _, names := range [][]string{{"0002_a.sql"}, {"0001_a.sql", "0003_b.sql"}, {"0001_a.sql", "0001_b.sql"}, {"1_a.sql"}, {"first.sql"}} {
		migrations := fstest.MapFS{}
		for _, name := range names {
			migrations[name] = file("SELECT 1;")
		}
		if _, err := open(t.Context(), filepath.Join(t.TempDir(), "test.db"), migrations); err == nil {
			t.Errorf("%v was accepted", names)
		}
	}
}

func TestConcurrentOpensMigrateOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	migrations := fstest.MapFS{"0001_a.sql": file("CREATE TABLE a (x); INSERT INTO a VALUES (1);")}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			db, err := open(t.Context(), path, migrations)
			if err != nil {
				t.Error(err)
				return
			}
			defer db.Close()
			var n int
			if err := db.QueryRow("SELECT count(*) FROM a").Scan(&n); err != nil || n != 1 {
				t.Errorf("got %d rows, %v", n, err)
			}
		})
	}
	wg.Wait()
}

// TestFTS5 settles task M0.5: the search index (M1.8) relies on these.
func TestFTS5(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	_, err := s.db.Exec(`
		CREATE VIRTUAL TABLE fts_test USING fts5(title, artist, tokenize = 'unicode61 remove_diacritics 2');
		INSERT INTO fts_test (rowid, title, artist) VALUES
			(1, 'Homogenic', 'Björk'), (2, 'The Third Man', ''), (3, 'Third', 'Portishead');`)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, query string
		want        []int
	}{
		{"accents ignored", "bjork", []int{1}},
		{"prefix", "port*", []int{3}},
		{"one column", "title:third", []int{2, 3}},
		{"no match", "nothing", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := s.db.Query("SELECT rowid FROM fts_test WHERE fts_test MATCH ? ORDER BY rowid", tt.query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []int
			for rows.Next() {
				var id int
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				got = append(got, id)
			}
			if err := rows.Err(); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	var rank float64
	if err := s.db.QueryRow("SELECT bm25(fts_test) FROM fts_test WHERE fts_test MATCH 'homogenic'").Scan(&rank); err != nil {
		t.Errorf("ranking: %v", err)
	}
}

func TestDatabaseIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such permissions")
	}
	for name, existing := range map[string]bool{"new": false, "existing": true} {
		path := filepath.Join(t.TempDir(), "test.db")
		if existing {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		openStore(t, path)
		for _, suffix := range []string{"", "-wal"} {
			if stat, err := os.Stat(path + suffix); err != nil || stat.Mode().Perm() != 0o600 {
				t.Errorf("%s%s: %v, %v", name, suffix, stat.Mode(), err)
			}
		}
	}
}

func TestDevices(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "omgmedia.db"))
	tv := Device{
		ID: "dlna:tv", Name: "TV", Maker: "Acme", Model: "One", Address: "192.0.2.1", Agent: "TV/1.0", Seen: time.Unix(1_700_000_000, 0),
		Label: "Den", Profile: "samsung", Blocked: true, Quality: "720p", DrawSubtitles: true,
	}
	radio := Device{ID: "addr:192.0.2.2", Address: "192.0.2.2", Seen: time.Unix(1_700_000_001, 0)}
	check := func(want ...Device) {
		t.Helper()
		got, err := s.Devices(t.Context())
		slices.SortFunc(got, func(a, b Device) int { return strings.Compare(b.ID, a.ID) })
		if err != nil || !slices.EqualFunc(got, want, func(a, b Device) bool {
			same := a.Seen.Equal(b.Seen)
			a.Seen, b.Seen = time.Time{}, time.Time{}
			return same && a == b
		}) {
			t.Errorf("got %+v, %v, want %+v", got, err, want)
		}
	}
	check()
	for _, d := range []Device{tv, radio} {
		if err := s.SaveDevice(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	check(tv, radio)
	tv.Label, tv.Blocked = "", false
	if err := s.SaveDevice(t.Context(), tv); err != nil {
		t.Fatal(err)
	}
	check(tv, radio)
	for range 2 { // the second time there's nothing to forget
		if err := s.ForgetDevice(t.Context(), tv.ID); err != nil {
			t.Fatal(err)
		}
	}
	check(radio)
}

// Package store owns the SQLite database: opening it, and migrating its schema.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite" // also registers the "sqlite" driver
	sqlite3 "modernc.org/sqlite/lib"
)

// maxConns bounds the pool. SQLite allows many readers but only one writer,
// so more connections than this would mostly wait.
const maxConns = 8

// busyTimeout is how long to wait for another connection's lock.
const busyTimeout = 5 * time.Second

//go:embed migrations/*.sql
var embedded embed.FS

// Store is the server's database.
type Store struct {
	db *sql.DB
}

// Open opens the database at path, creating it if needed, and applies any
// migrations it hasn't had. The directory must exist.
func Open(ctx context.Context, path string) (*Store, error) {
	migrations, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return nil, err
	}
	if err := restrict(path); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db, err := open(ctx, path, migrations)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// restrict lets only the owner read the database, as it holds password
// hashes. SQLite gives its other files the same permissions.
func restrict(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Ping checks that the database can be used.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.QueryRowContext(ctx, `SELECT 1`).Scan(new(int))
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

func open(ctx context.Context, path string, migrations fs.FS) (*sql.DB, error) {
	name, err := dsn(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	if err := migrateWhenFree(ctx, db, migrations); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

// migrateWhenFree migrates, trying again if another process has the database
// locked. SQLite doesn't wait by itself, whatever busy_timeout says, when a
// new database is being switched to WAL.
func migrateWhenFree(ctx context.Context, db *sql.DB, migrations fs.FS) error {
	deadline := time.Now().Add(busyTimeout)
	for {
		err := migrate(ctx, db, migrations)
		busy, ok := errors.AsType[*sqlite.Error](err)
		// The low byte is the main code; the rest says more about it.
		if !ok || busy.Code()&0xFF != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return err
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func dsn(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	name := filepath.ToSlash(abs)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name // C:/ on Windows
	}
	u := url.URL{
		Scheme: "file",
		Path:   name, // escaped, so names containing ? or # work
		RawQuery: url.Values{
			"_busy_timeout": {strconv.FormatInt(busyTimeout.Milliseconds(), 10)},
			"_foreign_keys": {"on"},
			"_journal_mode": {"WAL"},
			"_synchronous":  {"NORMAL"}, // can't corrupt the database under WAL
			// Take the write lock when a transaction starts. Upgrading a read
			// transaction later fails at once instead of waiting. Transactions
			// opened with sql.TxOptions.ReadOnly are unaffected.
			"_txlock": {"immediate"},
			"_dqs":    {"0"}, // a misspelt "column" is an error, not a string
		}.Encode(),
	}
	return u.String(), nil
}

// migrate applies the files in migrations, named 0001_name.sql, 0002_name.sql
// and so on. The database records the last one applied in user_version.
func migrate(ctx context.Context, db *sql.DB, migrations fs.FS) error {
	names, err := fs.Glob(migrations, "*.sql") // sorted
	if err != nil {
		return err
	}
	for i, name := range names {
		prefix, _, _ := strings.Cut(name, "_")
		if n, err := strconv.Atoi(prefix); err != nil || len(prefix) != 4 || n != i+1 {
			return fmt.Errorf("migration %s: expected number %04d", name, i+1)
		}
	}

	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(names) {
		return fmt.Errorf("schema version %d is newer than this program supports (%d); upgrade OMGMedia", version, len(names))
	}
	for i := version; i < len(names); i++ {
		if err := apply(ctx, db, migrations, names[i], i+1); err != nil {
			return fmt.Errorf("migration %s: %w", names[i], err)
		}
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, migrations fs.FS, name string, version int) error {
	script, err := fs.ReadFile(migrations, name)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect once committed

	// Another process may have migrated while this one waited for the lock.
	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current >= version {
		return nil
	}
	if _, err := tx.ExecContext(ctx, string(script)); err != nil {
		return err
	}
	// PRAGMA takes no bound parameters.
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil { // NOSONAR: PRAGMA takes no bound values, and this is a number
		return err
	}
	return tx.Commit()
}

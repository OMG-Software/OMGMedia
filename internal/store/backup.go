package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
)

// Snapshot writes all of the database at path to a new file, into, as it is at one
// moment. A server can go on using the database meanwhile, even an older one, as
// nothing in it is changed.
func Snapshot(ctx context.Context, path, into string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	// Made by us, so that nobody else can read it. SQLite takes it if it's empty.
	f, err := os.OpenFile(into, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	name, err := dsn(path)
	if err != nil {
		return err
	}
	u, err := url.Parse(name)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Del("_journal_mode") // leave that as it is
	q.Set("mode", "rw")    // which never makes a new one
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, into); err != nil {
		return fmt.Errorf("copy the database: %w", err)
	}
	return nil
}

// Revive makes a database that was copied fit to be used again, and fails if it's
// damaged or from a newer version. Whoever was logged in then has to log in
// again. Devices are told that anything may have changed.
func Revive(ctx context.Context, path string) (err error) {
	s, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	var found string
	if err := s.db.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&found); err != nil {
		return err
	}
	if found != "ok" {
		return fmt.Errorf("the database is damaged: %s", found)
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM web_sessions`)
		_, err2 := tx.ExecContext(ctx, `UPDATE server_state SET value = (CAST(value AS INTEGER) + 1000000) % 4294967296 WHERE key = 'system_update_id'`)
		return errors.Join(err, err2)
	})
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AppPassword lets a music app in on behalf of a user.
type AppPassword struct {
	ID      int64
	UserID  int64
	Name    string // what the user calls it
	Hash    []byte // to find it by
	Sealed  []byte // the password itself, which only the auth package can open
	Created time.Time
	Used    time.Time // when it was last used, to within an hour, or zero
	UsedBy  string    // what the app calls itself
}

// MaxAppPasswords is how many a user can have.
const MaxAppPasswords = 50

// ErrTooMany means that a user has as many app passwords as they can have.
var ErrTooMany = errors.New("too many app passwords")

const appPasswordColumns = `a.id, a.user_id, a.name, a.hash, a.sealed, a.created_at, a.used_at, a.used_by`

func (a *AppPassword) dest(created, used *int64) []any {
	return []any{&a.ID, &a.UserID, &a.Name, &a.Hash, &a.Sealed, created, used, &a.UsedBy}
}

func scanAppPassword(rows *sql.Rows, a *AppPassword) error {
	var created, used int64
	err := rows.Scan(a.dest(&created, &used)...)
	a.Created, a.Used = time.Unix(created, 0), unixTime(used)
	return err
}

// unixTime is the time that a column stands for, where 0 is never.
func unixTime(seconds int64) time.Time {
	if seconds == 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0)
}

// AddAppPassword saves a new password and returns it with its ID.
func (s *Store) AddAppPassword(ctx context.Context, a AppPassword) (AppPassword, error) {
	a.Created = time.Unix(time.Now().Unix(), 0)
	err := s.write(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM app_passwords WHERE user_id = ?`, a.UserID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxAppPasswords {
			return ErrTooMany
		}
		return tx.QueryRowContext(ctx, `INSERT INTO app_passwords (user_id, name, hash, sealed, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			a.UserID, a.Name, a.Hash, a.Sealed, a.Created.Unix()).Scan(&a.ID)
	})
	return a, err
}

// AppPasswords returns a user's app passwords, newest first.
func (s *Store) AppPasswords(ctx context.Context, userID int64) ([]AppPassword, error) {
	return query(ctx, s.db, scanAppPassword, `SELECT `+appPasswordColumns+` FROM app_passwords a WHERE a.user_id = ? ORDER BY a.id DESC`, userID)
}

// AppPasswordsOf returns the app passwords of the user with a name, and the
// user. There are none if there's no such user.
func (s *Store) AppPasswordsOf(ctx context.Context, name string) (u User, all []AppPassword, err error) {
	all, err = query(ctx, s.db, func(rows *sql.Rows, a *AppPassword) error { return scanAppLogin(rows, a, &u) },
		`SELECT `+appPasswordColumns+`, `+appUserColumns+` FROM app_passwords a JOIN users u ON u.id = a.user_id WHERE u.name = ?`, name)
	return u, all, err
}

// AppPasswordByHash finds an app password, and whose it is.
func (s *Store) AppPasswordByHash(ctx context.Context, hash []byte) (u User, a AppPassword, err error) {
	a, err = one(query(ctx, s.db, func(rows *sql.Rows, a *AppPassword) error { return scanAppLogin(rows, a, &u) },
		`SELECT `+appPasswordColumns+`, `+appUserColumns+` FROM app_passwords a JOIN users u ON u.id = a.user_id WHERE a.hash = ?`, hash))
	return u, a, err
}

// The password's hash isn't among them, as an app must never be checked
// against it.
const appUserColumns = `u.id, u.name, u.role`

func scanAppLogin(rows *sql.Rows, a *AppPassword, u *User) error {
	var created, used int64
	err := rows.Scan(append(a.dest(&created, &used), &u.ID, &u.Name, &u.Role)...)
	a.Created, a.Used = time.Unix(created, 0), unixTime(used)
	return err
}

// HasAppPassword reports whether an app password still works.
func (s *Store) HasAppPassword(ctx context.Context, id int64) (has bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_passwords WHERE id = ?)`, id).Scan(&has)
	return has, err
}

// HasAppPasswords reports whether anyone has one.
func (s *Store) HasAppPasswords(ctx context.Context) (has bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_passwords)`).Scan(&has)
	return has, err
}

// UseAppPassword notes when a password was used, and by which app.
func (s *Store) UseAppPassword(ctx context.Context, id int64, by string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE app_passwords SET used_at = ?, used_by = ? WHERE id = ?`, now.Unix(), by, id)
	return err
}

// DeleteAppPassword revokes one of a user's app passwords.
func (s *Store) DeleteAppPassword(ctx context.Context, userID, id int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM app_passwords WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

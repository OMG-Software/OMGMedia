package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Role says what a user may do.
type Role string

const (
	Admin  Role = "admin"
	Viewer Role = "viewer"
	// Guest is someone without a login. No account can have this role.
	Guest Role = "guest"
)

// User is a web interface account.
type User struct {
	ID           int64
	Name         string // compared without case
	PasswordHash string
	Role         Role
}

var (
	// ErrExists means the name is taken.
	ErrExists = errors.New("already exists")
	// ErrLastAdmin means the change would leave nobody in charge.
	ErrLastAdmin = errors.New("the last admin can't be removed")
	// ErrSetUp means the first account has already been made.
	ErrSetUp = errors.New("already set up")
)

const userColumns = `id, name, password_hash, role`

func scanUser(rows *sql.Rows, u *User) error {
	return rows.Scan(&u.ID, &u.Name, &u.PasswordHash, &u.Role)
}

// Users returns every account, by name.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	return query(ctx, s.db, scanUser, `SELECT `+userColumns+` FROM users ORDER BY name`)
}

// UserByName finds an account, ignoring case.
func (s *Store) UserByName(ctx context.Context, name string) (User, error) {
	return one(query(ctx, s.db, scanUser, `SELECT `+userColumns+` FROM users WHERE name = ?`, name))
}

// HasUsers reports whether the first account has been made.
func (s *Store) HasUsers(ctx context.Context) (has bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&has)
	return has, err
}

// AddUser saves a new account and returns it with its ID. If first is true it
// fails with ErrSetUp unless there are no accounts at all.
func (s *Store) AddUser(ctx context.Context, u User, first bool) (User, error) {
	err := s.write(ctx, func(tx *sql.Tx) error {
		if first {
			var has bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&has); err != nil {
				return err
			}
			if has {
				return ErrSetUp
			}
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO users (name, password_hash, role, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING RETURNING id`, u.Name, u.PasswordHash, u.Role, time.Now().Unix()).Scan(&u.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrExists
		}
		return err
	})
	return u, err
}

// UpdateUser changes an account's role, its password, or both. Zero values
// leave them alone. A new password ends all the user's sessions, and removes
// the passwords of their music apps, as it may be there to keep someone out.
func (s *Store) UpdateUser(ctx context.Context, id int64, role Role, passwordHash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE users SET role = coalesce(nullif(?, ''), role),
			password_hash = coalesce(nullif(?, ''), password_hash) WHERE id = ?`, role, passwordHash, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		if passwordHash != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM web_sessions WHERE user_id = ?`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM app_passwords WHERE user_id = ?`, id); err != nil {
				return err
			}
		}
		return needAdmin(ctx, tx)
	})
}

// ChangePassword is for a user who gave their current password, with the hash
// was. It ends their other sessions. It fails with ErrNotFound if the password
// has been changed since that was checked, or if the session has ended.
func (s *Store) ChangePassword(ctx context.Context, id int64, was, passwordHash string, session []byte) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?
			AND EXISTS (SELECT 1 FROM web_sessions WHERE token_hash = ? AND user_id = users.id)`, passwordHash, id, was, session)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM web_sessions WHERE user_id = ? AND token_hash IS NOT ?`, id, session)
		return err
	})
}

// DeleteUser removes an account with its sessions, watch state and playlists.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := playlistChanged(ctx, tx, usersPlaylist, id); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		return needAdmin(ctx, tx)
	})
}

func needAdmin(ctx context.Context, tx *sql.Tx) error {
	var has bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&has); err != nil {
		return err
	}
	if !has {
		return ErrLastAdmin
	}
	return nil
}

// AddSession saves a login, and clears out old ones. It fails with ErrNotFound
// if the user has gone, or has another password than u by now.
func (s *Store) AddSession(ctx context.Context, tokenHash []byte, u User, expires time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO web_sessions (token_hash, user_id, expires_at)
			SELECT ?, id, ? FROM users WHERE id = ? AND password_hash = ?`, tokenHash, expires.Unix(), u.ID, u.PasswordHash)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		return nil
	})
}

// Session returns who is logged in with a token, and until when.
func (s *Store) Session(ctx context.Context, tokenHash []byte) (u User, expires time.Time, err error) {
	var unix int64
	err = s.db.QueryRowContext(ctx, `SELECT u.id, u.name, u.password_hash, u.role, w.expires_at
		FROM web_sessions w JOIN users u ON u.id = w.user_id WHERE w.token_hash = ? AND w.expires_at > ?`,
		tokenHash, time.Now().Unix()).Scan(&u.ID, &u.Name, &u.PasswordHash, &u.Role, &unix)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, time.Time{}, ErrNotFound
	}
	return u, time.Unix(unix, 0), err
}

// ExtendSession moves a session's expiry.
func (s *Store) ExtendSession(ctx context.Context, tokenHash []byte, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE web_sessions SET expires_at = ? WHERE token_hash = ?`, expires.Unix(), tokenHash)
	return err
}

// DeleteSession logs out.
func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// SubtitleChoice returns the subtitles that a user chose last.
func (s *Store) SubtitleChoice(ctx context.Context, userID int64) (c media.SubtitleChoice, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT subtitles, subtitles_hearing_impaired FROM users WHERE id = ?`, userID).Scan(&c.Language, &c.HearingImpaired)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// SetSubtitleChoice remembers the subtitles that a user chose.
func (s *Store) SetSubtitleChoice(ctx context.Context, userID int64, c media.SubtitleChoice) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET subtitles = ?, subtitles_hearing_impaired = ? WHERE id = ?`, c.Language, c.HearingImpaired, userID)
	return err
}

// SoundChoice returns the language of the sound that a user chose last, or "".
func (s *Store) SoundChoice(ctx context.Context, userID int64) (language string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT sound FROM users WHERE id = ?`, userID).Scan(&language)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return language, err
}

// SetSoundChoice remembers the language of the sound that a user chose.
func (s *Store) SetSoundChoice(ctx context.Context, userID int64, language string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET sound = ? WHERE id = ?`, language, userID)
	return err
}

// Progress is how far a user has got with an item.
type Progress struct {
	Position  time.Duration // where to resume, or 0
	Completed bool          // played to the end at least once since last reset
	Plays     int           // how often it was played; only AddPlay changes it
}

// finished is how much of an item counts as all of it, allowing for credits.
const finished = 0.95

// At returns the progress after playing to a position in an item of some
// length, which may be 0 if it isn't known.
func (p Progress) At(position, length time.Duration) Progress {
	if length > 0 && position.Seconds() >= length.Seconds()*finished {
		p.Position, p.Completed = 0, true
		return p
	}
	p.Position = position.Round(time.Millisecond)
	return p
}

// SetProgress saves a user's progress, apart from Plays. It fails with
// ErrNotFound if there is no such item or user.
func (s *Store) SetProgress(ctx context.Context, userID, itemID int64, p Progress) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO watch_state (user_id, item_id, position_ms, completed, updated_at)
		SELECT u.id, i.id, ?, ?, ? FROM users u, items i WHERE u.id = ? AND i.id = ?
		ON CONFLICT DO UPDATE SET position_ms = excluded.position_ms, completed = excluded.completed, updated_at = excluded.updated_at`,
		p.Position.Milliseconds(), p.Completed, time.Now().Unix(), userID, itemID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

// AddPlay records that a user has played an item, and when. It fails with
// ErrNotFound if there is no such item or user.
func (s *Store) AddPlay(ctx context.Context, userID, itemID int64, when time.Time) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO watch_state (user_id, item_id, position_ms, completed, updated_at, plays, played_at)
		SELECT u.id, i.id, 0, 0, ?, 1, ? FROM users u, visible_items i WHERE u.id = ? AND i.id = ?
		ON CONFLICT DO UPDATE SET plays = plays + 1, played_at = max(played_at, excluded.played_at)`,
		time.Now().Unix(), when.Unix(), userID, itemID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

// Progress returns a user's progress with each of the items they've started.
func (s *Store) Progress(ctx context.Context, userID int64, itemIDs []int64) (map[int64]Progress, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	args := []any{userID}
	for _, id := range itemIDs {
		args = append(args, id)
	}
	type row struct {
		id int64
		p  Progress
	}
	rows, err := query(ctx, s.db, func(rows *sql.Rows, r *row) error {
		var ms int64
		err := rows.Scan(&r.id, &ms, &r.p.Completed, &r.p.Plays)
		r.p.Position = time.Duration(ms) * time.Millisecond
		return err
	}, `SELECT item_id, position_ms, completed, plays FROM watch_state WHERE user_id = ? AND item_id IN (?`+
		strings.Repeat(", ?", len(itemIDs)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	progress := make(map[int64]Progress, len(rows))
	for _, r := range rows {
		progress[r.id] = r.p
	}
	return progress, nil
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Move is a file's old and new path, relative to its library.
type Move struct{ From, To string }

// Action is what a Change does.
type Action string

const (
	Relocate Action = "move"    // to another name or folder
	Trash    Action = "trash"   // into the trash
	Restore  Action = "restore" // back out of it
	Erase    Action = "erase"   // for good
	Add      Action = "add"     // a file that was uploaded
)

// Change is a change to a media file and those that go with it, while it's
// under way. The media file is always the last of Moves. So if that has
// moved, they all have.
type Change struct {
	ID        int64
	LibraryID int64
	FileID    int64 // 0 if it's new
	Action    Action
	Moves     []Move
	Ref       string // the ID of the trash or the upload, if it's about one
	User      string // the name of whoever asked for it
}

// Main returns where the media file itself goes.
func (c Change) Main() Move { return c.Moves[len(c.Moves)-1] }

// encodeMoves writes paths as base64, since they needn't be valid text.
func encodeMoves(moves []Move) string {
	raw := make([][2][]byte, len(moves))
	for i, m := range moves {
		raw[i] = [2][]byte{[]byte(m.From), []byte(m.To)}
	}
	data, _ := json.Marshal(raw) // it can't fail
	return string(data)
}

type moveList struct{ to *[]Move }

func (l moveList) Scan(value any) error {
	text, _ := value.(string)
	var raw [][2][]byte
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return fmt.Errorf("stored paths: %w", err)
	}
	if len(raw) == 0 {
		return errors.New("stored paths: there are none")
	}
	*l.to = nil
	for _, m := range raw {
		*l.to = append(*l.to, Move{string(m[0]), string(m[1])})
	}
	return nil
}

// Begin records a change before any file moves. It's on the disk when this
// returns, so that not even a power cut can leave files that nobody knows
// about.
func (s *Store) Begin(ctx context.Context, c Change) (Change, error) {
	err := s.writeDurably(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO changes (library_id, file_id, action, moves, ref, user_name) VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
			c.LibraryID, c.FileID, c.Action, encodeMoves(c.Moves), c.Ref, c.User).Scan(&c.ID)
	})
	return c, err
}

// writeDurably is write, but waits until the result would survive a power cut.
// Otherwise the last few transactions may be lost, though never part of one.
func (s *Store) writeDurably(ctx context.Context, f func(*sql.Tx) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return err
	}
	defer func() {
		_, e := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`)
		err = errors.Join(err, e)
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect once committed
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Changes returns the changes that are under way in a library, oldest first.
func (s *Store) Changes(ctx context.Context, libraryID int64) ([]Change, error) {
	return query(ctx, s.db, func(rows *sql.Rows, c *Change) error {
		return rows.Scan(&c.ID, &c.LibraryID, &c.FileID, &c.Action, moveList{&c.Moves}, &c.Ref, &c.User)
	}, `SELECT id, library_id, file_id, action, moves, ref, user_name FROM changes WHERE library_id = ? ORDER BY id`, libraryID)
}

// Cancel forgets a change that came to nothing.
func (s *Store) Cancel(ctx context.Context, c Change) error {
	return s.write(ctx, func(tx *sql.Tx) error { return finish(ctx, tx, c) })
}

// finish forgets that a change was under way, in the transaction that saves
// its result.
func finish(ctx context.Context, tx *sql.Tx, c Change) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM changes WHERE id = ?`, c.ID)
	return err
}

// Relocated saves the result of a Relocate or an Add. f is the file as it is
// now. Its subtitles keep their IDs.
func (s *Store) Relocated(ctx context.Context, c Change, f ScannedFile, now time.Time) (itemID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := vacate(ctx, tx, c.LibraryID, f.Path, f.ID, now); err != nil {
			return err
		}
		for _, m := range c.Moves {
			if _, err := tx.ExecContext(ctx, `DELETE FROM subtitles WHERE file_id = ? AND path = ?`, c.FileID, m.To); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE subtitles SET path = ? WHERE file_id = ? AND path = ?`, m.To, c.FileID, m.From); err != nil {
				return err
			}
		}
		if err := saveFile(ctx, tx, c.LibraryID, f, now); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(item_id, 0) FROM files WHERE library_id = ? AND path = ? AND missing_since IS NULL`,
			c.LibraryID, f.Path).Scan(&itemID); err != nil {
			return err
		}
		if c.Action == Add {
			if _, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE id = ?`, c.Ref); err != nil {
				return err
			}
		}
		if err := prune(ctx, tx, c.LibraryID); err != nil {
			return err
		}
		return errors.Join(finish(ctx, tx, c), sharedChanged(ctx, tx, c.LibraryID))
	})
	return itemID, err
}

// vacate marks another file as missing if it's still thought to be at a path
// where we have just put one. Since that worked, it can't be there any more.
func vacate(ctx context.Context, tx *sql.Tx, libraryID int64, path string, except int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE files SET missing_since = ? WHERE library_id = ? AND path = ? AND id != ? AND missing_since IS NULL`,
		now.Unix(), libraryID, path, except)
	return err
}

// Trashed is a file in the trash, with those that went with it.
type Trashed struct {
	ID        string
	LibraryID int64
	FileID    int64
	ItemID    int64 // 0 if it was never readable
	Title     string
	Moves     []Move // from where they were to where they are; the last is the media file
	Size      int64  // of the media file
	Deleted   time.Time
	User      string // who put it there
}

// PutInTrash saves the result of a Trash. The item is kept with all that's
// known about it, but nobody can see or play it.
func (s *Store) PutInTrash(ctx context.Context, c Change, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE files SET missing_since = coalesce(missing_since, ?) WHERE id = ?`, now.Unix(), c.FileID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trash (id, library_id, file_id, moves, deleted_at, user_name) VALUES (?, ?, ?, ?, ?, ?)`,
			c.Ref, c.LibraryID, c.FileID, encodeMoves(c.Moves), now.Unix(), c.User); err != nil {
			return err
		}
		return errors.Join(finish(ctx, tx, c), sharedChanged(ctx, tx, c.LibraryID))
	})
}

// TakeFromTrash saves the result of a Restore.
func (s *Store) TakeFromTrash(ctx context.Context, c Change) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := vacate(ctx, tx, c.LibraryID, c.Main().To, c.FileID, time.Now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, c.Ref); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET missing_since = NULL WHERE id = ?`, c.FileID); err != nil {
			return err
		}
		return errors.Join(finish(ctx, tx, c), sharedChanged(ctx, tx, c.LibraryID))
	})
}

// Erased saves the result of an Erase: everything about the item is forgotten.
func (s *Store) Erased(ctx context.Context, c Change) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var item sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT item_id FROM files WHERE id = ?`, c.FileID).Scan(&item)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, stmt := range []struct {
			text string
			arg  any
		}{
			{`DELETE FROM trash WHERE file_id = ?`, c.FileID},
			{`DELETE FROM files WHERE id = ?`, c.FileID},
			{`DELETE FROM items_fts WHERE rowid = ?`, item},
			{`DELETE FROM items WHERE id = ?`, item},
		} {
			if _, err := tx.ExecContext(ctx, stmt.text, stmt.arg); err != nil {
				return err
			}
		}
		return errors.Join(dropPictures(ctx, tx), prune(ctx, tx, c.LibraryID), finish(ctx, tx, c))
	})
}

const trashColumns = `t.id, t.library_id, t.file_id, coalesce(f.item_id, 0), coalesce(i.title, ''), t.moves, f.size, t.deleted_at, t.user_name
	FROM trash t JOIN files f ON f.id = t.file_id LEFT JOIN items i ON i.id = f.item_id`

func scanTrashed(rows *sql.Rows, t *Trashed) error {
	var at int64
	err := rows.Scan(&t.ID, &t.LibraryID, &t.FileID, &t.ItemID, &t.Title, moveList{&t.Moves}, &t.Size, &at, &t.User)
	t.Deleted = time.Unix(at, 0)
	return err
}

// Trash returns what's in the trash of every library, newest first, and how
// much there is.
func (s *Store) Trash(ctx context.Context, p Page) (list []Trashed, total int, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM trash`).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, offset := p.args()
	list, err = query(ctx, s.db, scanTrashed, `SELECT `+trashColumns+` ORDER BY t.deleted_at DESC, t.file_id DESC LIMIT ? OFFSET ?`, limit, offset)
	return list, total, err
}

// Trashed returns one thing in the trash.
func (s *Store) Trashed(ctx context.Context, id string) (Trashed, error) {
	return one(query(ctx, s.db, scanTrashed, `SELECT `+trashColumns+` WHERE t.id = ?`, id))
}

// SharesFiles returns which of some paths also belong to another file that's
// there, as its artwork or subtitles.
func (s *Store) SharesFiles(ctx context.Context, f File, paths []string) (map[string]bool, error) {
	shared := map[string]bool{}
	if len(paths) == 0 {
		return shared, nil
	}
	args := []any{f.ID, f.LibraryID}
	for _, p := range paths {
		args = append(args, p)
	}
	in := `(?` + strings.Repeat(`, ?`, len(paths)-1) + `)`
	for column, stmt := range map[string]string{
		"sidecar": `SELECT sidecar FROM files WHERE id != ? AND library_id = ? AND missing_since IS NULL AND sidecar IN ` + in,
		"path":    `SELECT s.path FROM subtitles s JOIN files f ON f.id = s.file_id WHERE f.id != ? AND f.library_id = ? AND f.missing_since IS NULL AND s.path IN ` + in,
	} {
		found, err := query(ctx, s.db, func(rows *sql.Rows, p *string) error { return rows.Scan(p) }, stmt, args...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", column, err)
		}
		for _, p := range found {
			shared[p] = true
		}
	}
	return shared, nil
}

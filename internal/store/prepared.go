package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// PrepareMode says which films of a library get a copy by themselves.
type PrepareMode string

const (
	PrepareOff    PrepareMode = "off"
	PreparePlayed PrepareMode = "played" // those that had to be converted when someone played them
	PrepareAll    PrepareMode = "all"    // those that common devices can't play
)

// Copy is a prepared copy of a file, which can be sent in its place.
type Copy struct {
	ID          int64
	Folder      string // the full path of the folder that it's in
	Name        string // its own, in there
	Size        int64
	Info        *media.Info
	Sound       int  // ffmpeg's number for the track of the film that it has, or -1
	PictureKept bool // the picture wasn't converted
	Made        time.Time
	Played      time.Time // zero if it never was
}

// copyOf starts an expression that finds the copy of a file, if there's one
// that's made from what the file is now.
const copyOf = `(SELECT json_object('id', p.id, 'folder', hex(p.folder), 'name', p.name, 'size', p.size, 'info', json(p.info), 'sound', p.sound,
	'kept', p.picture_kept, 'made', p.made_at, 'played', p.played_at)
	FROM prepared p WHERE p.state = 'ready' AND p.file_id = `

// endOfCopyOf goes after the file's ID in copyOf. It takes the name of the
// table with files.
func endOfCopyOf(files string) string { return ` AND p.fingerprint = ` + files + `.fingerprint)` }

// copyInto reads what copyOf finds.
type copyInto struct{ to **Copy }

func (c copyInto) Scan(value any) error {
	*c.to = nil
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("a prepared copy is a %T", value)
	}
	var row struct {
		ID, Size, Made, Played int64
		Folder, Name           string
		Info                   *media.Info
		Sound, Kept            int
	}
	if err := json.Unmarshal([]byte(text), &row); err != nil {
		return err
	}
	folder, err := hex.DecodeString(row.Folder)
	if err != nil {
		return err
	}
	if row.Info == nil {
		return nil // which can't be
	}
	*c.to = &Copy{
		ID: row.ID, Folder: string(folder), Name: row.Name, Size: row.Size, Info: row.Info, Sound: row.Sound, PictureKept: row.Kept != 0,
		Made: unix(row.Made), Played: unix(row.Played),
	}
	return nil
}

func unix(seconds int64) time.Time {
	if seconds == 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0)
}

// PreparedState is how far a copy has got.
type PreparedState string

const (
	CopyWaiting PreparedState = "waiting" // to be made
	CopyReady   PreparedState = "ready"
	CopyFailed  PreparedState = "failed"  // it isn't tried again by itself
	CopyDeleted PreparedState = "deleted" // nor is this
)

// Wanted is why there should be a copy. A higher one goes first.
type Wanted int

const (
	ByLibrary Wanted = iota // it prepares everything
	ByPlaying               // someone played the film, and it had to be converted
	ByAsking                // someone asked for it
)

// Prepared is what's known about the copy of a file, which needn't be there.
type Prepared struct {
	ID        int64
	FileID    int64 // 0 if the file has been forgotten
	ItemID    int64 // or 0
	LibraryID int64 // or 0
	Title     string
	State     PreparedState
	Wanted    Wanted
	Attempts  int
	Error     string
	// Folder, Name, Size, Made and Played are those of a copy that's ready.
	Folder, Name string
	Size         int64
	Made, Played time.Time
}

const preparedColumns = `p.id, coalesce(p.file_id, 0), coalesce(i.id, 0), coalesce(i.library_id, 0), coalesce(i.title, ''), p.state, p.wanted, p.attempts, p.error,
	p.folder, p.name, p.size, p.made_at, p.played_at
	FROM prepared p LEFT JOIN files f ON f.id = p.file_id LEFT JOIN items i ON i.id = f.item_id`

func scanPrepared(rows *sql.Rows, p *Prepared) error {
	var made, played int64
	err := rows.Scan(&p.ID, &p.FileID, &p.ItemID, &p.LibraryID, &p.Title, &p.State, &p.Wanted, &p.Attempts, &p.Error,
		&p.Folder, &p.Name, &p.Size, &made, &played)
	p.Made, p.Played = unix(made), unix(played)
	return err
}

// Prepared returns what's known about the copy of a file. It fails with
// ErrNotFound if that's nothing, or about what the file used to be.
func (s *Store) Prepared(ctx context.Context, fileID int64) (Prepared, error) {
	return one(query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+` WHERE p.file_id = ? AND p.fingerprint = f.fingerprint`, fileID))
}

// PreparedOf is Prepared for an item, whose file may be missing.
func (s *Store) PreparedOf(ctx context.Context, itemID int64) (Prepared, error) {
	return one(query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+` WHERE i.id = ? AND p.fingerprint = f.fingerprint
		ORDER BY f.missing_since IS NOT NULL, f.id LIMIT 1`, itemID))
}

// PreparedIn returns a page of the copies in one state, and how many there are.
// Those that are waiting come in the order in which they'll be made, and the
// others with the newest first.
func (s *Store) PreparedIn(ctx context.Context, state PreparedState, p Page) (list []Prepared, total int, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM prepared WHERE state = ?`, state).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := `p.made_at DESC, p.asked_at DESC, p.id DESC`
	if state == CopyWaiting {
		order = inTurn
	}
	limit, offset := p.args()
	list, err = query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+` WHERE p.state = ? ORDER BY `+order+` LIMIT ? OFFSET ?`, state, limit, offset)
	return list, total, err
}

// inTurn puts one that didn't work before after all that are new.
const inTurn = `p.attempts, p.wanted DESC, p.asked_at, p.id`

// WaitingCopies returns the copies that could be made now, in the order in which
// to make them: those of files that are there and can be read.
func (s *Store) WaitingCopies(ctx context.Context) ([]Prepared, error) {
	return query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+`
		WHERE p.state = 'waiting' AND f.missing_since IS NULL AND f.error = '' AND p.fingerprint = f.fingerprint AND i.id IS NOT NULL ORDER BY `+inTurn)
}

// LeastPlayed returns the copies in a folder, with those that nobody has played
// for the longest first. One that was never played counts from when it was made.
func (s *Store) LeastPlayed(ctx context.Context, folder string) ([]Prepared, error) {
	return query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+` WHERE p.state = 'ready' AND p.folder = ? ORDER BY max(p.played_at, p.made_at), p.id`, folder)
}

// SpareCopies returns the copies that are of no more use: their file has been
// forgotten, or has other content now, or they're in another folder than where
// copies are kept now.
func (s *Store) SpareCopies(ctx context.Context, folder string) ([]Prepared, error) {
	return query(ctx, s.db, scanPrepared, `SELECT `+preparedColumns+`
		WHERE f.id IS NULL OR p.fingerprint != f.fingerprint OR (p.state = 'ready' AND p.folder != ?) ORDER BY p.id`, folder)
}

// CopySize returns how much room the copies take up, and how many there are.
func (s *Store) CopySize(ctx context.Context) (size int64, count int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(sum(size), 0), count(*) FROM prepared WHERE state = 'ready'`).Scan(&size, &count)
	return size, count, err
}

// HasCopies reports whether any copy should be in a folder.
func (s *Store) HasCopies(ctx context.Context, folder string) (has bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM prepared WHERE state = 'ready' AND folder = ?)`, folder).Scan(&has)
	return has, err
}

// WantCopy records that a file should have a copy, and reports whether that's
// news. One that failed or was deleted is only tried again if someone asks for
// it, or if it was deleted and someone plays the film.
func (s *Store) WantCopy(ctx context.Context, fileID int64, why Wanted, now time.Time) (news bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		// What's there about other content is no longer true. If there's still a
		// copy, that has to go first; see SpareCopies.
		if _, err := tx.ExecContext(ctx, `DELETE FROM prepared WHERE file_id = ?1 AND state != 'ready'
			AND fingerprint != (SELECT fingerprint FROM files WHERE id = ?1)`, fileID); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO prepared (file_id, fingerprint, state, wanted, asked_at)
			SELECT id, fingerprint, 'waiting', ?2, ?3 FROM files WHERE id = ?1
			ON CONFLICT (file_id) DO UPDATE SET state = 'waiting', wanted = excluded.wanted, asked_at = excluded.asked_at, attempts = 0, error = ''
			WHERE (state = 'waiting' AND wanted < excluded.wanted) OR (state = 'failed' AND excluded.wanted = 2) OR (state = 'deleted' AND excluded.wanted >= 1)`,
			fileID, why, now.Unix())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		news = n > 0
		return err
	})
	return news, err
}

// Candidate is a film that nobody has thought about yet.
type Candidate struct {
	FileID int64
	Path   string
	Info   *media.Info
}

// CopyCandidates returns the films in libraries that prepare everything about
// whose copy nothing is known.
func (s *Store) CopyCandidates(ctx context.Context) ([]Candidate, error) {
	return query(ctx, s.db, func(rows *sql.Rows, c *Candidate) error {
		var info string
		if err := rows.Scan(&c.FileID, &c.Path, &info); err != nil {
			return err
		}
		return json.Unmarshal([]byte(info), &c.Info)
	}, `SELECT f.id, f.path, f.info FROM files f JOIN items i ON i.id = f.item_id JOIN libraries l ON l.id = f.library_id
		WHERE l.prepare = 'all' AND i.kind = 'video' AND f.missing_since IS NULL AND f.error = '' AND f.info IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM prepared p WHERE p.file_id = f.id) ORDER BY i.sort_title, f.id`)
}

// DropUnwanted forgets the copies that are waiting only because of a setting
// that has changed since.
func (s *Store) DropUnwanted(ctx context.Context) (dropped bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM prepared WHERE state = 'waiting' AND EXISTS (
			SELECT 1 FROM files f JOIN libraries l ON l.id = f.library_id
			WHERE f.id = prepared.file_id AND ((prepared.wanted = 0 AND l.prepare != 'all') OR (prepared.wanted = 1 AND l.prepare = 'off')))`)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		dropped = n > 0
		return err
	})
	return dropped, err
}

// TryingCopy records that a copy is about to be made. If it's still under way
// when the server starts again, that counts as an attempt that failed.
func (s *Store) TryingCopy(ctx context.Context, id int64) error {
	return s.writeDurably(ctx, func(tx *sql.Tx) error {
		return found(tx.ExecContext(ctx, `UPDATE prepared SET attempts = attempts + 1 WHERE id = ? AND state = 'waiting'`, id))
	})
}

// PutOffCopy takes back TryingCopy, as nothing was wrong with the film.
func (s *Store) PutOffCopy(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE prepared SET attempts = max(0, attempts - 1) WHERE id = ? AND state = 'waiting'`, id)
		return err
	})
}

// CopyIsReady records a copy that has been made, and is on the disk. It fails
// with ErrNotFound if it's no longer wanted, or the file has changed.
func (s *Store) CopyIsReady(ctx context.Context, id int64, fingerprint string, c Copy) error {
	info, err := json.Marshal(c.Info)
	if err != nil {
		return err
	}
	return s.writeDurably(ctx, func(tx *sql.Tx) error {
		if err := found(tx.ExecContext(ctx, `UPDATE prepared SET state = 'ready', attempts = 0, error = '',
			folder = ?, name = ?, size = ?, info = ?, sound = ?, picture_kept = ?, made_at = ?
			WHERE id = ? AND state = 'waiting' AND fingerprint = ? AND fingerprint = (SELECT fingerprint FROM files WHERE id = prepared.file_id)`,
			c.Folder, c.Name, c.Size, string(info), c.Sound, c.PictureKept, c.Made.Unix(), id, fingerprint)); err != nil {
			return err
		}
		return copyChanged(ctx, tx, id)
	})
}

// CopyCantBeMade records why a copy can't be made.
func (s *Store) CopyCantBeMade(ctx context.Context, id int64, why string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE prepared SET state = 'failed', error = ? WHERE id = ? AND state = 'waiting'`, why, id)
		return err
	})
}

// CopyWasPlayed records when a copy was last played.
func (s *Store) CopyWasPlayed(ctx context.Context, id int64, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE prepared SET played_at = ? WHERE id = ? AND state = 'ready'`, now.Unix(), id)
		return err
	})
}

// ForgetCopy forgets all about a copy. If there was one, its file must have
// been deleted first.
func (s *Store) ForgetCopy(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := copyChanged(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM prepared WHERE id = ?`, id)
		return err
	})
}

// CopyNotWanted records that someone doesn't want a copy. If there was one, its
// file must have been deleted first.
func (s *Store) CopyNotWanted(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := copyChanged(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, notWantedCopy, id)
		return err
	})
}

const (
	notWanted = `UPDATE prepared SET state = 'deleted', wanted = 0, attempts = 0, error = '',
		folder = '', name = '', size = 0, info = NULL, made_at = 0, played_at = 0`
	notWantedCopy    = notWanted + ` WHERE id = ?`
	notWantedUnready = notWanted + ` WHERE id = ? AND state != 'ready'`
	notWantedWaiting = notWanted + ` WHERE state = 'waiting'`
)

// CancelCopy is CopyNotWanted for one that isn't ready. It reports whether that
// was so.
func (s *Store) CancelCopy(ctx context.Context, id int64) (cancelled bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, notWantedUnready, id) // NOSONAR: only constants are put together, and values are bound
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		cancelled = n > 0
		return err
	})
	return cancelled, err
}

// CancelCopies is CopyNotWanted for all that are waiting.
func (s *Store) CancelCopies(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, notWantedWaiting) // NOSONAR: only constants are put together, and values are bound
		return err
	})
}

// copyChanged tells devices to look again if a film that they can see has a
// copy that's ready.
func copyChanged(ctx context.Context, tx *sql.Tx, id int64) error {
	var library sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT f.library_id FROM prepared p JOIN files f ON f.id = p.file_id
		WHERE p.id = ? AND p.state = 'ready' AND f.missing_since IS NULL`, id).Scan(&library)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return sharedChanged(ctx, tx, library.Int64)
}

// found turns the result of a change to nothing into ErrNotFound.
func found(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrNotFound
}

// SetPrepare chooses which films of a library get a copy by themselves. Choosing
// all of them includes those whose copies were deleted before.
func (s *Store) SetPrepare(ctx context.Context, libraryID int64, mode PrepareMode) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if mode == PrepareAll {
			if _, err := tx.ExecContext(ctx, `DELETE FROM prepared WHERE state = 'deleted' AND file_id IN (
				SELECT f.id FROM files f JOIN libraries l ON l.id = f.library_id WHERE l.id = ? AND l.prepare != 'all')`, libraryID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE libraries SET prepare = ? WHERE id = ?`, mode, libraryID)
		return err
	})
}

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// What's here is for posters and album covers from the internet. The online
// package asks for them. The pictures are files named after their hashes.

// OnlineKind is what a picture is wanted of.
type OnlineKind string

const (
	OnlineAlbum  OnlineKind = "album"
	OnlineSeries OnlineKind = "series"
	OnlineFilm   OnlineKind = "film"
)

// OnlineState is what came of asking for a picture.
type OnlineState string

const (
	OnlineWaiting OnlineState = "waiting" // to be asked
	OnlineFound   OnlineState = "found"
	OnlineNone    OnlineState = "none"    // there's none
	OnlineUnsure  OnlineState = "unsure"  // there's something like it, or more than one
	OnlineRefused OnlineState = "refused" // a user said that it's wrong
	OnlineFailed  OnlineState = "failed"  // the answer was no good
)

// OnlineQuestion is something to ask, and what came of it.
type OnlineQuestion struct {
	ID       int64
	Kind     OnlineKind
	Key      string // the same for spellings that make no difference
	Artist   string // of an album
	Title    string
	Year     int // or 0
	State    OnlineState
	Hash     string // of the picture, or ""
	Error    string
	Attempts int
	Asked    time.Time // when it was last answered, or zero
}

const onlineColumns = `q.id, q.kind, q.key, q.artist, q.title, q.year, q.state, q.hash, q.error, q.attempts, q.asked_at`

func scanOnline(rows *sql.Rows, q *OnlineQuestion) error {
	var asked int64
	err := rows.Scan(&q.ID, &q.Kind, &q.Key, &q.Artist, &q.Title, &q.Year, &q.State, &q.Hash, &q.Error, &q.Attempts, &asked)
	q.Asked = unix(asked)
	return err
}

// SetOnlinePictures says whether pictures for a library may come from the
// internet. If not, those that did are no longer shown from now on.
func (s *Store) SetOnlinePictures(ctx context.Context, libraryID int64, on bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE libraries SET online_pictures = ? WHERE id = ?`, on, libraryID); err != nil || on {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM online_links WHERE library_id = ?`, libraryID); err != nil {
			return err
		}
		if err := dropQuestions(ctx, tx); err != nil {
			return err
		}
		return sharedChanged(ctx, tx, libraryID)
	})
}

const unlinked = `state != 'refused' AND id NOT IN (SELECT question_id FROM online_links)`

// dropQuestions forgets the questions that are about nothing any more, apart
// from what a user refused, which is still wrong if the same thing comes back.
func dropQuestions(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM online_questions WHERE `+unlinked) // NOSONAR: only constants are put together, and values are bound
	return err
}

// OnlineSubject is something that could have a picture from the internet: a film,
// or the container of an album or a series.
type OnlineSubject struct {
	Kind          OnlineKind
	ItemID        int64 // of a film, or 0
	ContainerID   int64 // of anything else, or 0
	LibraryID     int64
	Artist, Title string
	Year          int    // of a film, or of the oldest song on an album, or 0
	HasOwn        bool   // a user chose a picture, or there's one beside or in the file
	Question      string // the key of the question that it has now, or ""
}

// ownPicture tests an item called i for a picture that comes before one from the
// internet. It looks at the file that's played, or else one that's missing.
const ownPicture = `(EXISTS (SELECT 1 FROM item_pictures p WHERE p.item_id = i.id) OR EXISTS (
	SELECT 1 FROM files f WHERE f.id = (SELECT id FROM files WHERE item_id = i.id ORDER BY missing_since IS NOT NULL, error != '', id LIMIT 1)
		AND (f.sidecar != '' OR instr(f.info, '"cover":true') > 0)))`

// questionOf finds the key of the question that a link leads to.
const questionOf = `coalesce((SELECT q.key FROM online_links k JOIN online_questions q ON q.id = k.question_id WHERE `

// OnlineSubjects returns everything in the libraries that may have pictures from
// the internet, whether or not its files are there now. A container goes by the
// first few things in it, as Representatives does.
func (s *Store) OnlineSubjects(ctx context.Context) ([]OnlineSubject, error) {
	var all []OnlineSubject
	for _, q := range []struct {
		kind OnlineKind
		stmt string
	}{
		{OnlineFilm, `SELECT i.id, 0, i.library_id, '', i.title, i.year, ` + ownPicture + `, ` + questionOf + `k.item_id = i.id), '')
			FROM items i JOIN libraries l ON l.id = i.library_id
			WHERE l.online_pictures = 1 AND l.kind = 'videos' AND i.kind = 'video' AND i.series = '' ORDER BY i.sort_title, i.id`},
		{OnlineSeries, `WITH parts AS (
			SELECT c.id AS container_id, c.library_id, c.title, i.id,
				row_number() OVER (PARTITION BY c.id ORDER BY i.id NOT IN (SELECT id FROM visible_items), ci.position, i.sort_title, i.id) AS place
			FROM containers c JOIN libraries l ON l.id = c.library_id AND l.online_pictures = 1 AND l.kind = 'videos'
			JOIN containers season ON season.parent_id = c.id JOIN container_items ci ON ci.container_id = season.id
			JOIN items i ON i.id = ci.item_id WHERE c.kind = 'series')
			SELECT 0, container_id, library_id, '', title, 0,
				max(CASE WHEN place <= 4 THEN ` + ownPicture + ` ELSE 0 END), ` + questionOf + `k.container_id = i.container_id), '')
			FROM parts i GROUP BY container_id ORDER BY casefold(title), container_id`},
		{OnlineAlbum, `WITH parts AS (
			SELECT c.id AS container_id, c.library_id, artist.title AS artist, c.title, i.id, i.year,
				row_number() OVER (PARTITION BY c.id ORDER BY i.id NOT IN (SELECT id FROM visible_items), ci.position, i.sort_title, i.id) AS place
			FROM containers c JOIN libraries l ON l.id = c.library_id AND l.online_pictures = 1 AND l.kind = 'music'
			JOIN containers artist ON artist.id = c.parent_id JOIN container_items ci ON ci.container_id = c.id
			JOIN items i ON i.id = ci.item_id WHERE c.kind = 'album')
			SELECT 0, container_id, library_id, artist, title, coalesce(min(nullif(year, 0)), 0),
				max(CASE WHEN place <= 4 THEN ` + ownPicture + ` ELSE 0 END), ` + questionOf + `k.container_id = i.container_id), '')
			FROM parts i GROUP BY container_id ORDER BY casefold(artist), casefold(title), container_id`},
	} {
		some, err := query(ctx, s.db, func(rows *sql.Rows, o *OnlineSubject) error {
			o.Kind = q.kind
			return rows.Scan(&o.ItemID, &o.ContainerID, &o.LibraryID, &o.Artist, &o.Title, &o.Year, &o.HasOwn, &o.Question)
		}, q.stmt)
		if err != nil {
			return nil, err
		}
		all = append(all, some...)
	}
	return all, nil
}

// OnlineLink says which question is about a subject. With no Key, there's none.
type OnlineLink struct {
	Subject OnlineSubject
	Key     string
}

// LinkOnline saves which questions are about which things, and makes those that
// are new. Something whose library may no longer have such pictures gets none.
func (s *Store) LinkOnline(ctx context.Context, links []OnlineLink) error {
	const atOnce = 500 // so that others can write in between
	for some := range slices.Chunk(links, atOnce) {
		err := s.write(ctx, func(tx *sql.Tx) error {
			var lost []int64 // libraries where something had a picture that it no longer has
			for _, l := range some {
				var hadPicture bool
				err := tx.QueryRowContext(ctx, `DELETE FROM online_links WHERE item_id = nullif(?1, 0) OR container_id = nullif(?2, 0)
					RETURNING EXISTS (SELECT 1 FROM online_questions q WHERE q.id = question_id AND q.hash != '')`, l.Subject.ItemID, l.Subject.ContainerID).Scan(&hadPicture)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if hadPicture {
					lost = append(lost, l.Subject.LibraryID)
				}
				if l.Key == "" {
					continue
				}
				gained, err := link(ctx, tx, l)
				if err != nil {
					return err
				}
				if gained {
					lost = append(lost, l.Subject.LibraryID)
				}
			}
			slices.Sort(lost)
			for _, id := range slices.Compact(lost) {
				if err := sharedChanged(ctx, tx, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// TidyOnline forgets the questions that are about nothing any more.
func (s *Store) TidyOnline(ctx context.Context) error {
	var left bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM online_questions WHERE `+unlinked+`)`).Scan(&left) // NOSONAR: only constants are put together, and values are bound
	if err != nil || !left {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error { return dropQuestions(ctx, tx) })
}

// link reports whether the question already has a picture.
func link(ctx context.Context, tx *sql.Tx, l OnlineLink) (picture bool, err error) {
	o := l.Subject
	if _, err := tx.ExecContext(ctx, `INSERT INTO online_questions (kind, key, artist, title, year) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		o.Kind, l.Key, o.Artist, o.Title, o.Year); err != nil {
		return false, err
	}
	// The thing may have gone meanwhile.
	_, err = tx.ExecContext(ctx, `INSERT INTO online_links (item_id, container_id, library_id, question_id)
		SELECT nullif(?1, 0), nullif(?2, 0), l.id, q.id FROM libraries l JOIN online_questions q ON q.kind = ?4 AND q.key = ?5
		WHERE l.id = ?3 AND l.online_pictures = 1
			AND (EXISTS (SELECT 1 FROM items WHERE id = ?1) OR EXISTS (SELECT 1 FROM containers WHERE id = ?2))`,
		o.ItemID, o.ContainerID, o.LibraryID, o.Kind, l.Key)
	if err != nil {
		return false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT hash != '' FROM online_questions WHERE kind = ? AND key = ?`, o.Kind, l.Key).Scan(&picture)
	return picture, err
}

// isVisible tests whether a question called q is about something that can be
// played now.
const isVisible = `EXISTS (SELECT 1 FROM online_links k WHERE k.question_id = q.id AND (
	EXISTS (SELECT 1 FROM visible_items v WHERE v.id = k.item_id) OR EXISTS (
		SELECT 1 FROM container_items ci JOIN visible_items v ON v.id = ci.item_id
		WHERE ci.container_id IN (SELECT k.container_id UNION ALL SELECT c.id FROM containers c WHERE c.parent_id = k.container_id))))`

// NextOnline returns the next question of a kind to ask, or ErrNotFound. Those
// without a picture come first.
func (s *Store) NextOnline(ctx context.Context, kind OnlineKind, now time.Time) (OnlineQuestion, error) {
	return one(query(ctx, s.db, scanOnline, `SELECT `+onlineColumns+` FROM online_questions q
		WHERE q.kind = ? AND q.again_at <= ? AND q.state != 'refused' AND `+isVisible+`
		ORDER BY q.hash != '', q.again_at, q.id LIMIT 1`, kind, now.Unix()))
}

// OnlineDue returns when the next question after now is to be asked, or a zero
// time if there's none.
func (s *Store) OnlineDue(ctx context.Context, now time.Time) (time.Time, error) {
	var at sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT min(again_at) FROM online_questions WHERE again_at > ? AND state != 'refused'`, now.Unix()).Scan(&at)
	return unix(at.Int64), err
}

// OnlineWanted reports whether a question is still to be asked: nobody has
// refused the answer, and it's about something.
func (s *Store) OnlineWanted(ctx context.Context, id int64) (wanted bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM online_questions q JOIN online_links k ON k.question_id = q.id
		WHERE q.id = ? AND q.state != 'refused')`, id).Scan(&wanted)
	return wanted, err
}

// OnlineAnswer is what came of asking.
type OnlineAnswer struct {
	State OnlineState
	Hash  string // of the picture, if it was found
	Error string
	Again time.Time // when to ask again, or zero for never
}

// never is when to ask about what needn't be asked again.
const never = 1 << 40

// AnswerOnline saves an answer. It reports whether anyone still wants it.
func (s *Store) AnswerOnline(ctx context.Context, id int64, a OnlineAnswer, now time.Time) (wanted bool, err error) {
	again := int64(never)
	if !a.Again.IsZero() {
		again = a.Again.Unix()
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var before string
		err := tx.QueryRowContext(ctx, `SELECT q.hash FROM online_questions q WHERE q.id = ? AND q.state != 'refused'
			AND EXISTS (SELECT 1 FROM online_links k WHERE k.question_id = q.id)`, id).Scan(&before)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		wanted = true
		if _, err := tx.ExecContext(ctx, `UPDATE online_questions SET state = ?, hash = ?, error = ?, attempts = 0, asked_at = ?, again_at = ? WHERE id = ?`,
			a.State, a.Hash, a.Error, now.Unix(), again, id); err != nil {
			return err
		}
		if a.Hash == before {
			return nil
		}
		return onlineChanged(ctx, tx, id)
	})
	return wanted, err
}

// PutOffOnline records that asking came to nothing. What's known stays as it is,
// unless why says that something is wrong with the answer itself.
func (s *Store) PutOffOnline(ctx context.Context, id int64, why string, until time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE online_questions SET attempts = attempts + 1, again_at = ?2, error = ?3,
			state = CASE WHEN ?3 != '' AND hash = '' THEN 'failed' ELSE state END WHERE id = ?1 AND state != 'refused'`, id, until.Unix(), why)
		return err
	})
}

// onlineChanged tells devices to look again if they can see something that a
// question is about.
func onlineChanged(ctx context.Context, tx *sql.Tx, id int64) error {
	libraries, err := query(ctx, tx, scanID, `SELECT DISTINCT library_id FROM online_links WHERE question_id = ?`, id)
	if err != nil {
		return err
	}
	for _, library := range libraries {
		if err := sharedChanged(ctx, tx, library); err != nil {
			return err
		}
	}
	return nil
}

func scanID(rows *sql.Rows, id *int64) error { return rows.Scan(id) }

// OnlineHashes returns the hashes of all pictures that should be there.
func (s *Store) OnlineHashes(ctx context.Context) (map[string]bool, error) {
	list, err := query(ctx, s.db, func(rows *sql.Rows, hash *string) error { return rows.Scan(hash) }, `SELECT DISTINCT hash FROM online_questions WHERE hash != ''`)
	all := make(map[string]bool, len(list))
	for _, hash := range list {
		all[hash] = true
	}
	return all, err
}

const (
	askAnew    = `UPDATE online_questions SET state = 'waiting', hash = '', error = '', attempts = 0, asked_at = 0, again_at = 0 WHERE id = ?`
	askedLong  = `SELECT id FROM online_questions WHERE kind = ?1 AND asked_at > 0 AND state != 'refused' AND asked_at NOT BETWEEN ?2 AND ?3`
	havingHash = `SELECT id FROM online_questions WHERE hash IN (SELECT value FROM json_each(?))`
)

// ForgetOnline forgets the answers to questions of a kind that didn't come
// between two moments, so that they're asked anew. It reports whether there were
// any.
func (s *Store) ForgetOnline(ctx context.Context, kind OnlineKind, from, to time.Time) (bool, error) {
	return s.askAnew(ctx, askedLong, kind, from.Unix(), to.Unix())
}

// LostOnline is ForgetOnline for pictures whose files have gone.
func (s *Store) LostOnline(ctx context.Context, hashes []string) error {
	list, err := json.Marshal(hashes)
	if err == nil {
		_, err = s.askAnew(ctx, havingHash, string(list))
	}
	return err
}

// askAnew forgets the answers to the questions that a statement finds, which has
// to be a constant.
func (s *Store) askAnew(ctx context.Context, which string, args ...any) (any bool, err error) {
	// It's nearly always for nothing, so don't make anyone wait for that.
	if ids, err := query(ctx, s.db, scanID, which, args...); err != nil || len(ids) == 0 {
		return false, err
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		ids, err := query(ctx, tx, scanID, which, args...)
		if err != nil {
			return err
		}
		any = len(ids) > 0
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, askAnew, id); err != nil {
				return err
			}
			if err := onlineChanged(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return any, err
}

// AskAgain has everything in a library asked again soon that came to nothing,
// apart from what a user refused.
func (s *Store) AskAgain(ctx context.Context, libraryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE online_questions SET state = 'waiting', error = '', attempts = 0, again_at = 0
			WHERE hash = '' AND state != 'refused' AND id IN (SELECT question_id FROM online_links WHERE library_id = ?)`, libraryID)
		return err
	})
}

// OnlineQuestionOf returns the question about an item or a container, whichever
// isn't 0. For a song, that's the one about its album. It's ErrNotFound if there
// is none.
func (s *Store) OnlineQuestionOf(ctx context.Context, itemID, containerID int64) (OnlineQuestion, error) {
	return one(query(ctx, s.db, scanOnline, `SELECT `+onlineColumns+` FROM online_links k JOIN online_questions q ON q.id = k.question_id
		WHERE k.item_id = ?1 OR k.container_id = ?2 OR k.container_id IN (
			SELECT c.id FROM container_items ci JOIN containers c ON c.id = ci.container_id AND c.kind = 'album' WHERE ci.item_id = ?1) LIMIT 1`, itemID, containerID))
}

// RefuseOnline records that the picture that a question led to is wrong. It
// isn't shown any more, and the question isn't asked again by itself.
func (s *Store) RefuseOnline(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := found(tx.ExecContext(ctx, `UPDATE online_questions SET state = 'refused', hash = '', error = '', attempts = 0 WHERE id = ?`, id)); err != nil {
			return err
		}
		return onlineChanged(ctx, tx, id)
	})
}

// AskOnline has a question asked again soon, even if a user refused the answer.
// A picture that's there stays until then.
func (s *Store) AskOnline(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return found(tx.ExecContext(ctx, `UPDATE online_questions SET state = CASE WHEN hash = '' THEN 'waiting' ELSE state END,
			error = '', attempts = 0, again_at = 0 WHERE id = ?`, id))
	})
}

// OnlineCount is how many things of one kind in a library have come to one state.
type OnlineCount struct {
	LibraryID int64
	Kind      OnlineKind
	State     OnlineState
	Count     int
}

// OnlineCounts counts what has come of asking, in every library.
func (s *Store) OnlineCounts(ctx context.Context) ([]OnlineCount, error) {
	return query(ctx, s.db, func(rows *sql.Rows, c *OnlineCount) error {
		return rows.Scan(&c.LibraryID, &c.Kind, &c.State, &c.Count)
	},
		`SELECT k.library_id, q.kind, q.state, count(*) FROM online_links k JOIN online_questions q ON q.id = k.question_id
		GROUP BY k.library_id, q.kind, q.state ORDER BY k.library_id, q.kind, q.state`)
}

// Poster returns the hash of the poster from the internet for the container of a
// series, or of a season, which shows that of its series. inside is what
// Representatives returned. If any of those has a picture of its own, or there's
// no poster, it returns "".
func (s *Store) Poster(ctx context.Context, containerID int64, inside []int64) (string, error) {
	return poster(ctx, s.db, containerID, inside)
}

// Poster is like that of Store. As inside only has what's shared, there's none
// for anything that isn't.
func (s Shared) Poster(ctx context.Context, containerID int64, inside []int64) (string, error) {
	if _, err := s.libraryOf(ctx, containerID); err != nil {
		return "", err
	}
	return poster(ctx, s.from, containerID, inside)
}

func poster(ctx context.Context, db querier, containerID int64, inside []int64) (string, error) {
	if len(inside) == 0 {
		return "", nil
	}
	list, err := json.Marshal(inside)
	if err != nil {
		return "", err
	}
	hash, err := one(query(ctx, db, func(rows *sql.Rows, hash *string) error { return rows.Scan(hash) }, `
		SELECT q.hash FROM containers c JOIN online_links k ON k.container_id = CASE c.kind WHEN 'season' THEN c.parent_id ELSE c.id END
		JOIN online_questions q ON q.id = k.question_id
		WHERE c.id = ? AND c.kind IN ('series', 'season') AND q.hash != ''
			AND NOT EXISTS (SELECT 1 FROM items i WHERE i.id IN (SELECT value FROM json_each(?)) AND `+ownPicture+`)`, containerID, string(list)))
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return hash, err
}

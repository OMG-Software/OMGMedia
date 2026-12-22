package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxEntries is how much a playlist can hold.
const MaxEntries = 10_000

// ErrFull means that a playlist can't hold any more.
var ErrFull = errors.New("the playlist is full")

// Playlist is a list of items that a user made. It belongs to them, and nobody
// else can change it.
type Playlist struct {
	ID      int64
	OwnerID int64
	Owner   string // the name
	Name    string
	// Shared lets every user play it, and devices on the network see what's in
	// it that's in a shared library.
	Shared bool
	Items  int // that can be played now

	Created, Changed time.Time
}

const playlistColumns = `p.id, p.user_id, u.name, p.name, p.shared,
	(SELECT count(*) FROM playlist_items e JOIN visible_items i ON i.id = e.item_id WHERE e.playlist_id = p.id), p.created_at, p.changed_at
	FROM playlists p JOIN users u ON u.id = p.user_id`

func scanPlaylist(rows *sql.Rows, p *Playlist) error {
	var created, changed int64
	err := rows.Scan(&p.ID, &p.OwnerID, &p.Owner, &p.Name, &p.Shared, &p.Items, &created, &changed)
	p.Created, p.Changed = time.Unix(created, 0), time.Unix(changed, 0)
	return err
}

// PlaylistName tidies up a name that someone chose for a playlist. It returns
// false if it can't be used.
func PlaylistName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, n > 0 && n <= 100
}

// Playlists returns the playlists that a user can play: their own, and then
// those that others share.
func (s *Store) Playlists(ctx context.Context, userID int64) ([]Playlist, error) {
	return query(ctx, s.db, scanPlaylist, `SELECT `+playlistColumns+` WHERE p.user_id = ?1 OR p.shared = 1
		ORDER BY p.user_id != ?1, casefold(p.name), p.id`, userID)
}

// Playlist returns one playlist, if the user can play it.
func (s *Store) Playlist(ctx context.Context, userID, id int64) (Playlist, error) {
	return one(query(ctx, s.db, scanPlaylist, `SELECT `+playlistColumns+` WHERE p.id = ? AND (p.user_id = ? OR p.shared = 1)`, id, userID))
}

// AddPlaylist makes an empty playlist and returns its ID.
func (s *Store) AddPlaylist(ctx context.Context, userID int64, name string) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		return addPlaylist(ctx, tx, userID, name, &id)
	})
	return id, err
}

func addPlaylist(ctx context.Context, tx *sql.Tx, userID int64, name string, id *int64) error {
	return tx.QueryRowContext(ctx, `INSERT INTO playlists (user_id, name, created_at, changed_at) VALUES (?1, ?2, ?3, ?3) RETURNING id`,
		userID, name, time.Now().Unix()).Scan(id)
}

// UpdatePlaylist changes a playlist's name and sharing.
func (s *Store) UpdatePlaylist(ctx context.Context, p Playlist) error {
	return s.changePlaylist(ctx, p.ID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE playlists SET name = ?, shared = ? WHERE id = ?`, p.Name, p.Shared, p.ID)
		return err
	})
}

// DeletePlaylist deletes a playlist, but nothing that's in it.
func (s *Store) DeletePlaylist(ctx context.Context, id int64) error {
	return s.changePlaylist(ctx, id, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM playlists WHERE id = ?`, id)
		return err
	})
}

// changePlaylist makes a change, and tells devices if they can see the
// playlist either before or after.
func (s *Store) changePlaylist(ctx context.Context, id int64, change func(*sql.Tx) error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := errors.Join(playlistChanged(ctx, tx, onePlaylist, id), change(tx), playlistChanged(ctx, tx, onePlaylist, id)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE playlists SET changed_at = ? WHERE id = ?`, time.Now().Unix(), id)
		return err
	})
}

const (
	playlistNews = `UPDATE server_state SET value = (CAST(value AS INTEGER) + 1) % 4294967296
		WHERE key = 'system_update_id' AND EXISTS (SELECT 1 FROM shared_playlists WHERE `
	onePlaylist   = playlistNews + `id = ?)`
	usersPlaylist = playlistNews + `user_id = ?)`
)

// playlistChanged tells devices to look again if they can see the playlists that
// change is about, which is one of the constants above.
func playlistChanged(ctx context.Context, tx *sql.Tx, change string, id int64) error {
	_, err := tx.ExecContext(ctx, change, id)
	return err
}

// PlaylistItems returns a page of what can be played in a playlist. If seed
// isn't nil, it's in the random but fixed order that belongs to that seed.
func (s *Store) PlaylistItems(ctx context.Context, id int64, seed *int64, p Page) (l Listing, err error) {
	const (
		from  = ` FROM playlist_items e JOIN visible_items i ON i.id = e.item_id WHERE e.playlist_id = ?`
		count = `SELECT count(*)` + from
	)
	if err := s.db.QueryRowContext(ctx, count, id).Scan(&l.Total); err != nil { // NOSONAR: only constants are put together, and values are bound
		return l, err
	}
	args, order := []any{id}, `e.position, e.id`
	if seed != nil {
		args, order = append(args, *seed), `shuffle(?, e.id), e.id`
	}
	limit, offset := p.args()
	type row struct {
		entry int64
		item  Item
	}
	rows, err := query(ctx, s.db, func(rows *sql.Rows, r *row) error {
		var taken sql.NullString
		var ms int64
		if err := rows.Scan(append(r.item.dest(&taken, &ms), &r.entry)...); err != nil {
			return err
		}
		return r.item.finish(taken, ms)
	}, `SELECT `+itemColumns+`, e.id`+from+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	for _, r := range rows {
		l.Items, l.Entries = append(l.Items, r.item), append(l.Entries, r.entry)
	}
	return l, err
}

// AddToPlaylist puts items at the end of a playlist, all or none of them. It
// returns how many there were, leaving out any that no longer exist.
func (s *Store) AddToPlaylist(ctx context.Context, id int64, items []int64) (added int, err error) {
	err = s.changePlaylist(ctx, id, func(tx *sql.Tx) error {
		var count, last int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(position), 0) FROM playlist_items WHERE playlist_id = ?`, id).Scan(&count, &last); err != nil {
			return err
		}
		if count+int64(len(items)) > MaxEntries {
			return ErrFull
		}
		for i, item := range items {
			result, err := tx.ExecContext(ctx, `INSERT INTO playlist_items (playlist_id, item_id, position)
				SELECT ?, id, ? FROM items WHERE id = ?`, id, last+int64(i)+1, item)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			added += int(n)
		}
		return nil
	})
	return added, err
}

// RemoveFromPlaylist takes entries out. It's no error if one has gone already.
func (s *Store) RemoveFromPlaylist(ctx context.Context, id int64, entries []int64) error {
	return s.changePlaylist(ctx, id, func(tx *sql.Tx) error {
		for _, entry := range entries {
			if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE id = ? AND playlist_id = ?`, entry, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// MoveInPlaylist puts an entry just before another, or at the end if before is
// 0. Going by entries instead of numbers means that it's right even if someone
// else has just changed the list.
func (s *Store) MoveInPlaylist(ctx context.Context, id, entry, before int64) error {
	return s.changePlaylist(ctx, id, func(tx *sql.Tx) error {
		order, err := query(ctx, tx, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) },
			`SELECT id FROM playlist_items WHERE playlist_id = ? ORDER BY position, id`, id)
		if err != nil {
			return err
		}
		was := slices.Index(order, entry)
		if was < 0 || (before != 0 && !slices.Contains(order, before)) {
			return ErrNotFound
		}
		if entry == before {
			return nil
		}
		moved := slices.Delete(slices.Clone(order), was, was+1)
		to := len(moved)
		if before != 0 {
			to = slices.Index(moved, before)
		}
		moved = slices.Insert(moved, to, entry)
		update, err := tx.PrepareContext(ctx, `UPDATE playlist_items SET position = ? WHERE id = ?`)
		if err != nil {
			return err
		}
		defer update.Close()
		// The gaps go as well, so only entries in between need to change next
		// time.
		for i, e := range moved {
			if _, err := update.ExecContext(ctx, i+1, e); err != nil {
				return err
			}
		}
		return nil
	})
}

// SharedPlaylist is what devices may see of a playlist.
type SharedPlaylist struct {
	ID    int64
	Name  string
	Items int // that are shared, and can be played now
}

const sharedPlaylistColumns = `p.id, p.name, (SELECT count(*) FROM playlist_items e JOIN shared_items i ON i.id = e.item_id WHERE e.playlist_id = p.id)
	FROM shared_playlists p`

func scanSharedPlaylist(rows *sql.Rows, p *SharedPlaylist) error {
	return rows.Scan(&p.ID, &p.Name, &p.Items)
}

// Playlists returns the playlists that devices may see, by name. Those with
// nothing for them are left out.
func (s Shared) Playlists(ctx context.Context) ([]SharedPlaylist, error) {
	return query(ctx, s.from, scanSharedPlaylist, `SELECT `+sharedPlaylistColumns+` ORDER BY casefold(p.name), p.id`)
}

// Playlist returns one playlist, if devices may see it.
func (s Shared) Playlist(ctx context.Context, id int64) (SharedPlaylist, error) {
	return one(query(ctx, s.from, scanSharedPlaylist, `SELECT `+sharedPlaylistColumns+` WHERE p.id = ?`, id))
}

// PlaylistRepresentatives returns the first few items in a playlist that
// devices may see, to provide a picture for it.
func (s Shared) PlaylistRepresentatives(ctx context.Context, id int64) ([]int64, error) {
	return playlistRepresentatives(ctx, s.from, "shared_playlists", "shared_items", id)
}

// PlaylistRepresentatives returns the first few items that can be played in a
// playlist, to provide a picture for it.
func (s *Store) PlaylistRepresentatives(ctx context.Context, id int64) ([]int64, error) {
	return playlistRepresentatives(ctx, s.db, "playlists", "visible_items", id)
}

func playlistRepresentatives(ctx context.Context, db querier, lists, items string, id int64) ([]int64, error) {
	const enough = 4
	return query(ctx, db, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) }, `
		SELECT i.id FROM `+lists+` p JOIN playlist_items e ON e.playlist_id = p.id JOIN `+items+` i ON i.id = e.item_id
		WHERE p.id = ? ORDER BY e.position, e.id LIMIT ?`, id, enough)
}

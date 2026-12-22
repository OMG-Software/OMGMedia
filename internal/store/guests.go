package store

import (
	"context"
	"database/sql"
)

// GuestAccess reports whether people may see public libraries without a login.
func (s *Store) GuestAccess(ctx context.Context) (on bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_state WHERE key = 'guest_access' AND value = '1')`).Scan(&on)
	return on, err
}

// SetGuestAccess turns guest access on or off.
func (s *Store) SetGuestAccess(ctx context.Context, on bool) error {
	value := "0"
	if on {
		value = "1"
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO server_state (key, value) VALUES ('guest_access', ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, value)
		return err
	})
}

// SetPublic says whether guests may see a library. It's apart from
// UpdateLibrary, so that renaming a library can't also bring back an older
// answer to this.
func (s *Store) SetPublic(ctx context.Context, libraryID int64, public bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE libraries SET public = ? WHERE id = ?`, public, libraryID)
		return err
	})
}

// PublicLibrary reports whether guests may see a library.
func (s *Store) PublicLibrary(ctx context.Context, id int64) (bool, error) {
	return s.exists(ctx, `SELECT EXISTS (SELECT 1 FROM libraries WHERE id = ? AND public = 1)`, id)
}

// PublicContainer reports whether guests may see a container.
func (s *Store) PublicContainer(ctx context.Context, id int64) (bool, error) {
	return s.exists(ctx, `SELECT EXISTS (SELECT 1 FROM containers c JOIN libraries l ON l.id = c.library_id WHERE c.id = ? AND l.public = 1)`, id)
}

// PublicItem reports whether guests may see an item.
func (s *Store) PublicItem(ctx context.Context, id int64) (bool, error) {
	return s.exists(ctx, `SELECT EXISTS (SELECT 1 FROM items i JOIN libraries l ON l.id = i.library_id WHERE i.id = ? AND l.public = 1)`, id)
}

func (s *Store) exists(ctx context.Context, stmt string, id int64) (yes bool, err error) {
	err = s.db.QueryRowContext(ctx, stmt, id).Scan(&yes)
	return yes, err
}

// SearchPublic is Search for guests. It also returns how many there are in all.
func (s *Store) SearchPublic(ctx context.Context, text string, p Page) (items []Item, total int, err error) {
	match := matchExpression(text)
	if match == "" {
		return nil, 0, nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM items_fts JOIN visible_items i ON i.id = items_fts.rowid
		JOIN libraries l ON l.id = i.library_id WHERE items_fts MATCH ? AND l.public = 1`, match).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.args()
	items, err = query(ctx, s.db, scanItem, `SELECT `+itemColumns+`
		FROM items_fts JOIN visible_items i ON i.id = items_fts.rowid JOIN libraries l ON l.id = i.library_id
		WHERE items_fts MATCH ? AND l.public = 1
		ORDER BY bm25(items_fts, 10, 5, 3, 5), i.sort_title, i.id LIMIT ? OFFSET ?`, match, limit, offset)
	return items, total, err
}

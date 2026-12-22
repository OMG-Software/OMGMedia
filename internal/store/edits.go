package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

// Edits are what users have changed about an item: values by the name of the
// field. An empty value means that it's empty on purpose. What they mean is up
// to the library package.
type Edits map[string]string

// LibraryEdits returns the edits of every item in a library, by the item's ID.
func (s *Store) LibraryEdits(ctx context.Context, libraryID int64) (map[int64]Edits, error) {
	return edits(ctx, s.db, `item_id IN (SELECT id FROM items WHERE library_id = ?)`, libraryID)
}

// ItemEdits returns one item's edits, or nil if there are none.
func (s *Store) ItemEdits(ctx context.Context, itemID int64) (Edits, error) {
	all, err := edits(ctx, s.db, `item_id = ?`, itemID)
	return all[itemID], err
}

func edits(ctx context.Context, q querier, where string, arg any) (map[int64]Edits, error) {
	type row struct {
		item         int64
		field, value string
	}
	rows, err := query(ctx, q, func(rows *sql.Rows, r *row) error { return rows.Scan(&r.item, &r.field, &r.value) },
		`SELECT item_id, field, value FROM metadata_overrides WHERE `+where, arg)
	all := map[int64]Edits{}
	for _, r := range rows {
		if all[r.item] == nil {
			all[r.item] = Edits{}
		}
		all[r.item][r.field] = r.value
	}
	return all, err
}

// SaveEdits replaces an item's edits, along with the description that results
// from them.
func (s *Store) SaveEdits(ctx context.Context, item Item, e Edits, d *Description) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM metadata_overrides WHERE item_id = ?`, item.ID); err != nil {
			return err
		}
		for field, value := range e {
			if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_overrides (item_id, field, value) VALUES (?, ?, ?)`, item.ID, field, value); err != nil {
				return err
			}
		}
		if _, err := saveItem(ctx, tx, item.LibraryID, item.ID, d, time.Time{}); err != nil {
			return err
		}
		if err := prune(ctx, tx, item.LibraryID); err != nil {
			return err
		}
		return sharedChanged(ctx, tx, item.LibraryID)
	})
}

// SetPicture chooses a picture for an item, which must be a JPEG. If it's nil,
// the item goes back to the picture that was found.
func (s *Store) SetPicture(ctx context.Context, item Item, jpeg []byte) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_pictures WHERE item_id = ?`, item.ID); err != nil {
			return err
		}
		if jpeg != nil {
			sum := sha256.Sum256(jpeg)
			hash := hex.EncodeToString(sum[:16])
			if _, err := tx.ExecContext(ctx, `INSERT INTO pictures (hash, data) VALUES (?, ?) ON CONFLICT DO NOTHING`, hash, jpeg); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO item_pictures (item_id, hash) VALUES (?, ?)`, item.ID, hash); err != nil {
				return err
			}
		}
		if err := dropPictures(ctx, tx); err != nil {
			return err
		}
		return sharedChanged(ctx, tx, item.LibraryID)
	})
}

// dropPictures deletes the pictures that no item has any more.
func dropPictures(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM pictures WHERE hash NOT IN (SELECT hash FROM item_pictures)`)
	return err
}

// Picture returns a picture that a user chose, by its hash.
func (s *Store) Picture(ctx context.Context, hash string) ([]byte, error) {
	return picture(ctx, s.db, hash)
}

// Picture returns a picture that a user chose for an item that's shared, by
// its hash.
func (s Shared) Picture(ctx context.Context, hash string) ([]byte, error) {
	return one(query(ctx, s.db, scanBytes, `SELECT data FROM pictures WHERE hash = ? AND hash IN (
		SELECT p.hash FROM item_pictures p JOIN shared_items i ON i.id = p.item_id)`, hash))
}

func picture(ctx context.Context, q querier, hash string) ([]byte, error) {
	return one(query(ctx, q, scanBytes, `SELECT data FROM pictures WHERE hash = ?`, hash))
}

func scanBytes(rows *sql.Rows, b *[]byte) error { return rows.Scan(b) }

package store

import (
	"context"
	"database/sql"
	"time"
)

// Upload is a file that's being sent to us.
type Upload struct {
	ID        string
	LibraryID int64
	Folder    string // where it's going, relative to the library
	Name      string
	Size      int64 // when it's complete
	Received  int64 // how much is safely on the disk
	Checksum  uint32
	Modified  time.Time // the file's own date
	User      string    // the name of whoever started it
	Updated   time.Time // when something last arrived
}

const uploadColumns = `id, library_id, folder, name, size, received, checksum, modified_ms, user_name, updated_at`

func scanUpload(rows *sql.Rows, u *Upload) error {
	var modified, updated int64
	err := rows.Scan(&u.ID, &u.LibraryID, &u.Folder, &u.Name, &u.Size, &u.Received, &u.Checksum, &modified, &u.User, &updated)
	u.Modified, u.Updated = time.UnixMilli(modified), time.Unix(updated, 0)
	return err
}

// AddUpload records an upload before there's a file for it, so that there's
// never a file that nobody knows about.
func (s *Store) AddUpload(ctx context.Context, u Upload) error {
	return s.writeDurably(ctx, func(tx *sql.Tx) error {
		const add = `INSERT INTO uploads (` + uploadColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		_, err := tx.ExecContext(ctx, add, // NOSONAR: only constants are put together, and values are bound
			u.ID, u.LibraryID, u.Folder, u.Name, u.Size, u.Received, u.Checksum, u.Modified.UnixMilli(), u.User, u.Updated.Unix())
		return err
	})
}

// Uploads returns every upload, oldest first.
func (s *Store) Uploads(ctx context.Context) ([]Upload, error) {
	return query(ctx, s.db, scanUpload, `SELECT `+uploadColumns+` FROM uploads ORDER BY rowid`)
}

// Upload returns one upload.
func (s *Store) Upload(ctx context.Context, id string) (Upload, error) {
	return one(query(ctx, s.db, scanUpload, `SELECT `+uploadColumns+` FROM uploads WHERE id = ?`, id))
}

// SaveUpload records how much of an upload has arrived, and what it's called.
func (s *Store) SaveUpload(ctx context.Context, u Upload) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE uploads SET name = ?, received = ?, checksum = ?, updated_at = ? WHERE id = ?`,
			u.Name, u.Received, u.Checksum, u.Updated.Unix(), u.ID)
		return err
	})
}

// DeleteUpload forgets an upload.
func (s *Store) DeleteUpload(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM uploads WHERE id = ?`, id)
		return err
	})
}

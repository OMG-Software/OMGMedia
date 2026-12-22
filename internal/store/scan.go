package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// File is a file as the last scan left it.
type File struct {
	ID          int64
	LibraryID   int64
	ItemID      int64  // 0 if it was never readable
	Path        string // relative to the library, with / separators
	Size        int64
	ModTime     int64 // Unix nanoseconds
	Fingerprint string
	Sidecar     string           // relative path of an artwork file, or ""
	Picture     string           // the hash of the picture that a user chose instead, or ""
	Online      string           // the hash of the one from the internet, for when it has none of its own, or ""
	Subtitles   []media.Subtitle // in files of their own
	Error       string           // why it can't be played, or ""
	ScanVersion int
	Missing     bool
	Copy        *Copy // the one that was prepared of it, or nil
}

var fileColumns = `id, library_id, coalesce(item_id, 0), path, size, mtime_ns, fingerprint, sidecar, error,
	scan_version, missing_since IS NOT NULL, ` + subtitlesOf + `files.id),
	coalesce((SELECT p.hash FROM item_pictures p WHERE p.item_id = files.item_id), ''),
	coalesce((SELECT o.hash FROM item_online_pictures o WHERE o.item_id = files.item_id LIMIT 1), ''), ` + copyOf + `files.id` + endOfCopyOf(`files`)

// subtitlesOf starts an expression that finds the subtitles beside a file.
// Paths needn't be valid text, which JSON has to be.
const subtitlesOf = `(SELECT json_group_array(json_array(id, hex(path), size, mtime_ns, codec, language, title, is_default, forced, hearing_impaired)
	ORDER BY id) FROM subtitles WHERE file_id = `

// subtitleList reads what subtitlesOf finds.
type subtitleList struct{ to *[]media.Subtitle }

func (l subtitleList) Scan(value any) error {
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("subtitles are a %T", value)
	}
	if text == "[]" {
		*l.to = nil
		return nil
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		return err
	}
	list := make([]media.Subtitle, len(rows))
	for i, row := range rows {
		s := &list[i]
		var id int64
		var path string
		var isDefault, forced, impaired int
		dest := []any{&id, &path, &s.Size, &s.ModTime, &s.Codec, &s.Language, &s.Title, &isDefault, &forced, &impaired}
		if len(row) != len(dest) {
			return fmt.Errorf("subtitles have %d fields", len(row))
		}
		for n, d := range dest {
			if err := json.Unmarshal(row[n], d); err != nil {
				return err
			}
		}
		raw, err := hex.DecodeString(path)
		if err != nil {
			return err
		}
		s.ID, s.Path = "s"+strconv.FormatInt(id, 10), string(raw)
		s.Default, s.Forced, s.HearingImpaired = isDefault != 0, forced != 0, impaired != 0
	}
	*l.to = list
	return nil
}

func scanFile(rows *sql.Rows, f *File) error {
	return rows.Scan(&f.ID, &f.LibraryID, &f.ItemID, &f.Path, &f.Size, &f.ModTime, &f.Fingerprint, &f.Sidecar, &f.Error,
		&f.ScanVersion, &f.Missing, subtitleList{&f.Subtitles}, &f.Picture, &f.Online, copyInto{&f.Copy})
}

// Files returns every file known in a library, including missing ones, but not
// those in the trash. A scan mustn't take one of those for a file with the same
// content that turns up elsewhere.
func (s *Store) Files(ctx context.Context, libraryID int64) ([]File, error) {
	return query(ctx, s.db, scanFile, `SELECT `+fileColumns+` FROM files
		WHERE library_id = ? AND id NOT IN (SELECT file_id FROM trash) ORDER BY id`, libraryID)
}

// HasFiles reports whether any file is known in a library, even a missing one,
// apart from those in the trash.
func (s *Store) HasFiles(ctx context.Context, libraryID int64) (has bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM files WHERE library_id = ? AND id NOT IN (SELECT file_id FROM trash))`, libraryID).Scan(&has)
	return has, err
}

// ContainerRef describes a container an item belongs in.
type ContainerRef struct {
	Kind     ContainerKind
	Key      string // unique within the library and kind
	Title    string
	Position int
	// Rename means that a container that's there already gets this title. A
	// scan leaves the first spelling, but someone who corrects it expects to
	// see that.
	Rename bool
}

// Membership puts an item in the last container of Path. Each of the others
// is the parent of the next.
type Membership struct {
	Path     []ContainerRef
	Position int
}

// Description is what an item's file says about it.
type Description struct {
	Item        // ID and LibraryID are ignored
	Memberships []Membership
}

// ScannedFile is the outcome of reading one file.
type ScannedFile struct {
	// File has ID 0 if it's new. A known file keeps its item.
	File
	Info        *media.Info  // nil to leave as it is
	Description *Description // nil to leave the item as it is
}

// Reconcile records what a scan learned from the directory listing, before
// it reads any new files.
type Reconcile struct {
	Missing []int64       // files that have gone
	Present []ScannedFile // known files that moved, returned or changed on disk
}

// Reconcile applies changes to files already known, all at once.
func (s *Store) Reconcile(ctx context.Context, libraryID int64, r Reconcile, now time.Time) error {
	if len(r.Missing) == 0 && len(r.Present) == 0 {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		// Files can swap paths, so free all the old ones before taking any new.
		away, err := tx.PrepareContext(ctx, `UPDATE files SET missing_since = coalesce(missing_since, ?) WHERE id = ?`)
		if err != nil {
			return err
		}
		defer away.Close()
		for _, id := range r.Missing {
			if _, err := away.ExecContext(ctx, now.Unix(), id); err != nil {
				return err
			}
		}
		for _, f := range r.Present {
			if _, err := away.ExecContext(ctx, now.Unix(), f.ID); err != nil {
				return err
			}
		}
		for _, f := range r.Present {
			if err := saveFile(ctx, tx, libraryID, f, now); err != nil {
				return err
			}
		}
		return sharedChanged(ctx, tx, libraryID)
	})
}

// SaveScanned saves files that have been read, creating items for new ones.
func (s *Store) SaveScanned(ctx context.Context, libraryID int64, files []ScannedFile, now time.Time) error {
	if len(files) == 0 {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, f := range files {
			if err := saveFile(ctx, tx, libraryID, f, now); err != nil {
				return err
			}
		}
		return sharedChanged(ctx, tx, libraryID)
	})
}

func (s *Store) write(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect once committed
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func saveFile(ctx context.Context, tx *sql.Tx, libraryID int64, f ScannedFile, now time.Time) error {
	if f.Description != nil {
		id, err := saveItem(ctx, tx, libraryID, f.ItemID, f.Description, now)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Path, err)
		}
		f.ItemID = id
	}
	var info any
	if f.Info != nil {
		data, err := json.Marshal(f.Info)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Path, err)
		}
		info = string(data)
	}
	item := sql.NullInt64{Int64: f.ItemID, Valid: f.ItemID != 0}

	var err error
	if f.ID == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO files
			(library_id, item_id, path, size, mtime_ns, fingerprint, sidecar, info, error, scan_version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			libraryID, item, f.Path, f.Size, f.ModTime, f.Fingerprint, f.Sidecar, info, f.Error, f.ScanVersion).Scan(&f.ID)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE files SET item_id = ?, path = ?, size = ?, mtime_ns = ?, fingerprint = ?,
			sidecar = ?, info = coalesce(?, info), error = ?, scan_version = ?, missing_since = NULL WHERE id = ?`,
			item, f.Path, f.Size, f.ModTime, f.Fingerprint, f.Sidecar, info, f.Error, f.ScanVersion, f.ID)
	}
	if err == nil {
		err = saveSubtitles(ctx, tx, f.ID, f.Subtitles)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", f.Path, err)
	}
	return nil
}

// saveSubtitles records the files with subtitles that a film has now. One
// that's still there keeps its ID.
func saveSubtitles(ctx context.Context, tx *sql.Tx, fileID int64, list []media.Subtitle) error {
	keep := []int64{} // not nil, which would be null in JSON, and delete nothing
	for _, s := range list {
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO subtitles
			(file_id, path, size, mtime_ns, codec, language, title, is_default, forced, hearing_impaired) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (file_id, path) DO UPDATE SET size = excluded.size, mtime_ns = excluded.mtime_ns, codec = excluded.codec,
				language = excluded.language, title = excluded.title, is_default = excluded.is_default, forced = excluded.forced,
				hearing_impaired = excluded.hearing_impaired
			RETURNING id`,
			fileID, s.Path, s.Size, s.ModTime, s.Codec, s.Language, s.Title, s.Default, s.Forced, s.HearingImpaired).Scan(&id)
		if err != nil {
			return err
		}
		keep = append(keep, id)
	}
	kept, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM subtitles WHERE file_id = ? AND id NOT IN (SELECT value FROM json_each(?))`, fileID, string(kept))
	return err
}

func saveItem(ctx context.Context, tx *sql.Tx, libraryID, id int64, d *Description, now time.Time) (int64, error) {
	var taken any
	if !d.Taken.IsZero() {
		taken = d.Taken.Format(takenLayout)
	}
	fields := []any{d.Kind, d.Title, d.SortTitle, d.Artist, d.AlbumArtist, d.Album, d.Disc, d.Track,
		d.Series, d.Season, d.Episode, d.Year, taken, d.Duration.Milliseconds()}
	if id == 0 {
		err := tx.QueryRowContext(ctx, `INSERT INTO items
			(kind, title, sort_title, artist, album_artist, album, disc, track, series, season, episode, year, taken,
			 duration_ms, library_id, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			append(fields, libraryID, now.Unix())...).Scan(&id)
		if err != nil {
			return 0, err
		}
	} else {
		_, err := tx.ExecContext(ctx, `UPDATE items SET kind = ?, title = ?, sort_title = ?, artist = ?,
			album_artist = ?, album = ?, disc = ?, track = ?, series = ?, season = ?, episode = ?, year = ?, taken = ?,
			duration_ms = ? WHERE id = ?`, append(fields, id)...)
		if err != nil {
			return 0, err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM items_fts WHERE rowid = ?`, id); err != nil {
		return 0, err
	}
	artists := d.Artist
	if d.AlbumArtist != "" && !strings.EqualFold(d.AlbumArtist, d.Artist) {
		artists += " " + d.AlbumArtist
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO items_fts (rowid, title, artist, album, series) VALUES (?, ?, ?, ?, ?)`,
		id, d.Title, artists, d.Album, d.Series); err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM container_items WHERE item_id = ?`, id); err != nil {
		return 0, err
	}
	for _, m := range d.Memberships {
		var parent sql.NullInt64
		for _, c := range m.Path {
			var containerID int64
			err := tx.QueryRowContext(ctx, `INSERT INTO containers (library_id, parent_id, kind, key, title, position)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT (library_id, kind, key) DO UPDATE SET parent_id = excluded.parent_id, position = excluded.position,
					title = CASE WHEN ? THEN excluded.title ELSE title END
				RETURNING id`, libraryID, parent, c.Kind, c.Key, c.Title, c.Position, c.Rename).Scan(&containerID)
			if err != nil {
				return 0, err
			}
			parent = sql.NullInt64{Int64: containerID, Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO container_items (container_id, item_id, position) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, parent, id, m.Position); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// Prune deletes containers that no item belongs to, even a missing one, such
// as a folder that was renamed. Those of an unmounted drive are kept. Call it
// once at the end of a scan.
func (s *Store) Prune(ctx context.Context, libraryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error { return prune(ctx, tx, libraryID) })
}

func prune(ctx context.Context, tx *sql.Tx, libraryID int64) error {
	pruned, err := tx.ExecContext(ctx, `
		WITH RECURSIVE used (id) AS (
			SELECT container_id FROM container_items JOIN containers ON id = container_id WHERE library_id = ?1
			UNION
			SELECT parent_id FROM containers JOIN used USING (id) WHERE parent_id IS NOT NULL
		)
		DELETE FROM containers WHERE library_id = ?1 AND id NOT IN used`, libraryID)
	if err != nil {
		return err
	}
	if n, err := pruned.RowsAffected(); err != nil || n == 0 {
		return err
	}
	return sharedChanged(ctx, tx, libraryID)
}

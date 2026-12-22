package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// ErrNotFound means there is nothing with that ID.
var ErrNotFound = errors.New("not found")

// takenLayout has no zone: it is the time the camera's clock showed.
const takenLayout = "2006-01-02T15:04:05"

// Library is a directory tree of media.
type Library struct {
	ID          int64
	Name        string
	Kind        media.LibraryKind
	Root        string // absolute
	Writable    bool   // whether we may change the files, which an admin has to choose
	DLNAVisible bool
	Marker      string // the file that shows that it's the right folder; see the manage package
	Prepare     PrepareMode
	Public      bool // whether guests may see it, while guest access is on
	// OnlinePictures lets the online package look for posters and album covers.
	OnlinePictures bool
}

// AddLibrary saves a new library and returns it with its ID. Unless it says
// otherwise, it prepares copies of what had to be converted.
func (s *Store) AddLibrary(ctx context.Context, l Library) (Library, error) {
	if l.Prepare == "" {
		l.Prepare = PreparePlayed
	}
	err := s.write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`INSERT INTO libraries (name, kind, root, writable, dlna_visible, marker, prepare, public, online_pictures) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT DO NOTHING RETURNING id`,
			l.Name, l.Kind, l.Root, l.Writable, l.DLNAVisible, l.Marker, l.Prepare, l.Public, l.OnlinePictures).Scan(&l.ID)
		if err != nil {
			return err
		}
		return sharedChanged(ctx, tx, l.ID)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Library{}, fmt.Errorf("%w: a %s library of %s", ErrExists, l.Kind, l.Root)
	}
	return l, err
}

// Libraries returns every library, oldest first.
func (s *Store) Libraries(ctx context.Context) ([]Library, error) {
	return query(ctx, s.db, scanLibrary, `SELECT `+libraryColumns+` FROM libraries ORDER BY id`)
}

const libraryColumns = `id, name, kind, root, writable, dlna_visible, marker, prepare, public, online_pictures`

func scanLibrary(rows *sql.Rows, l *Library) error {
	return rows.Scan(&l.ID, &l.Name, &l.Kind, &l.Root, &l.Writable, &l.DLNAVisible, &l.Marker, &l.Prepare, &l.Public, &l.OnlinePictures)
}

// Library returns one library.
func (s *Store) Library(ctx context.Context, id int64) (Library, error) {
	return one(query(ctx, s.db, scanLibrary, `SELECT `+libraryColumns+` FROM libraries WHERE id = ?`, id))
}

// UpdateLibrary changes a library's name and sharing.
func (s *Store) UpdateLibrary(ctx context.Context, l Library) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		// Devices need to know if it's shared either before or after.
		if err := sharedChanged(ctx, tx, l.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE libraries SET name = ?, dlna_visible = ? WHERE id = ?`, l.Name, l.DLNAVisible, l.ID); err != nil {
			return err
		}
		return sharedChanged(ctx, tx, l.ID)
	})
}

// SetWritable says whether we may change a library's files. It's apart from
// UpdateLibrary so that renaming a library can't also bring back an older
// answer to this. The manage package is what calls it, after preparing the
// folder.
func (s *Store) SetWritable(ctx context.Context, id int64, writable bool, marker string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE libraries SET writable = ?, marker = ? WHERE id = ?`, writable, marker, id)
		return err
	})
}

// DeleteLibrary forgets a library and everything known about its files,
// including watch state. The files themselves aren't touched, not even those in
// the trash. No scan of it may be running.
func (s *Store) DeleteLibrary(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := sharedChanged(ctx, tx, id); err != nil {
			return err
		}
		for _, stmt := range []string{
			`DELETE FROM changes WHERE library_id = ?`,
			`DELETE FROM uploads WHERE library_id = ?`,
			`DELETE FROM trash WHERE library_id = ?`,
			`DELETE FROM items_fts WHERE rowid IN (SELECT id FROM items WHERE library_id = ?)`,
			`DELETE FROM files WHERE library_id = ?`,
			`DELETE FROM items WHERE library_id = ?`,
			`DELETE FROM containers WHERE library_id = ?`,
			`DELETE FROM libraries WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
				return err
			}
		}
		if err := dropQuestions(ctx, tx); err != nil {
			return err
		}
		return dropPictures(ctx, tx)
	})
}

// LibraryCounts summarises a library's contents.
type LibraryCounts struct {
	Items      int // playable now
	Missing    int // files not found by the last scan
	Unreadable int // files that aren't usable media
}

// Counts returns a library's counts.
func (s *Store) Counts(ctx context.Context, libraryID int64) (c LibraryCounts, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM visible_items WHERE library_id = ?1),
		(SELECT count(*) FROM files WHERE library_id = ?1 AND missing_since IS NOT NULL AND id NOT IN (SELECT file_id FROM trash)),
		(SELECT count(*) FROM files WHERE library_id = ?1 AND missing_since IS NULL AND error != '')`,
		libraryID).Scan(&c.Items, &c.Missing, &c.Unreadable)
	return c, err
}

// Item is one playable thing.
type Item struct {
	ID          int64
	LibraryID   int64
	Kind        media.Kind
	Title       string
	SortTitle   string
	Artist      string
	AlbumArtist string
	Album       string
	Disc, Track int
	Series      string
	Season      *int // nil if not an episode; 0 is specials
	Episode     *int
	Year        int
	Taken       time.Time // wall-clock time, marked as UTC
	Duration    time.Duration
}

const itemColumns = `i.id, i.library_id, i.kind, i.title, i.sort_title, i.artist, i.album_artist, i.album,
	i.disc, i.track, i.series, i.season, i.episode, i.year, i.taken, i.duration_ms`

func scanItem(rows *sql.Rows, i *Item) error {
	var taken sql.NullString
	var ms int64
	if err := rows.Scan(i.dest(&taken, &ms)...); err != nil {
		return err
	}
	return i.finish(taken, ms)
}

// dest returns where to scan itemColumns to. Call finish afterwards.
func (i *Item) dest(taken *sql.NullString, ms *int64) []any {
	return []any{&i.ID, &i.LibraryID, &i.Kind, &i.Title, &i.SortTitle, &i.Artist, &i.AlbumArtist, &i.Album,
		&i.Disc, &i.Track, &i.Series, &i.Season, &i.Episode, &i.Year, taken, ms}
}

func (i *Item) finish(taken sql.NullString, ms int64) (err error) {
	i.Duration = time.Duration(ms) * time.Millisecond
	if taken.Valid {
		i.Taken, err = time.Parse(takenLayout, taken.String)
	}
	return err
}

// ContainerKind says what a container groups by.
type ContainerKind string

const (
	Folder ContainerKind = "folder"
	Artist ContainerKind = "artist"
	Album  ContainerKind = "album"
	Series ContainerKind = "series"
	Season ContainerKind = "season"
	Year   ContainerKind = "year"
	Month  ContainerKind = "month"
)

// Container groups items, and other containers.
type Container struct {
	ID        int64
	LibraryID int64
	ParentID  int64 // 0 at the top level
	Kind      ContainerKind
	Title     string
	// ParentTitle tells apart albums with the same name, and months.
	ParentTitle string
}

const containerColumns = `id, library_id, coalesce(parent_id, 0), kind, title,
	coalesce((SELECT p.title FROM containers p WHERE p.id = containers.parent_id), '')`

// Page selects part of a list. A Limit of 0 means no limit.
type Page struct{ Offset, Limit int }

func (p Page) args() (limit, offset any) {
	if p.Limit <= 0 {
		return -1, p.Offset
	}
	return p.Limit, p.Offset
}

// Containers returns the containers of one kind in a library, leaving out any
// with nothing playable inside. Of folders, it returns only the outermost.
func (s *Store) Containers(ctx context.Context, libraryID int64, kind ContainerKind, p Page) ([]Container, error) {
	limit, offset := p.args()
	return query(ctx, s.db, scanContainer, `
		WITH RECURSIVE used (id) AS (`+usedContainers+`)
		SELECT `+containerColumns+` FROM containers
		WHERE library_id = ? AND kind = ? AND id IN used AND (kind != 'folder' OR parent_id IS NULL)
		ORDER BY position, title COLLATE NOCASE, id LIMIT ? OFFSET ?`, libraryID, libraryID, kind, limit, offset)
}

// CountContainers returns how many containers Containers would, without a page.
func (s *Store) CountContainers(ctx context.Context, libraryID int64, kind ContainerKind) (n int, err error) {
	const count = `
		WITH RECURSIVE used (id) AS (` + usedContainers + `)
		SELECT count(*) FROM containers
		WHERE library_id = ? AND kind = ? AND id IN used AND (kind != 'folder' OR parent_id IS NULL)`
	err = s.db.QueryRowContext(ctx, count, libraryID, libraryID, kind).Scan(&n) // NOSONAR: only constants are put together, and values are bound
	return n, err
}

// Children returns the containers directly inside another, leaving out any
// with nothing playable inside.
func (s *Store) Children(ctx context.Context, containerID int64, p Page) ([]Container, error) {
	limit, offset := p.args()
	return query(ctx, s.db, scanContainer, `
		WITH RECURSIVE used (id) AS (`+usedContainers+`)
		SELECT `+containerColumns+` FROM containers
		WHERE parent_id = ? AND id IN used
		ORDER BY position, title COLLATE NOCASE, id LIMIT ? OFFSET ?`,
		s.libraryOf(ctx, containerID), containerID, limit, offset)
}

// Container returns one container, whether or not anything in it can be
// played.
func (s *Store) Container(ctx context.Context, id int64) (Container, error) {
	return one(query(ctx, s.db, scanContainer, `SELECT `+containerColumns+` FROM containers WHERE id = ?`, id))
}

// Ancestors returns the containers that a container is inside, outermost
// first.
func (s *Store) Ancestors(ctx context.Context, id int64) ([]Container, error) {
	return query(ctx, s.db, scanContainer, `
		WITH RECURSIVE above (above_id, distance) AS (
			SELECT parent_id, 1 FROM containers WHERE id = ? AND parent_id IS NOT NULL
			UNION ALL
			SELECT parent_id, distance + 1 FROM containers JOIN above ON id = above_id WHERE parent_id IS NOT NULL)
		SELECT `+containerColumns+` FROM containers JOIN above ON id = above_id ORDER BY distance DESC`, id)
}

// Representatives returns a few playable items from a container, at any
// depth, that could provide a picture for it.
func (s *Store) Representatives(ctx context.Context, containerID int64) ([]int64, error) {
	return representatives(ctx, s.db, "visible_items", containerID)
}

func representatives(ctx context.Context, db querier, view string, containerID int64) ([]int64, error) {
	const enough = 4
	return query(ctx, db, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) }, `
		WITH RECURSIVE inside (inside_id) AS (
			SELECT ?
			UNION ALL
			SELECT id FROM containers JOIN inside ON parent_id = inside_id)
		SELECT v.id FROM inside JOIN container_items ci ON ci.container_id = inside_id JOIN `+view+` v ON v.id = ci.item_id
		ORDER BY ci.position, v.sort_title, v.id LIMIT ?`, containerID, enough)
}

// Listing is part of a container's contents. Containers come before items.
type Listing struct {
	Containers []Container
	Items      []Item
	// Entries are the IDs of the places that a playlist's items have in it, as
	// the same item can be there twice. In any other list there are none.
	Entries []int64
	Total   int // of both, in the whole container
}

// Browse returns a page of what is directly inside a container.
func (s *Store) Browse(ctx context.Context, containerID int64, p Page) (Listing, error) {
	c, err := s.Container(ctx, containerID)
	if err != nil {
		return Listing{}, err
	}
	var containers, items int
	const count = `
		WITH RECURSIVE used (id) AS (` + usedContainers + `)
		SELECT (SELECT count(*) FROM containers WHERE parent_id = ? AND id IN used),
			(SELECT count(*) FROM container_items ci JOIN visible_items i ON i.id = ci.item_id WHERE ci.container_id = ?)`
	err = s.db.QueryRowContext(ctx, count, c.LibraryID, c.ID, c.ID).Scan(&containers, &items) // NOSONAR: only constants are put together, and values are bound
	if err != nil {
		return Listing{}, err
	}
	l := Listing{Total: containers + items}
	if p.Offset < containers {
		if l.Containers, err = s.Children(ctx, c.ID, p); err != nil {
			return Listing{}, err
		}
		if p.Limit > 0 && len(l.Containers) >= p.Limit {
			return l, nil
		}
	}
	rest := Page{Offset: max(0, p.Offset-containers)}
	if p.Limit > 0 {
		rest.Limit = p.Limit - len(l.Containers)
	}
	l.Items, err = s.ContainerItems(ctx, c.ID, rest)
	return l, err
}

// Items returns a library's playable items by title, and how many there are.
func (s *Store) Items(ctx context.Context, libraryID int64, p Page) ([]Item, int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM visible_items WHERE library_id = ?`, libraryID).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, offset := p.args()
	items, err := query(ctx, s.db, scanItem, `SELECT `+itemColumns+` FROM visible_items i WHERE i.library_id = ?
		ORDER BY i.kind, i.sort_title, i.id LIMIT ? OFFSET ?`, libraryID, limit, offset)
	return items, total, err
}

// ItemsInside returns the playable items in a container, at any depth, in the
// order that browsing shows them: what's in the containers inside comes first.
func (s *Store) ItemsInside(ctx context.Context, containerID int64, most int) (items []int64, err error) {
	for p := (Page{Limit: 500}); ; p.Offset += p.Limit {
		l, err := s.Browse(ctx, containerID, p)
		if err != nil {
			return nil, err
		}
		for _, c := range l.Containers {
			if most <= len(items) {
				break
			}
			inside, err := s.ItemsInside(ctx, c.ID, most-len(items))
			if err != nil {
				return nil, err
			}
			items = append(items, inside...)
		}
		for _, i := range l.Items {
			items = append(items, i.ID)
		}
		if len(items) >= most || p.Offset+p.Limit >= l.Total {
			return items[:min(len(items), most)], nil
		}
	}
}

// ShuffledItems returns a library's playable items in the random but fixed
// order that belongs to a seed.
func (s *Store) ShuffledItems(ctx context.Context, libraryID, seed int64, p Page) (Listing, error) {
	const where = `i.library_id = ?`
	return s.shuffled(ctx, countItems+where, listItems+where+inShuffledOrder, libraryID, seed, p)
}

// ShuffledContainer returns the playable items in a container, at any depth,
// in the order that belongs to a seed.
func (s *Store) ShuffledContainer(ctx context.Context, containerID, seed int64, p Page) (Listing, error) {
	if _, err := s.Container(ctx, containerID); err != nil {
		return Listing{}, err
	}
	const where = `i.id IN (
		WITH RECURSIVE inside (inside_id) AS (
			SELECT ? UNION ALL SELECT id FROM containers JOIN inside ON parent_id = inside_id)
		SELECT item_id FROM container_items JOIN inside ON inside_id = container_id)`
	return s.shuffled(ctx, countItems+where, listItems+where+inShuffledOrder, containerID, seed, p)
}

const (
	countItems      = `SELECT count(*) FROM visible_items i WHERE `
	listItems       = `SELECT ` + itemColumns + ` FROM visible_items i WHERE `
	inShuffledOrder = ` ORDER BY shuffle(?, i.id), i.id LIMIT ? OFFSET ?`
)

// shuffled runs two queries that belong together, which have to be constants.
func (s *Store) shuffled(ctx context.Context, count, list string, id, seed int64, p Page) (l Listing, err error) {
	if err := s.db.QueryRowContext(ctx, count, id).Scan(&l.Total); err != nil {
		return l, err
	}
	limit, offset := p.args()
	l.Items, err = query(ctx, s.db, scanItem, list, id, seed, limit, offset)
	return l, err
}

// usedContainers finds a library's containers that hold a playable item, at
// any depth. It takes the library's ID.
const usedContainers = `
	SELECT container_id FROM container_items JOIN visible_items v ON v.id = item_id WHERE v.library_id = ?
	UNION
	SELECT parent_id FROM containers JOIN used USING (id) WHERE parent_id IS NOT NULL`

func (s *Store) libraryOf(ctx context.Context, containerID int64) (id int64) {
	// If this fails the caller's query finds nothing, or fails the same way.
	_ = s.db.QueryRowContext(ctx, `SELECT library_id FROM containers WHERE id = ?`, containerID).Scan(&id)
	return id
}

func scanContainer(rows *sql.Rows, c *Container) error {
	return rows.Scan(&c.ID, &c.LibraryID, &c.ParentID, &c.Kind, &c.Title, &c.ParentTitle)
}

// ContainerItems returns the playable items directly inside a container, in
// their natural order: by track, episode or date, then title.
func (s *Store) ContainerItems(ctx context.Context, containerID int64, p Page) ([]Item, error) {
	limit, offset := p.args()
	return query(ctx, s.db, scanItem, `SELECT `+itemColumns+`
		FROM container_items ci JOIN visible_items i ON i.id = ci.item_id
		WHERE ci.container_id = ?
		ORDER BY ci.position, i.sort_title, i.id LIMIT ? OFFSET ?`, containerID, limit, offset)
}

// Item returns one item, whether or not its file is there.
func (s *Store) Item(ctx context.Context, id int64) (Item, error) {
	return one(query(ctx, s.db, scanItem, `SELECT `+itemColumns+` FROM items i WHERE i.id = ?`, id))
}

// ItemFile returns the file to play for an item. It fails with ErrNotFound if
// the file is missing or unreadable.
func (s *Store) ItemFile(ctx context.Context, itemID int64) (File, *media.Info, error) {
	f, err := one(query(ctx, s.db, scanFile, `SELECT `+fileColumns+` FROM files
		WHERE item_id = ? AND missing_since IS NULL AND error = '' ORDER BY id LIMIT 1`, itemID))
	if err != nil {
		return File{}, nil, err
	}
	info, err := s.FileInfo(ctx, f.ID)
	return f, info, err
}

// File returns a file by its ID, whether or not it's there.
func (s *Store) File(ctx context.Context, id int64) (File, error) {
	return one(query(ctx, s.db, scanFile, `SELECT `+fileColumns+` FROM files WHERE id = ?`, id))
}

// FileInfo returns what probing a file found, or nil if it was unreadable.
func (s *Store) FileInfo(ctx context.Context, fileID int64) (*media.Info, error) {
	return fileInfo(ctx, s.db, fileID)
}

func fileInfo(ctx context.Context, db reader, fileID int64) (*media.Info, error) {
	var data sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT info FROM files WHERE id = ?`, fileID).Scan(&data); err != nil || !data.Valid {
		return nil, err
	}
	var info media.Info
	if err := json.Unmarshal([]byte(data.String), &info); err != nil {
		return nil, fmt.Errorf("file %d: stored info: %w", fileID, err)
	}
	return &info, nil
}

// Search returns playable items that match every word in text, best first.
// The last letters of a word may be left off.
func (s *Store) Search(ctx context.Context, text string, p Page) ([]Item, error) {
	match := matchExpression(text)
	if match == "" {
		return nil, nil
	}
	limit, offset := p.args()
	// Titles count most. The ID settles ties, so pages never overlap.
	return query(ctx, s.db, scanItem, `SELECT `+itemColumns+`
		FROM items_fts JOIN visible_items i ON i.id = items_fts.rowid
		WHERE items_fts MATCH ?
		ORDER BY bm25(items_fts, 10, 5, 3, 5), i.sort_title, i.id LIMIT ? OFFSET ?`, match, limit, offset)
}

// CountSearch returns how many items Search would find, without a page.
func (s *Store) CountSearch(ctx context.Context, text string) (n int, err error) {
	match := matchExpression(text)
	if match == "" {
		return 0, nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM items_fts JOIN visible_items i ON i.id = items_fts.rowid
		WHERE items_fts MATCH ?`, match).Scan(&n)
	return n, err
}

// matchExpression quotes each word, so that nothing the user types is read as
// FTS5 query syntax.
func matchExpression(text string) string {
	words := wordsOf(text)
	for i, w := range words {
		words[i] = `"` + w + `"*`
	}
	return strings.Join(words, " ")
}

// querier is a database or a transaction.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// reader is a database, or a transaction.
type reader interface {
	querier
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// query runs a statement and scans every row.
func query[T any](ctx context.Context, q querier, scan func(*sql.Rows, *T) error, stmt string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []T
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return all, rows.Err()
}

// one returns the only row, or ErrNotFound.
func one[T any](rows []T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 {
		return zero, ErrNotFound
	}
	return rows[0], nil
}

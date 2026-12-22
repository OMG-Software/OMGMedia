package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// DeviceUUID returns the ID that devices on the network know this server by.
// It's made up on the first call and never changes, or TVs would list the
// server twice.
func (s *Store) DeviceUUID(ctx context.Context) (string, error) {
	return s.keep(ctx, "device_uuid", uuid.NewV4().String())
}

// SigningKey returns the secret that addresses for devices are signed with.
// It's made up on the first call and kept, so that a restart doesn't cut off
// whatever is playing.
func (s *Store) SigningKey(ctx context.Context) ([]byte, error) {
	key := make([]byte, 32)
	rand.Read(key) // never fails
	text, err := s.keep(ctx, "signing_key", hex.EncodeToString(key))
	if err != nil {
		return nil, err
	}
	return hex.DecodeString(text)
}

// keep saves a value the first time, and always returns the one that was saved.
func (s *Store) keep(ctx context.Context, key, first string) (value string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO server_state (key, value) VALUES (?, ?) ON CONFLICT DO NOTHING`, key, first); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT value FROM server_state WHERE key = ?`, key).Scan(&value)
	})
	return value, err
}

// sharedChanged records that what devices can see has changed. It does
// nothing for a library that isn't shared, whose changes are nobody's
// business. The number wraps because UPnP gives it 32 bits.
func sharedChanged(ctx context.Context, tx *sql.Tx, libraryID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE server_state SET value = (CAST(value AS INTEGER) + 1) % 4294967296
		WHERE key = 'system_update_id' AND EXISTS (SELECT 1 FROM libraries WHERE id = ? AND dlna_visible = 1)`, libraryID)
	return err
}

// Shared reads what devices on the network may see: libraries that are shared
// with them, and the items in those that can be played now. Every query checks
// this for itself. So it holds whatever ID a device asks for, and as soon as a
// library stops being shared.
type Shared struct {
	db   *sql.DB
	from reader // db, or a transaction in it
}

// Shared returns the part of the store that devices may see.
func (s *Store) Shared() Shared { return Shared{s.db, s.db} }

// UpdateID returns a number that changes whenever anything shared does.
func (s Shared) UpdateID(ctx context.Context) (id uint32, err error) {
	err = s.from.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM server_state WHERE key = 'system_update_id'`).Scan(&id)
	return id, err
}

// Libraries returns the shared libraries, oldest first.
func (s Shared) Libraries(ctx context.Context) ([]Library, error) {
	return query(ctx, s.from, scanLibrary, `SELECT `+libraryColumns+` FROM libraries WHERE dlna_visible = 1 ORDER BY id`)
}

// Library returns one library, if it's shared.
func (s Shared) Library(ctx context.Context, id int64) (Library, error) {
	return one(query(ctx, s.from, scanLibrary, `SELECT `+libraryColumns+` FROM libraries WHERE id = ? AND dlna_visible = 1`, id))
}

// Overview says what there is in a library.
type Overview struct {
	Items      int
	Containers map[ContainerKind]int // leaving out empty ones; only the outermost folder counts
	RootFolder int64                 // the folder that stands for the library itself, or 0 if it's empty
}

// Overview counts what is in a shared library. For any other library the
// counts are zero.
func (s Shared) Overview(ctx context.Context, libraryID int64) (Overview, error) {
	o := Overview{Containers: map[ContainerKind]int{}}
	if err := s.from.QueryRowContext(ctx, `SELECT count(*) FROM shared_items WHERE library_id = ?`, libraryID).Scan(&o.Items); err != nil {
		return o, err
	}
	type row struct {
		kind  ContainerKind
		count int
		id    int64
	}
	rows, err := query(ctx, s.from, func(rows *sql.Rows, r *row) error { return rows.Scan(&r.kind, &r.count, &r.id) }, `
		WITH RECURSIVE used (id) AS (`+usedShared+`)
		SELECT kind, count(*), min(id) FROM shared_containers
		WHERE library_id = ?1 AND id IN used AND (kind != 'folder' OR parent_id IS NULL) GROUP BY kind`, libraryID)
	for _, r := range rows {
		o.Containers[r.kind] = r.count
		if r.kind == Folder {
			o.RootFolder = r.id
		}
	}
	return o, err
}

// usedShared finds the containers that hold a shared item, at any depth. ?1 is
// the library, or 0 for all of them.
const usedShared = `
	SELECT container_id FROM container_items JOIN shared_items v ON v.id = item_id WHERE ?1 IN (0, v.library_id)
	UNION
	SELECT parent_id FROM containers JOIN used USING (id) WHERE parent_id IS NOT NULL`

// SharedContainer is a container with the number of things directly inside.
type SharedContainer struct {
	Container
	Children int
}

// SharedItem is an item with its file.
type SharedItem struct {
	Item
	FolderID  int64  // the folder the file is in
	Path      string // relative to the library
	Size      int64
	Picture   bool             // there's one next to the file, a user chose one, or there's one from the internet
	Subtitles []media.Subtitle // in files of their own
	Info      *media.Info
	Copy      *Copy // the one that was prepared of it, or nil
}

// Container returns a container, if it's shared and anything in it can be
// played.
func (s Shared) Container(ctx context.Context, id int64) (SharedContainer, error) {
	libraryID, err := s.libraryOf(ctx, id)
	if err != nil {
		return SharedContainer{}, err
	}
	return one(s.containers(ctx, libraryID, `c.id = ?`, []any{id}, `c.id`, Page{}))
}

// libraryOf returns the library that a shared container is in.
func (s Shared) libraryOf(ctx context.Context, containerID int64) (int64, error) {
	return one(query(ctx, s.from, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) },
		`SELECT library_id FROM shared_containers WHERE id = ?`, containerID))
}

// Item returns an item, if it's shared and can be played.
func (s Shared) Item(ctx context.Context, id int64) (SharedItem, error) {
	return one(s.items(ctx, ``, `i.id = ?`, []any{id}, `i.id`, Page{}))
}

// ItemFile returns the file to play for an item, and its library, if the item
// is shared.
func (s Shared) ItemFile(ctx context.Context, itemID int64) (Library, File, *media.Info, error) {
	f, err := one(query(ctx, s.from, scanFile, `SELECT `+fileColumns+` FROM files WHERE item_id = ? AND missing_since IS NULL AND error = ''
		AND library_id IN (SELECT id FROM libraries WHERE dlna_visible = 1) ORDER BY id LIMIT 1`, itemID))
	if err != nil {
		return Library{}, File{}, nil, err
	}
	lib, err := s.Library(ctx, f.LibraryID)
	if err != nil {
		return Library{}, File{}, nil, err
	}
	info, err := fileInfo(ctx, s.from, f.ID)
	return lib, f, info, err
}

// Representatives returns a few items from a shared container, at any depth,
// that could provide a picture for it.
func (s Shared) Representatives(ctx context.Context, containerID int64) ([]int64, error) {
	return representatives(ctx, s.from, "shared_items", containerID)
}

// Query says what to list.
type Query struct {
	LibraryID int64 // only this library, unless it's 0

	// At most one of these is set.
	In     int64         // what's directly in this container
	Within int64         // what's in this container, at any depth
	List   int64         // what's in this playlist
	Kind   ContainerKind // only containers of this kind; of folders, only the outermost

	ItemsOnly bool
	Where     Condition // nil for everything
	Sort      []Order   // empty for the natural order
	Page
}

// SharedListing is part of a list. Containers always come before items.
type SharedListing struct {
	Containers []SharedContainer
	Items      []SharedItem
	Total      int // of both, in the whole list
}

// List returns a page of what a query finds. If the container it names isn't
// shared, that's ErrNotFound.
func (s Shared) List(ctx context.Context, q Query) (SharedListing, error) {
	// A change in the middle would make the total disagree with the list.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SharedListing{}, err
	}
	defer tx.Rollback()
	s.from = tx
	if id := q.In + q.Within; id != 0 {
		q.LibraryID, err = s.libraryOf(ctx, id) // makes it quicker
		if err != nil {
			return SharedListing{}, err
		}
	}
	if q.List != 0 {
		if _, err := s.Playlist(ctx, q.List); err != nil {
			return SharedListing{}, err
		}
		q.ItemsOnly = true
	}
	const within = `WITH RECURSIVE inside (inside_id) AS (
		SELECT ? UNION ALL SELECT id FROM containers JOIN inside ON parent_id = inside_id) SELECT inside_id FROM inside`

	containers, items := []string{`1`}, []string{`1`}
	var containerArgs, itemArgs []any
	if q.LibraryID != 0 {
		containers, containerArgs = []string{`c.library_id = ?`}, []any{q.LibraryID}
		items, itemArgs = []string{`i.library_id = ?`}, []any{q.LibraryID}
	}
	join := ``
	containerOrder, itemOrder := `c.position, casefold(c.title), c.id`, `i.kind, i.sort_title, i.id`
	switch {
	case q.In != 0:
		containers, containerArgs = append(containers, `c.parent_id = ?`), append(containerArgs, q.In)
		join = `JOIN container_items ci ON ci.item_id = i.id`
		items, itemArgs = append(items, `ci.container_id = ?`), append(itemArgs, q.In)
		itemOrder = `ci.position, i.sort_title, i.id`
	case q.List != 0:
		join = `JOIN playlist_items e ON e.item_id = i.id`
		items, itemArgs = append(items, `e.playlist_id = ?`), append(itemArgs, q.List)
		itemOrder = `e.position, e.id`
	case q.Within != 0:
		containers = append(containers, `c.id IN (`+within+`) AND c.id != ?`)
		containerArgs = append(containerArgs, q.Within, q.Within)
		items = append(items, `i.id IN (SELECT item_id FROM container_items WHERE container_id IN (`+within+`))`)
		itemArgs = append(itemArgs, q.Within)
	case q.Kind != "":
		containers = append(containers, `c.kind = ? AND (c.kind != 'folder' OR c.parent_id IS NULL)`)
		containerArgs = append(containerArgs, q.Kind)
	}
	if q.Where != nil {
		where, args := q.Where.sql(containerTable)
		containers, containerArgs = append(containers, where), append(containerArgs, args...)
		where, args = q.Where.sql(itemTable)
		items, itemArgs = append(items, where), append(itemArgs, args...)
	}
	containerWhere, itemWhere := strings.Join(containers, ` AND `), strings.Join(items, ` AND `)

	var nContainers, nItems int
	if !q.ItemsOnly {
		err := s.from.QueryRowContext(ctx, `WITH RECURSIVE used (id) AS (`+usedShared+`)
			SELECT count(*) FROM shared_containers c WHERE c.id IN used AND `+numbered(containerWhere, 2),
			append([]any{q.LibraryID}, containerArgs...)...).Scan(&nContainers)
		if err != nil {
			return SharedListing{}, err
		}
	}
	if q.Kind == "" {
		err := s.from.QueryRowContext(ctx, `SELECT count(*) FROM shared_items i `+join+` WHERE `+itemWhere, itemArgs...).Scan(&nItems)
		if err != nil {
			return SharedListing{}, err
		}
	}

	l := SharedListing{Total: nContainers + nItems}
	if q.Offset < nContainers {
		l.Containers, err = s.containers(ctx, q.LibraryID, containerWhere, containerArgs, order(containerTable, q.Sort, containerOrder), q.Page)
		if err != nil || (q.Limit > 0 && len(l.Containers) >= q.Limit) {
			return l, err
		}
	}
	if q.Offset < l.Total && nItems > 0 {
		rest := Page{Offset: max(0, q.Offset-nContainers)}
		if q.Limit > 0 {
			rest.Limit = q.Limit - len(l.Containers)
		}
		l.Items, err = s.items(ctx, join, itemWhere, itemArgs, order(itemTable, q.Sort, itemOrder), rest)
	}
	return l, err
}

// numbered replaces each ? with ?first, ?first+1 and so on, for use in a
// statement that also has numbered ones.
func numbered(where string, first int) string {
	var b strings.Builder
	for i, part := range strings.Split(where, "?") {
		if i > 0 {
			fmt.Fprintf(&b, "?%d", first+i-1)
		}
		b.WriteString(part)
	}
	return b.String()
}

func (s Shared) containers(ctx context.Context, libraryID int64, where string, args []any, order string, p Page) ([]SharedContainer, error) {
	limit, offset := p.args()
	args = slices.Concat([]any{libraryID}, args, []any{limit, offset})
	return query(ctx, s.from, func(rows *sql.Rows, c *SharedContainer) error {
		return rows.Scan(&c.ID, &c.LibraryID, &c.ParentID, &c.Kind, &c.Title, &c.ParentTitle, &c.Children)
	}, `WITH RECURSIVE used (id) AS (`+usedShared+`)
		SELECT c.id, c.library_id, coalesce(c.parent_id, 0), c.kind, c.title,
			coalesce((SELECT p.title FROM containers p WHERE p.id = c.parent_id), ''),
			(SELECT count(*) FROM containers k WHERE k.parent_id = c.id AND k.id IN used) +
			(SELECT count(*) FROM container_items x JOIN shared_items v ON v.id = x.item_id WHERE x.container_id = c.id)
		FROM shared_containers c WHERE c.id IN used AND `+numbered(where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, 2), args...)
}

func (s Shared) items(ctx context.Context, join, where string, args []any, order string, p Page) ([]SharedItem, error) {
	limit, offset := p.args()
	return query(ctx, s.from, func(rows *sql.Rows, i *SharedItem) error {
		var info string
		var taken sql.NullString
		var ms int64
		err := rows.Scan(append(i.Item.dest(&taken, &ms), &i.FolderID, &i.Path, &i.Size, &i.Picture, &info, subtitleList{&i.Subtitles}, copyInto{&i.Copy})...)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(info), &i.Info); err != nil {
			return fmt.Errorf("item %d: stored info: %w", i.ID, err)
		}
		return i.Item.finish(taken, ms)
	}, `
		-- Choose the page first, so that only its items' details are read.
		WITH page (item_id, place) AS MATERIALIZED (
			SELECT id, row_number() OVER () FROM (
				SELECT i.id FROM shared_items i `+join+` WHERE `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?))
		SELECT `+itemColumns+`,
			coalesce((SELECT c.id FROM container_items x JOIN containers c ON c.id = x.container_id
				WHERE x.item_id = i.id AND c.kind = 'folder'), 0),
			f.path, f.size, f.sidecar != '' OR EXISTS (SELECT 1 FROM item_pictures p WHERE p.item_id = i.id)
				OR EXISTS (SELECT 1 FROM item_online_pictures o WHERE o.item_id = i.id), coalesce(f.info, '{}'), `+subtitlesOf+`f.id), `+copyOf+`f.id`+endOfCopyOf(`f`)+`
		FROM page JOIN items i ON i.id = page.item_id
		JOIN files f ON f.id = (SELECT min(id) FROM files WHERE item_id = i.id AND missing_since IS NULL AND error = '')
		ORDER BY place`, slices.Concat(args, []any{limit, offset})...)
}

// Field is something to search or sort by.
type Field string

const (
	ByTitle  Field = "title"
	ByArtist Field = "artist"
	ByAlbum  Field = "album"
	ByDate   Field = "date" // 2006-01-02, with the time too if it's known
	ByTrack  Field = "track"
	ByKind   Field = "kind"
)

// table is where a field's value comes from. The names of the two kinds of
// row are c for a container and i for an item.
type table struct {
	kind string
	// columns lists expressions for each field, which are NULL if the object
	// has no such thing. More than one means it can have several values.
	columns map[Field][]string
	order   map[Field]string
}

var (
	containerTable = table{
		kind: `c.kind`,
		columns: map[Field][]string{
			ByTitle:  {`c.title`},
			ByArtist: {`CASE c.kind WHEN 'album' THEN (SELECT p.title FROM containers p WHERE p.id = c.parent_id) END`},
		},
		order: map[Field]string{ByTitle: `casefold(c.title)`, ByKind: `c.kind`},
	}
	itemTable = table{
		kind: `i.kind`,
		columns: map[Field][]string{
			ByTitle:  {`i.title`},
			ByArtist: {`nullif(i.artist, '')`, `nullif(i.album_artist, '')`},
			ByAlbum:  {`nullif(i.album, '')`},
			ByDate:   {itemDate},
			ByTrack:  {`nullif(i.track, 0)`},
		},
		order: map[Field]string{
			ByTitle: `i.sort_title`, ByArtist: `casefold(i.artist)`, ByAlbum: `casefold(i.album)`, ByDate: itemDate,
			ByTrack: `i.disc * 10000 + i.track`, // the second disc comes after the first
			ByKind:  `i.kind`,
		},
	}
)

const itemDate = `coalesce(i.taken, CASE WHEN i.year > 0 THEN printf('%04d-01-01', i.year) END)`

// Date returns when an item is from, as ByDate has it, or "".
func (i *Item) Date() string {
	switch {
	case !i.Taken.IsZero():
		return i.Taken.Format(takenLayout)
	case i.Year > 0:
		return time.Date(i.Year, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	return ""
}

// Order is one thing to sort by.
type Order struct {
	By   Field
	Desc bool
}

func order(t table, by []Order, natural string) string {
	var terms []string
	for _, o := range by {
		term, ok := t.order[o.By]
		if !ok {
			continue // they're all equal in this
		}
		if o.Desc {
			term += ` DESC`
		}
		terms = append(terms, term)
	}
	return strings.Join(append(terms, natural), `, `) // so pages never overlap
}

// Condition is a test of a container or item.
type Condition interface {
	sql(t table) (where string, args []any)
}

type (
	// Always is a test with a fixed result.
	Always bool
	// All needs every condition to hold.
	All []Condition
	// Any needs at least one to hold.
	Any []Condition
	// KindIn holds for these kinds of item and container.
	KindIn []string
	// Compare tests one field. Something without that field fails every
	// test but Missing.
	Compare struct {
		Field Field
		Op    Op
		Value string // case is ignored
	}
)

// Op is how to compare.
type Op string

const (
	Equal          Op = "="
	NotEqual       Op = "!="
	Less           Op = "<"
	LessOrEqual    Op = "<="
	Greater        Op = ">"
	GreaterOrEqual Op = ">="
	Contains       Op = "contains"
	DoesNotContain Op = "does not contain"
	Present        Op = "present" // has any value
	Missing        Op = "missing"
)

func (a Always) sql(table) (string, []any) {
	if a {
		return `1`, nil
	}
	return `0`, nil
}

func (a All) sql(t table) (string, []any) { return joined(a, t, ` AND `) }
func (a Any) sql(t table) (string, []any) { return joined(a, t, ` OR `) }

func joined(all []Condition, t table, with string) (string, []any) {
	var terms []string
	var args []any
	for _, c := range all {
		term, a := c.sql(t)
		terms, args = append(terms, term), append(args, a...)
	}
	return `(` + strings.Join(terms, with) + `)`, args
}

func (k KindIn) sql(t table) (string, []any) {
	if len(k) == 0 {
		return `0`, nil
	}
	args := make([]any, len(k))
	for i := range k {
		args[i] = k[i]
	}
	return t.kind + ` IN (?` + strings.Repeat(`, ?`, len(k)-1) + `)`, args
}

func (c Compare) sql(t table) (string, []any) {
	columns := t.columns[c.Field]
	if c.Op == Missing {
		terms := []string{`1`}
		for _, column := range columns {
			terms = append(terms, column+` IS NULL`)
		}
		return `(` + strings.Join(terms, ` AND `) + `)`, nil
	}
	terms := []string{`0`}
	var args []any
	for _, column := range columns {
		value := any(casefold(c.Value))
		if n := wholeNumber(c.Value); c.Field == ByTrack && n != nil {
			value = *n
		} else {
			column = `casefold(CAST(` + column + ` AS TEXT))`
		}
		switch c.Op {
		case Present:
			terms = append(terms, column+` IS NOT NULL`)
			continue
		case Contains:
			terms = append(terms, `instr(`+column+`, ?) > 0`)
		case DoesNotContain:
			terms = append(terms, `instr(`+column+`, ?) = 0`)
		case Equal, NotEqual, Less, LessOrEqual, Greater, GreaterOrEqual:
			terms = append(terms, column+` `+string(c.Op)+` ?`)
		default:
			continue // no such test
		}
		args = append(args, value)
	}
	return `(` + strings.Join(terms, ` OR `) + `)`, args
}

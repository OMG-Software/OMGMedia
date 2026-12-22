package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// What's here is for music apps. They only see music libraries, and of those
// what the web interface shows. Everything is as one user sees it, as each has
// their own stars and plays.

// Song is a song that can be played now, with what apps show about it.
type Song struct {
	Item
	Added time.Time
	Path  string // of its file, relative to the library
	Size  int64
	Info  *media.Info

	// The containers that it's in, or 0. The artist is that of the album, if
	// it has one.
	AlbumID, ArtistID, FolderID int64
	AlbumArtist                 string // the title of the artist's container

	Starred time.Time // zero if it isn't
	Plays   int
	Played  time.Time // when it was last played
}

const songColumns = itemColumns + `, i.added_at, f.path, f.size, f.info, coalesce(al.id, 0), coalesce(ar.id, 0), coalesce(ar.title, ''),
	coalesce((SELECT c.id FROM container_items ci JOIN containers c ON c.id = ci.container_id WHERE ci.item_id = i.id AND c.kind = 'folder'), 0),
	coalesce(s.starred_at, 0), coalesce(w.plays, 0), coalesce(w.played_at, 0)`

// songTables needs the user's ID as the first argument.
const songTables = ` FROM visible_items i
	JOIN libraries l ON l.id = i.library_id AND l.kind = 'music'
	JOIN files f ON f.id = (SELECT id FROM files WHERE item_id = i.id AND missing_since IS NULL AND error = '' ORDER BY id LIMIT 1)
	LEFT JOIN containers al ON al.id = ` + albumOf + `
	LEFT JOIN containers ar ON ar.id = coalesce(al.parent_id,
		(SELECT c.id FROM container_items ci JOIN containers c ON c.id = ci.container_id WHERE ci.item_id = i.id AND c.kind = 'artist'))
	LEFT JOIN item_stars s ON s.item_id = i.id AND s.user_id = ?1
	LEFT JOIN watch_state w ON w.item_id = i.id AND w.user_id = ?1`

const albumOf = `(SELECT c.id FROM container_items ci JOIN containers c ON c.id = ci.container_id WHERE ci.item_id = i.id AND c.kind = 'album')`

func scanSong(rows *sql.Rows, s *Song) error {
	var taken, info sql.NullString
	var ms, added, starred, played int64
	if err := rows.Scan(append(s.dest(&taken, &ms), &added, &s.Path, &s.Size, &info, &s.AlbumID, &s.ArtistID, &s.AlbumArtist, &s.FolderID,
		&starred, &s.Plays, &played)...); err != nil {
		return err
	}
	s.Added, s.Starred, s.Played = time.Unix(added, 0), unixTime(starred), unixTime(played)
	s.Info = &media.Info{}
	if err := json.Unmarshal([]byte(cmp.Or(info.String, "{}")), s.Info); err != nil {
		return fmt.Errorf("item %d: stored info: %w", s.ID, err)
	}
	return s.finish(taken, ms)
}

func (s *Store) songs(ctx context.Context, userID int64, rest string, args ...any) ([]Song, error) {
	return query(ctx, s.db, scanSong, `SELECT `+songColumns+songTables+` `+rest, append([]any{userID}, args...)...)
}

// Song returns one song.
func (s *Store) Song(ctx context.Context, userID, id int64) (Song, error) {
	return one(s.songs(ctx, userID, `WHERE i.id = ?`, id))
}

// SongsIn returns the songs directly inside a container, in the order that
// browsing shows them.
func (s *Store) SongsIn(ctx context.Context, userID, containerID int64) ([]Song, error) {
	return s.songs(ctx, userID, `JOIN container_items ci ON ci.item_id = i.id AND ci.container_id = ? ORDER BY ci.position, i.sort_title, i.id`, containerID)
}

// PlaylistSongs returns the songs in a playlist, which may have other things
// too. The caller must have checked that the user can play it.
func (s *Store) PlaylistSongs(ctx context.Context, userID, playlistID int64) ([]Song, error) {
	return s.songs(ctx, userID, `JOIN playlist_items e ON e.item_id = i.id AND e.playlist_id = ? ORDER BY e.position, e.id`, playlistID)
}

// SongTotal is how many songs there are in a playlist, and how long they are
// together.
type SongTotal struct {
	Songs    int
	Duration time.Duration
}

// PlaylistTotals returns the totals of all playlists that have songs.
func (s *Store) PlaylistTotals(ctx context.Context) (map[int64]SongTotal, error) {
	totals := map[int64]SongTotal{}
	_, err := query(ctx, s.db, func(rows *sql.Rows, _ *struct{}) error {
		var id, ms int64
		var t SongTotal
		err := rows.Scan(&id, &t.Songs, &ms)
		t.Duration = time.Duration(ms) * time.Millisecond
		totals[id] = t
		return err
	}, `SELECT e.playlist_id, count(*), sum(i.duration_ms) FROM playlist_items e
		JOIN visible_items i ON i.id = e.item_id JOIN libraries l ON l.id = i.library_id AND l.kind = 'music' GROUP BY e.playlist_id`)
	return totals, err
}

// SongQuery chooses songs. Its zero value is for all of them.
type SongQuery struct {
	Text     string // that has to match, as in Search
	Library  int64
	Genre    string
	From, To int // years, or 0
	Starred  bool
	InRandom bool // order
	Page     Page
}

// Songs returns the songs that q chooses. Those that match a text come best
// first, and those with a star newest first.
func (s *Store) Songs(ctx context.Context, userID int64, q SongQuery) ([]Song, error) {
	from, where, order, args := ``, []string{`l.kind = 'music'`}, `i.id`, []any{}
	add := func(condition string, values ...any) { where, args = append(where, condition), append(args, values...) }
	if !blank(q.Text) {
		match := matchExpression(q.Text)
		if match == "" {
			return nil, nil
		}
		from, order = `JOIN items_fts ON items_fts.rowid = i.id`, `bm25(items_fts, 10, 5, 3, 5), i.sort_title, i.id`
		add(`items_fts MATCH ?`, match)
	}
	if q.Library != 0 {
		add(`i.library_id = ?`, q.Library)
	}
	if q.Genre != "" {
		names, err := s.genreTags(ctx, q.Genre)
		if err != nil {
			return nil, err
		}
		add(`i.id IN (`+itemsOfGenre+`)`, names)
	}
	if q.From != 0 {
		add(`i.year >= ?`, q.From)
	}
	if q.To != 0 {
		add(`i.year BETWEEN 1 AND ?`, q.To)
	}
	if q.Starred {
		add(`i.id IN (SELECT item_id FROM item_stars WHERE user_id = ?1)`)
		order = `s.starred_at DESC, i.id`
	}
	limit, offset := q.Page.args()
	if q.InRandom {
		// Choose first, and only then read what's known about each.
		chosen := `SELECT i.id FROM visible_items i JOIN libraries l ON l.id = i.library_id ` + from + ` WHERE ` + strings.Join(where, " AND ") + ` ORDER BY random() LIMIT ? OFFSET ?`
		return s.songs(ctx, userID, `WHERE i.id IN (`+chosen+`) ORDER BY random()`, append(args, limit, offset)...)
	}
	return s.songs(ctx, userID, from+` WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

// blank reports whether a text to search for asks for everything. Some apps
// send two quotes for that.
func blank(text string) bool { return strings.Trim(text, `" `) == "" }

// itemsOfGenre takes what genreTags returns.
const itemsOfGenre = `SELECT item_id FROM files WHERE missing_since IS NULL AND error = '' AND genre IN (SELECT value FROM json_each(?))`

// genreTags returns the tags that name a genre, on its own or among others, as
// a list in JSON.
func (s *Store) genreTags(ctx context.Context, genre string) (string, error) {
	tags, err := query(ctx, s.db, func(rows *sql.Rows, tag *string) error { return rows.Scan(tag) },
		`SELECT DISTINCT genre FROM files WHERE missing_since IS NULL AND error = '' AND genre IS NOT NULL`)
	if err != nil {
		return "", err
	}
	tags = slices.DeleteFunc(tags, func(tag string) bool {
		return !slices.ContainsFunc(media.Genres(tag), func(g string) bool { return strings.EqualFold(g, genre) })
	})
	return list(tags)
}

func list[T any](all []T) (string, error) {
	if all == nil {
		all = []T{}
	}
	data, err := json.Marshal(all)
	return string(data), err
}

// Genre is a kind of music, with how much there is of it.
type Genre struct {
	Name          string
	Songs, Albums int
}

// Genres returns every genre, by name.
func (s *Store) Genres(ctx context.Context) ([]Genre, error) {
	type row struct {
		tag   string
		album int64 // or 0
		songs int
	}
	rows, err := query(ctx, s.db, func(rows *sql.Rows, r *row) error { return rows.Scan(&r.tag, &r.album, &r.songs) }, `
		SELECT f.genre, coalesce(`+albumOf+`, 0) album, count(*) FROM visible_items i JOIN libraries l ON l.id = i.library_id AND l.kind = 'music'
			JOIN files f ON f.item_id = i.id AND f.missing_since IS NULL AND f.error = '' AND f.genre IS NOT NULL
		GROUP BY f.genre, album ORDER BY f.genre, album`)
	if err != nil {
		return nil, err
	}
	found := map[string]*Genre{}
	albums := map[string]map[int64]bool{}
	for _, r := range rows {
		for _, name := range media.Genres(r.tag) {
			key := casefold(name)
			if found[key] == nil {
				found[key], albums[key] = &Genre{Name: name}, map[int64]bool{}
			}
			found[key].Songs += r.songs
			if r.album != 0 {
				albums[key][r.album] = true
			}
		}
	}
	var all []Genre
	for key, g := range found {
		g.Albums = len(albums[key])
		all = append(all, *g)
	}
	slices.SortFunc(all, func(a, b Genre) int { return strings.Compare(casefold(a.Name), casefold(b.Name)) })
	return all, nil
}

// MusicAlbum is an album with songs that can be played now.
type MusicAlbum struct {
	Container
	Songs    int
	Duration time.Duration
	Year     int
	Added    time.Time
	Genres   []string
	Starred  time.Time // zero if it isn't
	Plays    int       // of all its songs
	Played   time.Time // when one of them was last played
}

// AlbumOrder is an order of albums. Some leave out albums that have no place
// in it.
type AlbumOrder int

const (
	AlbumsByTitle AlbumOrder = iota
	AlbumsByArtist
	AlbumsByYear
	AlbumsByYearDown // newest first
	NewestAlbums     // when it was added
	MostPlayedAlbums // those that were played at all
	LastPlayedAlbums // likewise
	StarredAlbums
	RandomAlbums
)

var albumOrders = map[AlbumOrder]string{
	AlbumsByTitle:    `c.title COLLATE NOCASE`,
	AlbumsByArtist:   `p.title COLLATE NOCASE, c.position, c.title COLLATE NOCASE`,
	AlbumsByYear:     `album_year, c.title COLLATE NOCASE`,
	AlbumsByYearDown: `album_year DESC, c.title COLLATE NOCASE`,
	NewestAlbums:     `first_added DESC`,
	MostPlayedAlbums: `all_plays DESC`,
	LastPlayedAlbums: `last_played DESC`,
	StarredAlbums:    `s.starred_at DESC`,
	RandomAlbums:     `random()`,
}

// AlbumQuery chooses albums. Its zero value is for all of them.
type AlbumQuery struct {
	ID       int64  // only this one
	Text     string // that the title, or the artist, has to match
	Library  int64
	Artist   int64 // the ID of the container
	Genre    string
	From, To int // years, or 0
	Starred  bool
	Order    AlbumOrder
	Page     Page
}

// Albums returns the albums that q chooses.
func (s *Store) Albums(ctx context.Context, userID int64, q AlbumQuery) ([]MusicAlbum, error) {
	where, having, args := []string{`c.kind = 'album'`}, []string{`true`}, []any{userID}
	add := func(condition string, values ...any) { where, args = append(where, condition), append(args, values...) }
	if q.ID != 0 {
		add(`c.id = ?`, q.ID)
	}
	if !blank(q.Text) {
		add(`has_words(c.title || ' ' || coalesce(p.title, ''), ?)`, q.Text)
	}
	if q.Library != 0 {
		add(`c.library_id = ?`, q.Library)
	}
	if q.Artist != 0 {
		add(`c.parent_id = ?`, q.Artist)
	}
	if q.Genre != "" {
		names, err := s.genreTags(ctx, q.Genre)
		if err != nil {
			return nil, err
		}
		add(`c.id IN (SELECT container_id FROM container_items WHERE item_id IN (`+itemsOfGenre+`))`, names)
	}
	if q.Starred || q.Order == StarredAlbums {
		add(`s.starred_at IS NOT NULL`)
	}
	if q.From != 0 {
		having, args = append(having, `album_year >= ?`), append(args, q.From)
	}
	if q.To != 0 {
		having, args = append(having, `album_year BETWEEN 1 AND ?`), append(args, q.To)
	}
	if q.Order == MostPlayedAlbums || q.Order == LastPlayedAlbums {
		having = append(having, `all_plays > 0`)
	}
	limit, offset := q.Page.args()
	return query(ctx, s.db, func(rows *sql.Rows, a *MusicAlbum) error {
		var ms, added, starred, played int64
		var genres string
		if err := rows.Scan(&a.ID, &a.LibraryID, &a.ParentID, &a.Kind, &a.Title, &a.ParentTitle, &a.Songs, &ms, &a.Year, &added, &genres, &starred, &a.Plays, &played); err != nil {
			return err
		}
		a.Duration, a.Added, a.Starred, a.Played = time.Duration(ms)*time.Millisecond, time.Unix(added, 0), unixTime(starred), unixTime(played)
		var tags []string
		if err := json.Unmarshal([]byte(genres), &tags); err != nil {
			return err
		}
		a.Genres = media.Genres(strings.Join(tags, ";"))
		return nil
	}, `SELECT c.id, c.library_id, coalesce(c.parent_id, 0), c.kind, c.title, coalesce(p.title, ''),
			count(*), sum(i.duration_ms), max(i.year) album_year, min(i.added_at) first_added,
			json_group_array(DISTINCT coalesce((SELECT genre FROM files WHERE item_id = i.id AND missing_since IS NULL AND error = ''), '')),
			coalesce(s.starred_at, 0), coalesce(sum(w.plays), 0) all_plays, coalesce(max(w.played_at), 0) last_played
		FROM containers c JOIN libraries l ON l.id = c.library_id AND l.kind = 'music'
			LEFT JOIN containers p ON p.id = c.parent_id
			JOIN container_items ci ON ci.container_id = c.id JOIN visible_items i ON i.id = ci.item_id
			LEFT JOIN container_stars s ON s.container_id = c.id AND s.user_id = ?1
			LEFT JOIN watch_state w ON w.item_id = i.id AND w.user_id = ?1
		WHERE `+strings.Join(where, " AND ")+` GROUP BY c.id HAVING `+strings.Join(having, " AND ")+`
		ORDER BY `+albumOrders[q.Order]+`, c.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

// MusicArtist is an artist with something that can be played now.
type MusicArtist struct {
	Container
	Albums  int
	Loose   bool      // whether there are songs that aren't in an album
	Starred time.Time // zero if it isn't
}

// ArtistQuery chooses artists. Its zero value is for all of them.
type ArtistQuery struct {
	ID      int64  // only this one
	Text    string // that the name has to match
	Library int64
	Starred bool
	Page    Page
}

// Artists returns the artists that q chooses, by name. Those with a star come
// newest first, if they're what's asked for.
func (s *Store) Artists(ctx context.Context, userID int64, q ArtistQuery) ([]MusicArtist, error) {
	where, order, args := []string{`c.kind = 'artist'`}, `c.title COLLATE NOCASE`, []any{userID}
	add := func(condition string, values ...any) { where, args = append(where, condition), append(args, values...) }
	if q.ID != 0 {
		add(`c.id = ?`, q.ID)
	}
	if !blank(q.Text) {
		add(`has_words(c.title, ?)`, q.Text)
	}
	if q.Library != 0 {
		add(`c.library_id = ?`, q.Library)
	}
	if q.Starred {
		add(`s.starred_at IS NOT NULL`)
		order = `s.starred_at DESC`
	}
	limit, offset := q.Page.args()
	return query(ctx, s.db, func(rows *sql.Rows, a *MusicArtist) error {
		var starred int64
		err := rows.Scan(&a.ID, &a.LibraryID, &a.Kind, &a.Title, &a.Albums, &a.Loose, &starred)
		a.Starred = unixTime(starred)
		return err
	}, `SELECT c.id, c.library_id, c.kind, c.title,
			(SELECT count(*) FROM containers al WHERE al.parent_id = c.id AND al.kind = 'album' AND EXISTS `+hasSong("al.id")+`) albums,
			EXISTS `+hasSong("c.id")+` loose, coalesce(s.starred_at, 0)
		FROM containers c JOIN libraries l ON l.id = c.library_id AND l.kind = 'music'
			LEFT JOIN container_stars s ON s.container_id = c.id AND s.user_id = ?1
		WHERE `+strings.Join(where, " AND ")+` AND (albums > 0 OR loose) ORDER BY `+order+`, c.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

func hasSong(container string) string {
	return `(SELECT 1 FROM container_items ci JOIN visible_items i ON i.id = ci.item_id WHERE ci.container_id = ` + container + `)`
}

// SetStars gives things a star on behalf of a user, or takes it away. It does
// all of them or, if one isn't there, none.
func (s *Store) SetStars(ctx context.Context, userID int64, items, containers []int64, on bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, of := range []struct {
			ids         []int64
			remove, add string
		}{
			{
				items, `DELETE FROM item_stars WHERE user_id = ? AND item_id = ?`,
				// It keeps the date that it has, if it had one already.
				`INSERT INTO item_stars (user_id, item_id, starred_at)
					SELECT ?, id, ? FROM visible_items WHERE id = ? ON CONFLICT DO UPDATE SET starred_at = starred_at`,
			},
			{
				containers, `DELETE FROM container_stars WHERE user_id = ? AND container_id = ?`,
				`INSERT INTO container_stars (user_id, container_id, starred_at)
					SELECT ?, id, ? FROM containers WHERE id = ? ON CONFLICT DO UPDATE SET starred_at = starred_at`,
			},
		} {
			for _, id := range of.ids {
				if !on {
					if _, err := tx.ExecContext(ctx, of.remove, userID, id); err != nil {
						return err
					}
					continue
				}
				result, err := tx.ExecContext(ctx, of.add, userID, time.Now().Unix(), id)
				if err != nil {
					return err
				}
				if n, err := result.RowsAffected(); err != nil || n == 0 {
					return errors.Join(err, ErrNotFound)
				}
			}
		}
		return nil
	})
}

// StarredItems returns which of some items a user gave a star.
func (s *Store) StarredItems(ctx context.Context, userID int64, items []int64) (map[int64]bool, error) {
	ids, err := list(items)
	if err != nil {
		return nil, err
	}
	found, err := query(ctx, s.db, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) },
		`SELECT item_id FROM item_stars WHERE user_id = ? AND item_id IN (SELECT value FROM json_each(?))`, userID, ids)
	starred := map[int64]bool{}
	for _, id := range found {
		starred[id] = true
	}
	return starred, err
}

// ContainerStarred reports whether a user gave a container a star.
func (s *Store) ContainerStarred(ctx context.Context, userID, id int64) (starred bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM container_stars WHERE user_id = ? AND container_id = ?)`, userID, id).Scan(&starred)
	return starred, err
}

// PlayQueue is what a user was playing in an app.
type PlayQueue struct {
	Songs    []Song
	Current  int           // the index of the one that was playing
	Position time.Duration // how far into it
	Changed  time.Time
	By       string // what the app calls itself
}

// PlayQueue returns the queue that a user saved last. Without one, it fails
// with ErrNotFound. Songs that can't be played now are left out.
func (s *Store) PlayQueue(ctx context.Context, userID int64) (q PlayQueue, err error) {
	var current, ms, changed int64
	var there bool
	err = s.db.QueryRowContext(ctx, `SELECT position_ms, changed_at, changed_by, (SELECT count(*) FROM play_queue_items e JOIN visible_items i ON i.id = e.item_id
			WHERE e.user_id = q.user_id AND e.place < q.current),
		EXISTS (SELECT 1 FROM play_queue_items e JOIN visible_items i ON i.id = e.item_id WHERE e.user_id = q.user_id AND e.place = q.current)
		FROM play_queues q WHERE user_id = ?`, userID).Scan(&ms, &changed, &q.By, &current, &there)
	if errors.Is(err, sql.ErrNoRows) {
		return q, ErrNotFound
	}
	if err != nil {
		return q, err
	}
	if q.Songs, err = s.songs(ctx, userID, `JOIN play_queue_items e ON e.item_id = i.id AND e.user_id = ?1 ORDER BY e.place`); err != nil {
		return q, err
	}
	q.Changed = time.Unix(changed, 0)
	q.Current = max(0, min(int(current), len(q.Songs)-1))
	if there { // or else the position belongs to something that isn't
		q.Position = time.Duration(ms) * time.Millisecond
	}
	return q, nil
}

// SavePlayQueue replaces the queue that a user saved last. Without any items
// there's none any more. Items that can't be played now are left out. current
// is an index in items.
func (s *Store) SavePlayQueue(ctx context.Context, userID int64, items []int64, current int, position time.Duration, by string) error {
	if len(items) > MaxEntries {
		return ErrFull
	}
	ids, err := list(items)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM play_queues WHERE user_id = ?`, userID); err != nil || len(items) == 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO play_queues (user_id, current, position_ms, changed_at, changed_by) VALUES (?, ?, ?, ?, ?)`,
			userID, current, position.Milliseconds(), time.Now().Unix(), by); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO play_queue_items (user_id, place, item_id)
			SELECT ?, e.key, i.id FROM json_each(?) e JOIN visible_items i ON i.id = e.value`, userID, ids)
		return err
	})
}

// PlaylistEdit is a change to the songs in a playlist, as an app sees them. It
// only knows of songs that can be played now, and the rest stays as it is.
type PlaylistEdit struct {
	Name   *string
	Shared *bool
	// Remove has the indexes of songs, and Add the items to put at the end.
	Remove []int
	Add    []int64
	// Replace means that Add takes the place of every song that's there.
	Replace bool
}

// MakePlaylist makes a playlist with songs in it, and returns its ID.
func (s *Store) MakePlaylist(ctx context.Context, userID int64, name string, items []int64) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := addPlaylist(ctx, tx, userID, name, &id); err != nil {
			return err
		}
		return editSongs(ctx, tx, id, PlaylistEdit{Add: items})
	})
	return id, err
}

// EditPlaylist changes a playlist, all at once or not at all. It fails with
// ErrNotFound unless it's the user's own.
func (s *Store) EditPlaylist(ctx context.Context, userID, id int64, e PlaylistEdit) error {
	return s.changePlaylist(ctx, id, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE playlists SET name = coalesce(?, name), shared = coalesce(?, shared) WHERE id = ? AND user_id = ?`,
			e.Name, e.Shared, id, userID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		return editSongs(ctx, tx, id, e)
	})
}

func editSongs(ctx context.Context, tx *sql.Tx, id int64, e PlaylistEdit) error {
	if len(e.Remove) == 0 && len(e.Add) == 0 && !e.Replace {
		return nil
	}
	type entry struct {
		id, item int64
		song     bool // that apps can see
	}
	old, err := query(ctx, tx, func(rows *sql.Rows, e *entry) error { return rows.Scan(&e.id, &e.item, &e.song) }, `
		SELECT e.id, e.item_id, EXISTS (SELECT 1 FROM visible_items i JOIN libraries l ON l.id = i.library_id AND l.kind = 'music' WHERE i.id = e.item_id)
		FROM playlist_items e WHERE e.playlist_id = ? ORDER BY e.position, e.id`, id)
	if err != nil {
		return err
	}
	ids, err := list(e.Add)
	if err != nil {
		return err
	}
	add, err := query(ctx, tx, func(rows *sql.Rows, e *entry) error { e.song = true; return rows.Scan(&e.item) }, `
		SELECT i.id FROM json_each(?) e JOIN visible_items i ON i.id = e.value JOIN libraries l ON l.id = i.library_id AND l.kind = 'music' ORDER BY e.key`, ids)
	if err != nil {
		return err
	}
	var entries []entry
	index := 0
	for _, o := range old {
		switch {
		case !o.song:
			entries = append(entries, o) // which keeps its place, more or less
			continue
		case e.Replace && len(add) > 0:
			entries, add = append(entries, add[0]), add[1:]
		case !e.Replace && !slices.Contains(e.Remove, index):
			entries = append(entries, o)
		}
		index++
	}
	entries = append(entries, add...)
	if len(entries) > MaxEntries {
		return ErrFull
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE playlist_id = ?`, id); err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO playlist_items (id, playlist_id, item_id, position) VALUES (nullif(?, 0), ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for i, o := range entries {
		if _, err := insert.ExecContext(ctx, o.id, id, o.item, i+1); err != nil { // one that stays keeps its ID
			return err
		}
	}
	return nil
}

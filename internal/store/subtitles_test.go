package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// Files with subtitles that have gone are forgotten, down to the last, and those
// that are still there keep their IDs. Other films' aren't touched.
func TestSaveSubtitles(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/films", media.Videos)
	var films []int64
	for _, name := range []string{"a.mkv", "b.mkv"} {
		var id int64
		if err := s.db.QueryRowContext(t.Context(), `INSERT INTO files (library_id, path, size, mtime_ns, fingerprint, scan_version) VALUES (?, ?, 1, 1, ?, 1) RETURNING id`, lib.ID, name, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		films = append(films, id)
	}
	save := func(film int64, paths ...string) (ids []int64) {
		t.Helper()
		var list []media.Subtitle
		for _, p := range paths {
			list = append(list, media.Subtitle{Path: p, Codec: "subrip"})
		}
		if err := s.write(t.Context(), func(tx *sql.Tx) error { return saveSubtitles(t.Context(), tx, film, list) }); err != nil {
			t.Fatal(err)
		}
		ids, err := query(t.Context(), s.db, func(rows *sql.Rows, id *int64) error { return rows.Scan(id) }, `SELECT id FROM subtitles WHERE file_id = ? ORDER BY path`, film)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	other := save(films[1], "b.srt")
	all := save(films[0], "a.de.srt", "a.en.srt", "a.fr.srt")
	if left := save(films[0], "a.de.srt", "a.fr.srt"); len(all) != 3 || !slices.Equal(left, []int64{all[0], all[2]}) {
		t.Errorf("of %d, %d are left", all, left)
	}
	if left := save(films[0]); len(left) != 0 {
		t.Errorf("%d are left of none", left)
	}
	if left := save(films[1], "b.srt"); !slices.Equal(left, other) {
		t.Errorf("another film's were %d, and are %d", other, left)
	}
}

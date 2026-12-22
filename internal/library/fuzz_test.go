package library

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

func FuzzDescribe(f *testing.F) {
	f.Add("Artist/Album (2001)/01 Song.mp3", "Title\x00", "1/12", "2001-02-03", "a;b", int64(1))
	f.Add("Show/Season 1/Show.S01E02.\xff.mkv", "", "x", "", "", int64(-1))
	f.Add("The.Film.2019.1080p.mkv", "", "", "0000", ";", int64(1)<<62)
	f.Fuzz(func(t *testing.T, file, title, track, date, genre string, modTime int64) {
		if file == "" || !filepath.IsLocal(filepath.FromSlash(file)) {
			return
		}
		info := &media.Info{Tags: map[string]string{"title": title, "artist": title, "album": genre, "track": track, "disc": track, "date": date, "genre": genre}}
		for _, kind := range []media.LibraryKind{media.Videos, media.Music, media.Photos} {
			d := Describe(kind, file, modTime, info, store.Edits{})
			if _, err := json.Marshal(d); err != nil {
				t.Error(err)
			}
			if !utf8.ValidString(d.Title) || strings.ContainsFunc(d.Title, unicode.IsControl) {
				t.Errorf("%q is called %q", file, d.Title)
			}
		}
	})
}

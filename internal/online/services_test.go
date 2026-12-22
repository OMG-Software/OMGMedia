package online

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// No title may do anything in a search but be looked for.
func TestTerm(t *testing.T) {
	for name, want := range map[string]string{
		"Abbey Road":                           `abbey road`,
		"AC/DC":                                `ac\/dc`,
		`a) OR artist:(b "c" \`:                `a\) or artist\:\(b \"c\" \\`,
		"x AND NOT y TO z":                     `x and not y to z`,
		"[2001 TO 2003] ~1 ^2 *? {a} +b -c !d": `\[2001 to 2003\] \~1 \^2 \*\? \{a\} \+b \-c \!d`,
		"a && b || c":                          `a \&\& b \|\| c`,
		"Ágætis\tbyrjun\x00":                   `ágætis byrjun`,
	} {
		if got := term(name); got != want {
			t.Errorf("%q became %q, want %q", name, got, want)
		}
	}
}

func TestSearches(t *testing.T) {
	u := albumSearch(want(album("The Beatles", "Abbey Road (2019 Remaster)", 0)))
	if q := u.Query().Get("query"); q != "releasegroup:(abbey road) AND artist:(the beatles)" {
		t.Errorf("got %q", q)
	}
	u = filmSearch(want(film("A & B=C", 2001)), apiKey{strings.Repeat("a", 32)}, 2001)
	if q := u.Query(); q.Get("query") != "A & B=C" || q.Get("primary_release_year") != "2001" || q.Get("api_key") == "" {
		t.Errorf("got %v", q)
	}
	token := apiKey{"aaaaaaaaaa.bbbbbbbbbb.cccccccccc"}
	if u = filmSearch(want(film("A", 0)), token, 0); u.Query().Has("api_key") || u.Query().Has("primary_release_year") || token.token() == "" {
		t.Errorf("got %v", u.Query())
	}
}

// musicbrainz.json is what the real one said about a well-known album, cut down
// to what we read. Its data is in the public domain.
func TestReadAlbums(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "musicbrainz.json"))
	if err != nil {
		t.Fatal(err)
	}
	all, err := readAlbums(data)
	if err != nil {
		t.Fatal(err)
	}
	c, v := choose(want(album("Beatles", "Abbey Road (Remastered)", 2009)), all)
	if v != certain || c.picture != "https://coverartarchive.org/release-group/9162580e-5df4-32de-80cc-f45a8d8a9b1d/front-1200" {
		t.Errorf("got %+v, %v", c, v)
	}
}

// The others' answers may not be copied, so these are made up.
func TestReadSeries(t *testing.T) {
	all, err := readSeries([]byte(`[
		{"score":1.2,"show":{"id":1,"name":"Harbour","premiered":"2010-01-20","network":{"country":{"code":"GB"}},"webChannel":null,"image":{"medium":"https://static.tvmaze.com/m.jpg","original":"https://static.tvmaze.com/o.jpg"}}},
		{"score":0.8,"show":{"id":2,"name":"Harbour Lights","premiered":null,"network":null,"webChannel":{"country":null},"image":null}}]`))
	if err != nil || len(all) != 2 || all[0].picture != "https://static.tvmaze.com/o.jpg" || all[0].year != 2010 || all[0].country != "GB" || all[1].picture != "" {
		t.Errorf("got %+v, %v", all, err)
	}
}

func TestReadFilms(t *testing.T) {
	all, err := readFilms([]byte(`{"page":1,"results":[
		{"id":1,"title":"Some Film","original_title":"Un Film","release_date":"2001-02-03","poster_path":"/abc.jpg","adult":false},
		{"id":2,"title":"Some Film","release_date":"","poster_path":"/../../etc/passwd"},
		{"id":3,"title":"Some Film","release_date":"2001-01-01","poster_path":"/x.jpg","adult":true}],"total_pages":1,"total_results":3}`))
	if err != nil || len(all) != 2 || all[0].picture != "https://image.tmdb.org/t/p/w780/abc.jpg" || all[1].picture != "" {
		t.Errorf("got %+v, %v", all, err)
	}
	if c, v := choose(want(film("Un film", 2001)), all); v != certain || c.year != 2001 {
		t.Errorf("got %+v, %v", c, v)
	}
}

func TestNonsense(t *testing.T) {
	for _, answer := range []string{"", "null", "{}", "[]", "<html>", `{"results":3}`, `[{"show":3}]`} {
		if _, err := readAlbums([]byte(answer)); err == nil {
			t.Errorf("%q is a list of albums", answer)
		}
		if _, err := readFilms([]byte(answer)); err == nil {
			t.Errorf("%q is a list of films", answer)
		}
		if _, err := readSeries([]byte(answer)); err == nil && answer != "[]" {
			t.Errorf("%q is a list of series", answer)
		}
	}
}

func TestKeyFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tmdb.key")
	if k, err := loadKey(file); err != nil || k != (apiKey{}) {
		t.Error(k, err)
	}
	for _, text := range []string{strings.Repeat("0a", 16), "eyJhbGciOi.eyJhdWQiOiI.abc-_123456"} {
		k, ok := readKey(" " + text + "\n")
		if !ok {
			t.Fatalf("%q isn't a key", text)
		}
		if err := saveKey(file, k); err != nil {
			t.Fatal(err)
		}
		if got, err := loadKey(file); err != nil || got.secret != text {
			t.Error(got.secret, err)
		}
		stat, err := os.Stat(file)
		if err != nil || runtime.GOOS != "windows" && stat.Mode().Perm() != 0o600 {
			t.Error(stat.Mode(), err)
		}
	}
	for _, text := range []string{"", "hello", strings.Repeat("0", 31), "a.b.c", "x\r\nHost: y", strings.Repeat("a", 700) + "." + strings.Repeat("a", 700) + "." + strings.Repeat("a", 700)} {
		if _, ok := readKey(text); ok {
			t.Errorf("%q is a key", text)
		}
	}
	if err := os.WriteFile(file, []byte("a secret that's damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKey(file); err == nil || strings.Contains(err.Error(), "damaged") {
		t.Errorf("got %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil || len(entries) != 1 {
		t.Error("something was left behind:", entries, err)
	}
}

// check looks at what a parser made of anything at all.
func check(t *testing.T, s *service, all []candidate, err error) {
	if err != nil && all != nil {
		t.Error("there's an error, and an answer")
	}
	for _, q := range []store.OnlineQuestion{film("Some Film", 2001), series("Harbour"), album("Someone", "Songs", 0)} {
		if c, v := choose(want(q), all); v == certain && !slices.ContainsFunc(all, func(o candidate) bool { return o.picture == c.picture }) {
			t.Error("chose something that isn't there")
		}
	}
	if s != tvMaze { // whose addresses are checked when they're used
		for _, c := range all {
			if c.picture != "" && !s.serves(new(at(t, c.picture))) {
				t.Errorf("a picture at %q", c.picture)
			}
		}
	}
}

func FuzzReadAlbums(f *testing.F) {
	f.Add([]byte(`{"release-groups":[{"id":"9162580e-5df4-32de-80cc-f45a8d8a9b1d","title":"Songs","first-release-date":"1969","primary-type":"Album","artist-credit":[{"name":"Someone","joinphrase":" & ","artist":{"name":"Someone","aliases":[{"name":"S"}]}}]}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		all, err := readAlbums(data)
		check(t, coverArt, all, err)
	})
}

func FuzzReadSeries(f *testing.F) {
	f.Add([]byte(`[{"show":{"name":"Harbour","premiered":"2010-01-20","network":{"country":{"code":"GB"}},"image":{"original":"https://static.tvmaze.com/o.jpg"}}}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		all, err := readSeries(data)
		check(t, tvMaze, all, err)
	})
}

func FuzzReadFilms(f *testing.F) {
	f.Add([]byte(`{"results":[{"title":"Some Film","original_title":"Un Film","release_date":"2001-02-03","poster_path":"/abc.jpg"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		all, err := readFilms(data)
		check(t, tmdb, all, err)
	})
}

// A title can come from anyone's file.
func FuzzNames(f *testing.F) {
	for _, name := range []string{"The Matrix", "Matrix, The", `a) OR (b`, "Songs (Deluxe) [Disc 1]", "Harbour (UK)", "東京物語", "\xff\\"} {
		f.Add(name, name)
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		if same(a, b) != same(b, a) {
			t.Error("it depends on the order")
		}
		if plain(a) != "" && same(a, a) != 2 {
			t.Error("it isn't the same as itself")
		}
		// Outside a pair of a backslash and what follows, there's nothing special.
		text := term(a)
		for i := 0; i < len(text); i++ {
			if text[i] == '\\' {
				if i++; i == len(text) {
					t.Fatalf("%q ends in a backslash", text)
				}
				continue
			}
			if strings.IndexByte("+-&|!(){}[]^\"~*?:/", text[i]) >= 0 {
				t.Fatalf("%q isn't safe", text)
			}
		}
		for _, kind := range []store.OnlineKind{store.OnlineAlbum, store.OnlineFilm, store.OnlineSeries} {
			key(store.OnlineSubject{Kind: kind, Artist: b, Title: a})
			want(store.OnlineQuestion{Kind: kind, Artist: b, Title: a})
		}
		withoutEdition(a)
	})
}

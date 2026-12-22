package subsonic

import (
	"cmp"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	mostAlbums = 500 // as the API says
	maxQuery   = 200
	mostFound  = 10_000 // which it doesn't limit, and apps ask for a lot to keep a copy
)

// articles are left out when sorting, as internal/library does.
var articles = []string{"The", "A", "An"}

func (s *Server) ping(http.ResponseWriter, *request) (*response, error) { return &response{}, nil }

func (s *Server) license(http.ResponseWriter, *request) (*response, error) {
	return &response{License: &license{true}}, nil // it's free
}

// extensions lists what we have of OpenSubsonic beyond the Subsonic API.
func (s *Server) extensions() *response {
	names := []string{"apiKeyAuthentication", "formPost", "indexBasedQueue"}
	if len(s.Convert.Outputs(false)) > 0 {
		names = append(names, "transcodeOffset")
	}
	return &response{OpenSubsonicExtensions: each(names, func(n string) extension { return extension{n, []int{1}} })}
}

// musicLibraries returns the libraries that apps can see.
func (s *Server) musicLibraries(r *request) ([]store.Library, error) {
	all, err := s.Store.Libraries(r.Context())
	return slices.DeleteFunc(all, func(l store.Library) bool { return l.Kind != media.Music }), err
}

func (s *Server) musicFolders(_ http.ResponseWriter, r *request) (*response, error) {
	all, err := s.musicLibraries(r)
	return &response{MusicFolders: &musicFolders{each(all, func(l store.Library) musicFolder { return musicFolder{l.ID, l.Name} })}}, err
}

// root returns the outermost folder of a library, if there's anything in it.
func (s *Server) root(r *request, library int64) (store.Container, error) {
	all, err := s.Store.Containers(r.Context(), library, store.Folder, store.Page{Limit: 1})
	if err == nil && len(all) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return store.Container{}, err
	}
	return all[0], nil
}

// inFolder returns what's directly in a container.
func (s *Server) inFolder(r *request, id int64) ([]store.Container, []store.Song, error) {
	folders, err := s.Store.Children(r.Context(), id, store.Page{})
	if err != nil {
		return nil, nil, err
	}
	songs, err := s.Store.SongsIn(r.Context(), r.User.ID, id)
	return folders, songs, err
}

// indexes lists the outermost folders, by letter. The API calls them artists.
func (s *Server) indexes(_ http.ResponseWriter, r *request) (*response, error) {
	want, err := r.library()
	if err != nil {
		return nil, err
	}
	libraries, err := s.musicLibraries(r)
	if err != nil {
		return nil, err
	}
	// What users change about songs doesn't show in the files, so apps always
	// have to look again.
	out := &indexes{IgnoredArticles: strings.Join(articles, " "), LastModified: time.Now().UnixMilli(), Child: []child{}}
	var all []artist
	for _, l := range libraries {
		if want != 0 && l.ID != want {
			continue
		}
		root, err := s.root(r, l.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue // it's empty
		}
		if err != nil {
			return nil, err
		}
		folders, songs, err := s.inFolder(r, root.ID)
		if err != nil {
			return nil, err
		}
		for _, f := range folders {
			all = append(all, artist{ID: container(f.ID).String(), Name: f.Title})
		}
		out.Child = append(out.Child, each(songs, toSong)...)
	}
	out.Index = byLetter(all)
	return &response{Indexes: out}, nil
}

// byLetter sorts artists under the letters that they start with.
func byLetter(all []artist) []index {
	key := func(a artist) string {
		for _, article := range articles {
			if rest, ok := strings.CutPrefix(strings.ToLower(a.Name), strings.ToLower(article)+" "); ok && rest != "" {
				return rest
			}
		}
		return strings.ToLower(a.Name)
	}
	slices.SortStableFunc(all, func(a, b artist) int { return strings.Compare(key(a), key(b)) })
	letters := map[string][]artist{}
	for _, a := range all {
		letter := "#"
		if first, _ := utf8.DecodeRuneInString(key(a)); unicode.IsLetter(first) {
			letter = string(unicode.ToUpper(first))
		}
		letters[letter] = append(letters[letter], a)
	}
	out := []index{}
	for letter, its := range letters {
		out = append(out, index{letter, its})
	}
	slices.SortFunc(out, func(a, b index) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// folder returns what's in any container, or in a library.
func (s *Server) folder(_ http.ResponseWriter, r *request) (*response, error) {
	var c store.Container
	var name string
	if library, ok := number(r.params.Get("id")); ok {
		l, err := s.Store.Library(r.Context(), library)
		if err != nil || l.Kind != media.Music {
			return nil, errors.Join(err, store.ErrNotFound)
		}
		if c, err = s.root(r, library); err != nil {
			return nil, err
		}
		name = l.Name // as the folder itself only has a made-up one
	} else {
		id, err := r.id("id", 'c')
		if err != nil {
			return nil, err
		}
		if c, err = s.musicContainer(r, id.key); err != nil {
			return nil, err
		}
	}
	folders, songs, err := s.inFolder(r, c.ID)
	if err != nil {
		return nil, err
	}
	d := &directory{ID: container(c.ID).String(), Parent: container(c.ParentID).String(), Name: cmp.Or(name, c.Title), Child: each(folders, toContainer)}
	d.Child = append(d.Child, each(songs, func(s store.Song) child {
		b := toSong(s)
		b.Parent = d.ID // it can be in an album too
		return b
	})...)
	return &response{Directory: d}, nil
}

// musicContainer returns a container in one of the libraries that apps can see.
func (s *Server) musicContainer(r *request, id int64) (store.Container, error) {
	c, err := s.Store.Container(r.Context(), id)
	if err != nil {
		return c, err
	}
	l, err := s.Store.Library(r.Context(), c.LibraryID)
	if err == nil && l.Kind != media.Music {
		err = store.ErrNotFound
	}
	return c, err
}

func (s *Server) genres(_ http.ResponseWriter, r *request) (*response, error) {
	all, err := s.Store.Genres(r.Context())
	return &response{Genres: &genres{each(all, func(g store.Genre) genre { return genre{g.Songs, g.Albums, g.Name} })}}, err
}

func (s *Server) artists(_ http.ResponseWriter, r *request) (*response, error) {
	library, err := r.library()
	if err != nil {
		return nil, err
	}
	all, err := s.Store.Artists(r.Context(), r.User.ID, store.ArtistQuery{Library: library})
	return &response{Artists: &artists{strings.Join(articles, " "), byLetter(each(all, toArtist))}}, err
}

// oneArtist finds an artist by the ID of its container.
func (s *Server) oneArtist(r *request, id int64) (store.MusicArtist, error) {
	all, err := s.Store.Artists(r.Context(), r.User.ID, store.ArtistQuery{ID: id})
	if err == nil && len(all) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return store.MusicArtist{}, err
	}
	return all[0], nil
}

func (s *Server) artist(_ http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'c')
	if err != nil {
		return nil, err
	}
	a, err := s.oneArtist(r, id.key)
	if err != nil {
		return nil, err
	}
	albums, err := s.Store.Albums(r.Context(), r.User.ID, store.AlbumQuery{Artist: a.ID, Order: store.AlbumsByYear})
	if err != nil {
		return nil, err
	}
	out := toArtist(a)
	out.Album = each(albums, toAlbum)
	if a.Loose {
		loose, err := s.loose(r, a)
		if err != nil {
			return nil, err
		}
		loose.Song = nil
		out.Album = append(out.Album, loose)
	}
	return &response{Artist: &out}, nil
}

// loose makes an album of the songs of an artist that aren't in one. Without
// it, many apps would never show them.
func (s *Server) loose(r *request, a store.MusicArtist) (album, error) {
	songs, err := s.Store.SongsIn(r.Context(), r.User.ID, a.ID)
	if err != nil || len(songs) == 0 {
		return album{}, errors.Join(err, store.ErrNotFound)
	}
	out := album{
		ID: objectID{'s', a.ID}.String(), Name: noAlbum, Artist: a.Title, ArtistID: container(a.ID).String(), CoverArt: objectID{'s', a.ID}.String(),
		SongCount: len(songs), DisplayArtist: a.Title, Genres: []named{}, Artists: []artistRef{{container(a.ID).String(), a.Title}},
	}
	created := songs[0].Added
	var length time.Duration
	for _, song := range songs {
		length += song.Duration
		out.PlayCount += song.Plays
		if song.Added.Before(created) {
			created = song.Added
		}
	}
	out.Duration, out.Created, out.Song = int(length.Seconds()), at(created), each(songs, toSong)
	return out, nil
}

func (s *Server) album(_ http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'c', 's')
	if err != nil {
		return nil, err
	}
	if id.what == 's' {
		a, err := s.oneArtist(r, id.key)
		if err != nil {
			return nil, err
		}
		out, err := s.loose(r, a)
		return &response{Album: &out}, err
	}
	found, err := s.Store.Albums(r.Context(), r.User.ID, store.AlbumQuery{ID: id.key})
	if err != nil || len(found) == 0 {
		return nil, errors.Join(err, store.ErrNotFound)
	}
	songs, err := s.Store.SongsIn(r.Context(), r.User.ID, id.key)
	out := toAlbum(found[0])
	out.Song = each(songs, toSong)
	return &response{Album: &out}, err
}

func (s *Server) song(_ http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'i')
	if err != nil {
		return nil, err
	}
	found, err := s.Store.Song(r.Context(), r.User.ID, id.key)
	if err != nil {
		return nil, err
	}
	out := toSong(found)
	return &response{Song: &out}, nil
}

// albumQuery reads what getAlbumList and getAlbumList2 have in common.
func (s *Server) albumQuery(r *request) (q store.AlbumQuery, some bool, err error) {
	orders := map[string]store.AlbumOrder{
		"random": store.RandomAlbums, "newest": store.NewestAlbums, "frequent": store.MostPlayedAlbums, "recent": store.LastPlayedAlbums,
		"alphabeticalByName": store.AlbumsByTitle, "alphabeticalByArtist": store.AlbumsByArtist, "starred": store.StarredAlbums,
		"byYear": store.AlbumsByYear, "byGenre": store.AlbumsByTitle,
	}
	kind := r.params.Get("type")
	order, ok := orders[kind]
	if !ok && kind != "highest" { // for which there's nothing, without ratings
		return q, false, missing("type")
	}
	q.Order = order
	if q.Page, err = r.page("size", "offset", 10, mostAlbums); err != nil {
		return q, false, err
	}
	if q.Library, err = r.library(); err != nil {
		return q, false, err
	}
	switch kind {
	case "byYear":
		for _, name := range []string{"fromYear", "toYear"} {
			if r.params.Get(name) == "" {
				return q, false, missing(name)
			}
		}
		if q.From, q.To, err = r.years(); q.From > q.To {
			q.From, q.To, q.Order = q.To, q.From, store.AlbumsByYearDown
		}
		q.To = max(q.To, 1) // as 0 would be no limit
	case "byGenre":
		if q.Genre = r.params.Get("genre"); q.Genre == "" {
			return q, false, missing("genre")
		}
	}
	return q, ok && q.Page.Limit > 0, err
}

func (r *request) years() (from, to int, err error) {
	if from, err = r.count("fromYear", 0); err == nil {
		to, err = r.count("toYear", 0)
	}
	return from, to, err
}

func (s *Server) albumsAsked(r *request) ([]store.MusicAlbum, error) {
	q, some, err := s.albumQuery(r)
	if err != nil || !some {
		return nil, err
	}
	return s.Store.Albums(r.Context(), r.User.ID, q)
}

func (s *Server) albumList(_ http.ResponseWriter, r *request) (*response, error) {
	all, err := s.albumsAsked(r)
	return &response{AlbumList: &albumList{each(all, toFolder)}}, err
}

func (s *Server) albumList2(_ http.ResponseWriter, r *request) (*response, error) {
	all, err := s.albumsAsked(r)
	return &response{AlbumList2: &albumList2{each(all, toAlbum)}}, err
}

func (s *Server) randomSongs(_ http.ResponseWriter, r *request) (*response, error) {
	q := store.SongQuery{InRandom: true, Genre: r.params.Get("genre")}
	var err error
	if q.Page, err = r.page("size", "", 10, mostAlbums); err != nil {
		return nil, err
	}
	if q.From, q.To, err = r.years(); err != nil {
		return nil, err
	}
	if q.Library, err = r.library(); err != nil {
		return nil, err
	}
	all, err := s.songs(r, q)
	return &response{RandomSongs: &songs{all}}, err
}

func (s *Server) songsByGenre(_ http.ResponseWriter, r *request) (*response, error) {
	q := store.SongQuery{Genre: r.params.Get("genre")}
	if q.Genre == "" {
		return nil, missing("genre")
	}
	var err error
	if q.Page, err = r.page("count", "offset", 10, mostAlbums); err != nil {
		return nil, err
	}
	if q.Library, err = r.library(); err != nil {
		return nil, err
	}
	all, err := s.songs(r, q)
	return &response{SongsByGenre: &songs{all}}, err
}

// songs finds songs. A limit of 0 means none here, unlike in the store.
func (s *Server) songs(r *request, q store.SongQuery) ([]child, error) {
	if q.Page.Limit == 0 {
		return []child{}, nil
	}
	all, err := s.Store.Songs(r.Context(), r.User.ID, q)
	return each(all, toSong), err
}

// find answers a search, or returns what has a star.
func (s *Server) find(r *request, starred bool) (artists []store.MusicArtist, albums []store.MusicAlbum, songs []child, err error) {
	library, err := r.library()
	if err != nil {
		return nil, nil, nil, err
	}
	text := r.params.Get("query")
	pages := map[string]store.Page{"artist": {}, "album": {}, "song": {}}
	if !starred {
		if !r.params.Has("query") {
			return nil, nil, nil, missing("query")
		}
		if len(text) > maxQuery {
			return nil, nil, nil, problem(codeGeneric, "That's too much to search for.")
		}
		for name := range pages {
			if pages[name], err = r.page(name+"Count", name+"Offset", 20, mostFound); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	ctx, who := r.Context(), r.User.ID
	if starred || pages["artist"].Limit > 0 {
		if artists, err = s.Store.Artists(ctx, who, store.ArtistQuery{Text: text, Library: library, Starred: starred, Page: pages["artist"]}); err != nil {
			return nil, nil, nil, err
		}
	}
	if starred || pages["album"].Limit > 0 {
		q := store.AlbumQuery{Text: text, Library: library, Page: pages["album"]}
		if starred {
			q.Order = store.StarredAlbums
		}
		if albums, err = s.Store.Albums(ctx, who, q); err != nil {
			return nil, nil, nil, err
		}
	}
	songs = []child{}
	if starred || pages["song"].Limit > 0 {
		var all []store.Song
		all, err = s.Store.Songs(ctx, who, store.SongQuery{Text: text, Library: library, Starred: starred, Page: pages["song"]})
		songs = each(all, toSong)
	}
	return artists, albums, songs, err
}

func (s *Server) search2(_ http.ResponseWriter, r *request) (*response, error) {
	artists, albums, songs, err := s.find(r, false)
	return &response{SearchResult2: &found{each(artists, toArtist), each(albums, toFolder), songs}}, err
}

func (s *Server) search3(_ http.ResponseWriter, r *request) (*response, error) {
	artists, albums, songs, err := s.find(r, false)
	return &response{SearchResult3: &found2{each(artists, toArtist), each(albums, toAlbum), songs}}, err
}

func (s *Server) starred(_ http.ResponseWriter, r *request) (*response, error) {
	r.params.Del("query")
	artists, albums, songs, err := s.find(r, true)
	return &response{Starred: &found{each(artists, toArtist), each(albums, toFolder), songs}}, err
}

func (s *Server) starred2(_ http.ResponseWriter, r *request) (*response, error) {
	r.params.Del("query")
	artists, albums, songs, err := s.find(r, true)
	return &response{Starred2: &found2{each(artists, toArtist), each(albums, toAlbum), songs}}, err
}

func (s *Server) scanStatus(_ http.ResponseWriter, r *request) (*response, error) {
	out := &scanStatus{Scanning: s.Scanning != nil && s.Scanning()}
	libraries, err := s.musicLibraries(r)
	for _, l := range libraries {
		counts, err := s.Store.Counts(r.Context(), l.ID)
		if err != nil {
			return nil, err
		}
		out.Count += counts.Items
	}
	return &response{ScanStatus: out}, err
}

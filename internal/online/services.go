package online

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// asker asks the services. wait is called before each request, and returns once
// there may be one.
type asker struct {
	client *client
	wait   func(context.Context, *service) error
}

// get is client.get, but it waits first.
func (a asker) get(ctx context.Context, s *service, u url.URL, token string, picture bool) ([]byte, error) {
	if err := a.wait(ctx, s); err != nil {
		return nil, err
	}
	return a.client.get(ctx, s, u, token, picture)
}

// errNotUnderstood means that an answer isn't what the service's documentation
// says.
var errNotUnderstood = errors.New("the answer makes no sense")

func (s *service) notUnderstood() error {
	return &problem{from: s, text: "The answer of " + s.name + " made no sense.", status: http.StatusBadGateway}
}

// find asks who has a picture of something, and returns where it is, if that's
// certain.
func (a asker) find(ctx context.Context, q store.OnlineQuestion, k apiKey) (candidate, verdict, error) {
	w := want(q)
	switch q.Kind {
	case store.OnlineAlbum:
		data, err := a.get(ctx, musicBrainz, albumSearch(w), "", false)
		return pick(musicBrainz, w, data, err, readAlbums)
	case store.OnlineSeries:
		u := url.URL{Scheme: "https", Host: "api.tvmaze.com", Path: "/search/shows", RawQuery: url.Values{"q": {clean(w.title)}}.Encode()}
		data, err := a.get(ctx, tvMaze, u, "", false)
		return pick(tvMaze, w, data, err, readSeries)
	default:
		// The year first, as there may be many of one name.
		if w.year > 0 {
			data, err := a.get(ctx, tmdb, filmSearch(w, k, w.year), k.token(), false)
			if c, v, err := pick(tmdb, w, data, err, readFilms); v != nothing || err != nil {
				return c, v, err
			}
		}
		data, err := a.get(ctx, tmdb, filmSearch(w, k, 0), k.token(), false)
		return pick(tmdb, w, data, err, readFilms)
	}
}

func pick(s *service, w wanted, data []byte, err error, read func([]byte) ([]candidate, error)) (candidate, verdict, error) {
	if err != nil {
		return candidate{}, nothing, err
	}
	all, err := read(data)
	if err != nil {
		return candidate{}, nothing, s.notUnderstood()
	}
	c, v := choose(w, all)
	return c, v, nil
}

// fetch gets a picture that find found. There's none if it's nil.
func (a asker) fetch(ctx context.Context, kind store.OnlineKind, c candidate) ([]byte, error) {
	s := map[store.OnlineKind]*service{store.OnlineAlbum: coverArt, store.OnlineSeries: tvMaze, store.OnlineFilm: tmdb}[kind]
	u, err := url.Parse(c.picture)
	if err != nil || !s.serves(u) {
		return nil, s.notUnderstood()
	}
	data, err := a.get(ctx, s, *u, "", true)
	if p, ok := errors.AsType[*problem](err); ok && p.status == http.StatusNotFound {
		return nil, nil
	}
	return data, err
}

// clean leaves out what has no place in a name.
func clean(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(name, " "))
	return strings.Join(strings.Fields(name), " ")
}

// term makes a name safe for a search in Lucene's language, which MusicBrainz
// takes. Everything but letters, digits and spaces gets a backslash. In small
// letters, "AND", "OR", "NOT" and "TO" are ordinary words.
func term(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(clean(name)) {
		if r != ' ' && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func albumSearch(w wanted) url.URL {
	title := w.title
	if !various(w.artist) {
		title = withoutEdition(title)
	}
	query := "releasegroup:(" + term(title) + ") AND artist:(" + term(w.artist) + ")"
	return url.URL{Scheme: "https", Host: "musicbrainz.org", Path: "/ws/2/release-group", RawQuery: url.Values{"query": {query}, "fmt": {"json"}, "limit": {"25"}}.Encode()}
}

var mbid = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// readAlbums reads MusicBrainz's answer to a search for release groups, which are
// albums with all their editions.
func readAlbums(data []byte) ([]candidate, error) {
	var answer struct {
		Groups []struct {
			ID        string   `json:"id"`
			Title     string   `json:"title"`
			Date      string   `json:"first-release-date"`
			Primary   string   `json:"primary-type"`
			Secondary []string `json:"secondary-types"`
			Credit    []struct {
				Name   string `json:"name"`
				Join   string `json:"joinphrase"`
				Artist struct {
					Name    string `json:"name"`
					Aliases []struct {
						Name string `json:"name"`
					} `json:"aliases"`
				} `json:"artist"`
			} `json:"artist-credit"`
		} `json:"release-groups"`
	}
	if err := json.Unmarshal(data, &answer); err != nil || answer.Groups == nil {
		return nil, errNotUnderstood
	}
	var all []candidate
	for _, g := range answer.Groups {
		if !mbid.MatchString(g.ID) {
			continue
		}
		c := candidate{titles: []string{g.Title}, year: yearOf(g.Date), picture: "https://coverartarchive.org/release-group/" + g.ID + "/front-1200"}
		if len(g.Secondary) == 0 {
			c.album = map[string]int{"Album": 2, "EP": 1}[g.Primary]
		}
		credited, known := "", ""
		for _, a := range g.Credit {
			credited += a.Name + a.Join
			known += a.Artist.Name + a.Join
		}
		c.artists = []string{credited, known}
		if len(g.Credit) == 1 {
			for _, a := range g.Credit[0].Artist.Aliases {
				c.artists = append(c.artists, a.Name)
			}
		}
		all = append(all, c)
	}
	return all, nil
}

// readSeries reads TVmaze's answer to a search for series.
func readSeries(data []byte) ([]candidate, error) {
	type where struct {
		Country *struct {
			Code string `json:"code"`
		} `json:"country"`
	}
	var answer []struct {
		Show struct {
			Name      string `json:"name"`
			Premiered string `json:"premiered"`
			Network   *where `json:"network"`
			Web       *where `json:"webChannel"`
			Image     *struct {
				Original string `json:"original"`
			} `json:"image"`
		} `json:"show"`
	}
	if err := json.Unmarshal(data, &answer); err != nil || answer == nil {
		return nil, errNotUnderstood
	}
	var all []candidate
	for _, a := range answer {
		c := candidate{titles: []string{a.Show.Name}, year: yearOf(a.Show.Premiered)}
		for _, w := range []*where{a.Show.Web, a.Show.Network} {
			if w != nil && w.Country != nil {
				c.country = w.Country.Code
			}
		}
		if a.Show.Image != nil {
			c.picture = a.Show.Image.Original
		}
		all = append(all, c)
	}
	return all, nil
}

func filmSearch(w wanted, k apiKey, year int) url.URL {
	v := url.Values{"query": {clean(w.title)}, "include_adult": {"false"}, "language": {"en-US"}, "page": {"1"}}
	if year > 0 {
		v.Set("primary_release_year", strconv.Itoa(year))
	}
	k.add(v)
	return url.URL{Scheme: "https", Host: "api.themoviedb.org", Path: "/3/search/movie", RawQuery: v.Encode()}
}

// posterPath is what TMDB says for "/1E5baAaEse26fej7uHcjOgEE2t2.jpg".
var posterPath = regexp.MustCompile(`^/[A-Za-z0-9_-]{1,100}\.(?:jpg|png|webp)$`)

// readFilms reads TMDB's answer to a search for films.
func readFilms(data []byte) ([]candidate, error) {
	var answer struct {
		Results []struct {
			Title    string `json:"title"`
			Original string `json:"original_title"`
			Date     string `json:"release_date"`
			Poster   string `json:"poster_path"`
			Adult    bool   `json:"adult"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &answer); err != nil || answer.Results == nil {
		return nil, errNotUnderstood
	}
	var all []candidate
	for _, r := range answer.Results {
		if r.Adult {
			continue
		}
		c := candidate{titles: []string{r.Title, r.Original}, year: yearOf(r.Date)}
		if posterPath.MatchString(r.Poster) {
			c.picture = "https://image.tmdb.org" + path.Join("/t/p/w780", r.Poster)
		}
		all = append(all, c)
	}
	return all, nil
}

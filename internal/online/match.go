package online

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// A wrong poster is worse than none. So what's found has to be called just the
// same as what was asked for, apart from how it's written, and nothing is taken
// if two things fit equally well.

// candidate is something that a service has found.
type candidate struct {
	titles  []string // any of them
	artists []string // of an album: any way in which all of them together are called
	year    int      // or 0
	country string   // of a series, like "US", or ""
	album   int      // how much it's an ordinary album: 2 if it is, 1 if it's short, 0 for all else
	picture string   // where it is, or ""
}

// verdict is what came of comparing.
type verdict int

const (
	nothing verdict = iota // nothing is called that
	unsure                 // it could be more than one thing, or something else
	certain
)

// wanted is what's asked for, taken apart.
type wanted struct {
	kind    store.OnlineKind
	artist  string
	title   string
	year    int
	country string
}

// want takes a question apart. Names of series may end in a year or a country
// that tells them from others: "Battlestar Galactica (2003)", "The Office (US)".
func want(q store.OnlineQuestion) wanted {
	w := wanted{kind: q.Kind, artist: q.Artist, title: q.Title, year: q.Year}
	if q.Kind != store.OnlineSeries {
		return w
	}
	if m := atEnd.FindStringSubmatch(q.Title); m != nil {
		if year, err := strconv.Atoi(m[2]); err == nil {
			w.title, w.year = m[1], year
		} else {
			w.title, w.country = m[1], m[2]
			if w.country == "UK" {
				w.country = "GB"
			}
		}
	}
	return w
}

var atEnd = regexp.MustCompile(`^(.*\S)\s*\(((?:18|19|20)\d\d|[A-Z]{2})\)$`)

// choose returns the one candidate that's certainly what's wanted.
func choose(w wanted, all []candidate) (candidate, verdict) {
	type match struct {
		candidate
		fit [3]int // the title, the year and the kind of album, each better if it's higher
	}
	compare := func(a, b match) int { return slices.Compare(a.fit[:], b.fit[:]) }
	var fitting []match
	for _, c := range all {
		title := 0
		for _, t := range c.titles {
			title = max(title, sameTitle(w, t))
		}
		if title == 0 {
			continue
		}
		if w.kind == store.OnlineAlbum && !slices.ContainsFunc(c.artists, func(a string) bool { return same(w.artist, a) > 0 }) {
			continue
		}
		if w.country != "" && c.country != w.country {
			continue
		}
		year := 0
		if w.year > 0 && c.year > 0 {
			switch apart := max(w.year-c.year, c.year-w.year); {
			case apart == 0:
				year = 2
			case apart == 1: // released elsewhere in another year
				year = 1
			}
		}
		// Songs are often marked with the year that they were issued again, but
		// nothing else is.
		if w.kind != store.OnlineAlbum && w.year > 0 && year == 0 {
			continue
		}
		fitting = append(fitting, match{c, [3]int{title, year, c.album}})
	}
	if len(fitting) == 0 {
		return candidate{}, nothing
	}
	slices.SortStableFunc(fitting, func(a, b match) int { return compare(b, a) })
	if len(fitting) > 1 && compare(fitting[0], fitting[1]) == 0 {
		return candidate{}, unsure
	}
	// "Summer Holiday" without a year may be anyone's own film, or any of
	// several, but there's no other "Close Encounters of the Third Kind".
	if w.kind == store.OnlineFilm && w.year == 0 && (len(fitting) > 1 || len(words(w.title)) < 3) {
		return candidate{}, unsure
	}
	return fitting[0].candidate, certain
}

// sameTitle says how well a title fits: 3 if it's the same, 2 without a leading
// article, 1 without words like "Remastered" at the end, or 0 if it's another.
func sameTitle(w wanted, title string) int {
	if s := same(w.title, title); s > 0 {
		return s + 1
	}
	if w.kind == store.OnlineAlbum && !various(w.artist) {
		if short := withoutEdition(w.title); short != w.title && same(short, title) > 0 {
			return 1
		}
	}
	return 0
}

// same compares two names: 2 if they're the same, 1 if one of them has a leading
// article that the other hasn't, or 0.
func same(a, b string) int {
	switch x, y := plain(a), plain(b); {
	case x == "" || y == "":
		return 0
	case x == y:
		return 2
	case plain(withoutArticle(a)) == plain(withoutArticle(b)):
		return 1
	}
	return 0
}

// letters are those that aren't just another with an accent.
var letters = strings.NewReplacer("æ", "ae", "œ", "oe", "ø", "o", "ß", "ss", "ł", "l", "đ", "d", "ð", "d", "þ", "th", "ı", "i")

// words separates the words of a name, without case, accents and punctuation.
// "&" is a word.
func words(name string) []string {
	name = strings.ReplaceAll(name, "&", " and ")
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 0x300 && r <= 0x36F: // accents
			return -1
		case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsMark(r):
			return r
		case unicode.IsSpace(r), unicode.IsPunct(r) && !strings.ContainsRune("'’.*", r):
			return ' '
		}
		return -1 // as in "M*A*S*H", "S.W.A.T." and "Don't"
	}, norm.NFKD.String(name))
	return strings.Fields(letters.Replace(strings.ToLower(name)))
}

// plain is what two spellings of one name have in common. It's empty for names
// that have no letters or digits.
func plain(name string) string { return strings.Join(words(name), "") }

// withoutArticle leaves out the first word if it's one like "The". It may also be
// at the end, as in "Matrix, The".
func withoutArticle(name string) string {
	if before, last, ok := cutLast(name, ","); ok && article(strings.TrimSpace(last)) {
		return before
	}
	if first, rest, ok := strings.Cut(strings.TrimSpace(name), " "); ok && article(first) && plain(rest) != "" && !article(rest) {
		return rest
	}
	return name
}

func article(word string) bool {
	switch strings.ToLower(word) {
	case "the", "a", "an":
		return true
	}
	return false
}

func cutLast(s, separator string) (before, after string, found bool) {
	if i := strings.LastIndex(s, separator); i >= 0 {
		return s[:i], s[i+len(separator):], true
	}
	return s, "", false
}

// withoutEdition leaves out what tells one edition of an album from another,
// like "(Deluxe Edition)", "[Disc 2]" and "- 2009 Remaster". They all have the
// same cover, more or less, and the services list them together. "Live" and
// "Remixes" stay, as those are other albums.
func withoutEdition(title string) string {
	for {
		m := bracketed.FindStringSubmatch(title)
		if m == nil {
			return title
		}
		said := false
		for _, word := range words(m[2] + m[3]) {
			if _, err := strconv.Atoi(word); err != nil && !editionWords[strings.Trim(word, "0123456789")] {
				return title
			} else if err != nil {
				said = true
			}
		}
		if !said {
			return title // only a number
		}
		title = m[1]
	}
}

var (
	bracketed    = regexp.MustCompile(`^(.*\S)\s*(?:[(\[]([^()\[\]]+)[)\]]|\s-\s([^()\[\]]+))$`)
	editionWords = map[string]bool{
		"remaster": true, "remastered": true, "remasters": true, "digital": true, "digitally": true, "deluxe": true, "super": true,
		"edition": true, "version": true, "expanded": true, "extended": true, "anniversary": true, "th": true, "st": true, "nd": true, "rd": true,
		"bonus": true, "track": true, "tracks": true, "disc": true, "disk": true, "cd": true, "explicit": true, "special": true,
		"limited": true, "collectors": true, "reissue": true, "the": true, "with": true, "and": true, "of": true,
	}
)

// various reports whether an album has no artist of its own. There are many with
// titles like "Greatest Hits", so theirs have to be exactly right.
func various(artist string) bool {
	switch plain(artist) {
	case "variousartists", "various", "va":
		return true
	}
	return false
}

// key returns what questions about the same thing have in common, or "" if there
// is nothing to ask: names that cameras and programs give say nothing, and are
// nobody else's business.
func key(o store.OnlineSubject) string {
	title := plain(o.Title)
	if o.HasOwn || !isTitle(o.Kind, o.Title) || len(o.Title) > maxTitle || len(o.Artist) > maxTitle {
		return ""
	}
	if o.Kind != store.OnlineAlbum {
		return title + "||" + strconv.Itoa(o.Year)
	}
	artist := plain(o.Artist)
	if artist == "" || noArtist[artist] {
		return ""
	}
	return title + "|" + artist + "|" + strconv.Itoa(o.Year)
}

// maxTitle is more than any title has, in bytes.
const maxTitle = 300

var noArtist = map[string]bool{
	"unknown": true, "unknownartist": true, "unknownalbumartist": true, "artist": true, "noartist": true, "none": true, "na": true,
	"untitled": true, "anonymous": true, "unbekannterinterpret": true, "unbekannt": true, "artisteinconnu": true, "artistadesconocido": true,
}

// isTitle reports whether a name looks like someone chose it. Albums may be called
// just "Music", as their artist has to be right too.
func isTitle(kind store.OnlineKind, title string) bool {
	text := strings.Join(words(title), " ")
	return text != "" && !unnamed.MatchString(text) && (kind == store.OnlineAlbum || !generic.MatchString(text))
}

// These are for text without case and punctuation.
var (
	unnamed = regexp.MustCompile(`^(?:` + strings.Join([]string{
		`(?:unknown|untitled|unbekanntes|unnamed)(?: (?:album|title|film|movie|video|series|show))?(?: \d+)?`,
		`no (?:album|title|name)`,
		`(?:new )?(?:album|title|track|audio ?track|disc|disk|cd|dvd|folder)(?: ?\d+)+`,
		`new folder`,
	}, "|") + `)$`)
	generic = regexp.MustCompile(`^(?:` + strings.Join([]string{
		`(?:audio|disc|disk|cd|dvd|folder|movies?|films?|videos?|clips?|samples?|trailers?|seasons?|series|home (?:videos?|movies?)|recordings?|downloads?)(?: ?\d+)*`,
		`(?:vid|img|dsc|dscn|dscf|mvi|mov|gopr|gh|gx|pxl|dji|cimg|sam|whatsapp video|screen ?recording|screencast|signal)[ \d].*`,
		`(?:19|20)\d\d ?[01]\d ?[0-3]\d(?: .*)?`, // a date
		`[0-9a-f]{16,}`,
	}, "|") + `)$`)
)

// yearOf returns the year that a date like "1994-09-23" starts with, or 0.
func yearOf(date string) int {
	year, err := strconv.Atoi(date[:min(4, len(date))])
	if err != nil {
		return 0
	}
	return max(year, 0)
}

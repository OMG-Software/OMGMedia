package library

import (
	"cmp"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Describe works out an item's title, details and groups from its file's tags,
// name and place, and from what users have changed. file is relative to the
// library.
func Describe(lib media.LibraryKind, file string, modTime int64, info *media.Info, edits store.Edits) *store.Description {
	d := &store.Description{Item: store.Item{Kind: media.KindOf(file), Duration: info.Duration}}
	d.Title = strings.TrimSuffix(path.Base(file), path.Ext(file))
	read, sort := describeVideo, groupVideo
	switch {
	case lib == media.Photos:
		read = func(d *store.Description, _ string) { describePhoto(d, modTime, info) }
		sort = groupPhoto
	case d.Kind == media.Audio:
		read = func(d *store.Description, _ string) { describeMusic(d, info.Tags) }
		sort = groupMusic
	}
	read(d, file)
	for _, f := range fieldsOf(lib, d.Kind) {
		if value, ok := edits[f.Name]; ok {
			_ = f.set(&d.Item, value) // it was checked when it was saved
		}
	}
	d.Title = printable(d.Title)
	d.SortTitle = sortKey(d.Title)
	sort(d)
	groupByFolder(d, file)
	return d
}

func ref(kind store.ContainerKind, key, title string, position int) store.ContainerRef {
	return store.ContainerRef{Kind: kind, Key: key, Title: printable(title), Position: position}
}

// group puts the item in the last of refs, each inside the one before.
func group(d *store.Description, position int, refs ...store.ContainerRef) {
	d.Memberships = append(d.Memberships, store.Membership{Path: refs, Position: position})
}

func groupByFolder(d *store.Description, file string) {
	// One folder stands for the library itself, so files at the top have a
	// place too.
	refs := []store.ContainerRef{ref(store.Folder, "", "Folders", 0)}
	if dir := path.Dir(file); dir != "." {
		for i, r := range dir + "/" {
			if r == '/' {
				refs = append(refs, ref(store.Folder, dir[:i], path.Base(dir[:i]), 0))
			}
		}
	}
	group(d, 0, refs...)
}

func describePhoto(d *store.Description, modTime int64, info *media.Info) {
	d.Taken = info.Taken
	if d.Taken.IsZero() {
		d.Taken = probe.WallClock(time.Unix(0, modTime))
	}
}

func groupPhoto(d *store.Description) {
	d.Year = d.Taken.Year()
	month := d.Taken.Format("2006-01")
	group(d, int(d.Taken.Unix()),
		ref(store.Year, month[:4], month[:4], -d.Year), // newest first
		ref(store.Month, month, d.Taken.Format("January 2006"), -int(d.Taken.Month())))
}

const variousArtists = "Various Artists"

func describeMusic(d *store.Description, tags map[string]string) {
	d.Title = cmp.Or(tags["title"], d.Title)
	d.Artist = tags["artist"]
	d.AlbumArtist = cmp.Or(tags["album_artist"], tags["albumartist"], tags["album artist"])
	d.Album = tags["album"]
	d.Track = leadingNumber(cmp.Or(tags["track"], tags["tracknumber"]))
	d.Disc = leadingNumber(cmp.Or(tags["disc"], tags["discnumber"]))
	d.Year = year(cmp.Or(tags["date"], tags["year"]))
	if d.AlbumArtist == "" && tags["compilation"] == "1" {
		d.AlbumArtist = variousArtists
	}
}

func groupMusic(d *store.Description) {
	artist := cmp.Or(d.AlbumArtist, d.Artist)
	if artist == "" {
		return // still found through its folder
	}
	artistRef := ref(store.Artist, groupKey(artist), artist, 0)
	if d.Album == "" {
		group(d, 0, artistRef)
		return
	}
	group(d, d.Disc*10000+d.Track, artistRef,
		ref(store.Album, groupKey(artist)+"/"+groupKey(d.Album), d.Album, d.Year))
}

var (
	// "S01E02", "s1.e2" or "1x02", not part of a longer word or number.
	episodePattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s(\d{1,3})[ ._-]*e(\d{1,4})|(\d{1,2})x(\d{2,3}))(?:$|[^0-9])`)
	seasonFolder   = regexp.MustCompile(`(?i)^(?:(?:season|series|staffel|saison)[ ._-]*|s)(\d{1,3})$`)
	specialsFolder = regexp.MustCompile(`(?i)^(?:specials|extras)$`)
	// A year in brackets, or one between dots as in "Film.Name.2019.1080p".
	bracketedYear = regexp.MustCompile(`^(.+?)[ ._]*[(\[]((?:19|20)\d\d)[)\]]`)
	// Where a download's name stops being a title.
	releaseTags = regexp.MustCompile(`(?i)(?:^|[ ._\-\[(])(?:480p|576p|720p|1080[pi]|2160p|4k|uhd|web-?dl|webrip|web[ ._-][xh][ .]?26[45]|blu-?ray|b[dr]rip|hdtv|dvdrip|remux|[xh][ .]?26[45]|hevc)(?:$|[ ._\-\])]).*`)
	dottedYear  = regexp.MustCompile(`^(.+)[._]((?:19|20)\d\d)(?:[._]|$)`)
)

// describeVideo goes by the name. Title tags in video files are too often
// adverts or the name of whatever encoded them.
func describeVideo(d *store.Description, file string) {
	name := d.Title
	m := episodePattern.FindStringSubmatchIndex(name)
	if m == nil {
		d.Title, d.Year = filmTitle(name)
		d.Title = cmp.Or(d.Title, name) // it may be nothing but tags, as in "h264-test"
		return
	}
	number := func(i int) int {
		n, _ := strconv.Atoi(name[m[2*i]:m[2*i+1]]) // only digits, and few
		return n
	}
	var season, episode int
	if m[2] >= 0 {
		season, episode = number(1), number(2)
	} else {
		season, episode = number(3), number(4)
	}

	// A folder above "Season 1" names the series best. Otherwise it's what
	// comes before the number, or failing that the folder.
	parent, grandparent := folderAbove(file), folderAbove(path.Dir(file))
	seriesName := spaced(name[:m[0]])
	switch {
	case (seasonFolder.MatchString(parent) || specialsFolder.MatchString(parent)) && grandparent != "":
		seriesName = grandparent
	case seriesName == "":
		seriesName = parent
	}
	seriesName, d.Year = filmTitle(seriesName)
	if seriesName == "" {
		return // an episode of something unknown; keep the file's name
	}
	d.Series, d.Season, d.Episode = printable(seriesName), &season, &episode

	d.Title = cmp.Or(spaced(name[m[1]:]), "Episode "+strconv.Itoa(episode))
}

func groupVideo(d *store.Description) {
	if d.Series == "" || d.Season == nil || d.Episode == nil {
		d.Series, d.Season, d.Episode = "", nil, nil // one is no use without the others
		return
	}
	seasonTitle := "Season " + strconv.Itoa(*d.Season)
	if *d.Season == 0 {
		seasonTitle = "Specials"
	}
	key := groupKey(d.Series)
	group(d, *d.Episode, ref(store.Series, key, d.Series, 0),
		ref(store.Season, key+"/"+strconv.Itoa(*d.Season), seasonTitle, *d.Season))
}

// folderAbove returns the name of the folder holding file, or "" at the top.
func folderAbove(file string) string {
	if dir := path.Dir(file); dir != "." {
		return path.Base(dir)
	}
	return ""
}

// filmTitle separates "Name (2019)" or "Name.2019.1080p" into name and year.
func filmTitle(name string) (title string, year int) {
	m := bracketedYear.FindStringSubmatch(name)
	if m == nil && !strings.Contains(name, " ") {
		m = dottedYear.FindStringSubmatch(name)
	}
	if m == nil {
		return spaced(name), 0
	}
	year, _ = strconv.Atoi(m[2])
	return spaced(m[1]), year
}

// spaced removes release tags, turns separators into spaces if the name has
// none of its own, and trims what's left at the ends.
func spaced(s string) string {
	s = releaseTags.ReplaceAllString(s, "")
	if !strings.Contains(strings.TrimSpace(s), " ") {
		s = strings.NewReplacer(".", " ", "_", " ").Replace(s)
	}
	return strings.Join(strings.Fields(strings.Trim(s, " ._-[(")), " ")
}

// groupKey makes spellings that differ only in case, spacing or punctuation
// the same.
func groupKey(s string) string {
	key := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
	return cmp.Or(key, s) // for names like "!!!"
}

// sortKey ignores case and a leading article.
func sortKey(title string) string {
	key := strings.ToLower(title)
	for _, article := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(key, article); ok && rest != "" {
			return rest
		}
	}
	return key
}

// printable makes s safe to put in XML and JSON. File names and tags can
// contain anything.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == 0xFFFE || r == 0xFFFF {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}

// leadingNumber reads the 3 in "3" or "3/12".
func leadingNumber(s string) int {
	n, _, _ := strings.Cut(s, "/")
	v, err := strconv.Atoi(strings.TrimSpace(n))
	if err != nil || v < 0 || v > 9999 {
		return 0
	}
	return v
}

func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	return leadingNumber(date[:4])
}

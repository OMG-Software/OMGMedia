package online

import (
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

func film(title string, year int) store.OnlineQuestion {
	return store.OnlineQuestion{Kind: store.OnlineFilm, Title: title, Year: year}
}

func series(title string) store.OnlineQuestion {
	return store.OnlineQuestion{Kind: store.OnlineSeries, Title: title}
}

func album(artist, title string, year int) store.OnlineQuestion {
	return store.OnlineQuestion{Kind: store.OnlineAlbum, Artist: artist, Title: title, Year: year}
}

func TestChoose(t *testing.T) {
	c := func(picture, title string, year int) candidate {
		return candidate{titles: []string{title}, year: year, picture: picture}
	}
	by := func(artist string, c candidate) candidate { c.artists, c.album = []string{artist}, 2; return c }
	single := func(c candidate) candidate { c.album = 0; return c }
	from := func(country string, c candidate) candidate { c.country = country; return c }
	for _, tt := range []struct {
		name string
		q    store.OnlineQuestion
		all  []candidate
		want string // the picture, "none" or "unsure"
	}{
		{"the same", film("Some Film", 2001), []candidate{c("a", "Some Film", 2001)}, "a"},
		{"nothing found", film("Some Film", 2001), nil, "none"},
		{"case, accents and punctuation", film("LEON: the professional!", 1994), []candidate{c("a", "Léon – The Professional", 1994)}, "a"},
		{"other letters", film("Oedipus Strasse", 1990), []candidate{c("a", "Œdipus Straße", 1990)}, "a"},
		{"and", film("Salt and Light", 1990), []candidate{c("a", "Salt & Light", 1990)}, "a"},
		{"dots", film("SWAT", 2003), []candidate{c("a", "S.W.A.T.", 2003)}, "a"},
		{"another script", film("東京物語", 1953), []candidate{c("a", "東京物語", 1953), c("b", "東京暮色", 1953)}, "a"},
		{"marks that make another letter", film("ガラス", 1990), []candidate{c("a", "カラス", 1990)}, "none"},
		{"an article", film("Matrix, The", 1999), []candidate{c("a", "The Matrix", 1999)}, "a"},
		{"an article that's there comes first", film("The Ring", 2002), []candidate{c("a", "Ring", 2002), c("b", "The Ring", 2002)}, "b"},
		{"only an article", film("The The", 2002), []candidate{c("a", "The", 2002)}, "none"},
		{"initials aren't an article", film("A.I.", 2001), []candidate{c("a", "I", 2001)}, "none"},
		{"a year later", film("Some Film", 2002), []candidate{c("a", "Some Film", 2001)}, "a"},
		{"two years later", film("Some Film", 2003), []candidate{c("a", "Some Film", 2001)}, "none"},
		{"the exact year comes first", film("Some Film", 2002), []candidate{c("a", "Some Film", 2001), c("b", "Some Film", 2002)}, "b"},
		{"a year on each side", film("Some Film", 2002), []candidate{c("a", "Some Film", 2001), c("b", "Some Film", 2003)}, "unsure"},
		{"two in one year", film("Some Film", 2002), []candidate{c("a", "Some Film", 2002), c("b", "Some Film", 2002)}, "unsure"},
		{"no year to compare with", film("Some Film", 2002), []candidate{c("a", "Some Film", 0)}, "none"},
		{"a sequel", film("Some Film", 2001), []candidate{c("a", "Some Film 2", 2001), c("b", "Some Film: The Return", 2001)}, "none"},
		{"a number", film("Some Film 2", 2001), []candidate{c("a", "Some Film", 2001), c("b", "Some Film II", 2001)}, "none"},
		{"part of the title", film("Film", 2001), []candidate{c("a", "Some Film", 2001)}, "none"},
		{"one letter", film("Some Films", 2001), []candidate{c("a", "Some Film", 2001)}, "none"},
		{"a long title without a year", film("The Rather Long Name of It", 0), []candidate{c("a", "The Rather Long Name of It", 1977), c("b", "The Rather Long Name", 1980)}, "a"},
		{"a long title of two films", film("The Rather Long Name of It", 0), []candidate{c("a", "The Rather Long Name of It", 1977), c("b", "Rather Long Name of It", 1980)}, "unsure"},
		{"a short title without a year", film("Summer Holiday", 0), []candidate{c("a", "Summer Holiday", 1963)}, "unsure"},
		{"no letters", film("???", 2001), []candidate{c("a", "!!!", 2001)}, "none"},

		{"a series", series("Harbour"), []candidate{c("a", "Harbour", 2010), c("b", "Harbour Lights", 2011)}, "a"},
		{"two series", series("Harbour"), []candidate{c("a", "Harbour", 2010), c("b", "Harbour", 1970)}, "unsure"},
		{"a series with its year", series("Harbour (1971)"), []candidate{c("a", "Harbour", 2010), c("b", "Harbour", 1970)}, "b"},
		{"a series with another year", series("Harbour (1990)"), []candidate{c("a", "Harbour", 2010)}, "none"},
		{"a series with its country", series("Harbour (UK)"), []candidate{from("US", c("a", "Harbour", 2010)), from("GB", c("b", "Harbour", 2001))}, "b"},

		{"an album", album("Someone", "Songs", 1990), []candidate{by("Someone", c("a", "Songs", 1990)), by("Someone Else", c("b", "Songs", 1990))}, "a"},
		{"an album by another", album("Someone", "Songs", 1990), []candidate{by("Someone Else", c("b", "Songs", 1990))}, "none"},
		{"an album by one of them", album("Someone", "Songs", 1990), []candidate{by("Someone & Another", c("b", "Songs", 1990))}, "none"},
		{"the artist has an article", album("Testers", "Songs", 0), []candidate{by("The Testers", c("a", "Songs", 1990))}, "a"},
		{"marked with a later year", album("Someone", "Songs", 2009), []candidate{by("Someone", c("a", "Songs", 1969))}, "a"},
		{"albums with one name", album("Someone", "Someone", 2001), []candidate{by("Someone", c("a", "Someone", 1994)), by("Someone", c("b", "Someone", 2001))}, "b"},
		{"albums with one name and no year", album("Someone", "Someone", 0), []candidate{by("Someone", c("a", "Someone", 1994)), by("Someone", c("b", "Someone", 2001))}, "unsure"},
		{"a single with the album's name", album("Someone", "Songs", 1990), []candidate{single(by("Someone", c("a", "Songs", 1990))), by("Someone", c("b", "Songs", 1990))}, "b"},
		{"a later edition", album("Someone", "Songs (2009 Remastered) [Disc 1]", 0), []candidate{by("Someone", c("a", "Songs", 1969))}, "a"},
		{"a later edition after a dash", album("Someone", "Songs - 50th Anniversary Edition", 0), []candidate{by("Someone", c("a", "Songs", 1969))}, "a"},
		{"a concert", album("Someone", "Songs (Live)", 0), []candidate{by("Someone", c("a", "Songs", 1969))}, "none"},
		{"a number in brackets", album("Someone", "Songs (1969)", 0), []candidate{by("Someone", c("a", "Songs", 1972))}, "none"},
		{"many artists", album("Various Artists", "Songs of Summer", 0), []candidate{by("Various Artists", c("a", "Songs of Summer", 1990))}, "a"},
		{"many artists, and an edition", album("Various Artists", "Songs of Summer (Deluxe)", 0), []candidate{by("Various Artists", c("a", "Songs of Summer", 1990))}, "none"},
		{"many artists, twice", album("Various Artists", "Greatest Hits", 0), []candidate{by("Various Artists", c("a", "Greatest Hits", 1990)), by("Various Artists", c("b", "Greatest Hits", 1995))}, "unsure"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, v := choose(want(tt.q), tt.all)
			name := map[verdict]string{nothing: "none", unsure: "unsure", certain: got.picture}[v]
			if name != tt.want {
				t.Errorf("got %q, want %q", name, tt.want)
			}
		})
	}
}

func TestKey(t *testing.T) {
	of := func(q store.OnlineQuestion) string {
		return key(store.OnlineSubject{Kind: q.Kind, Artist: q.Artist, Title: q.Title, Year: q.Year})
	}
	for _, same := range [][2]store.OnlineQuestion{
		{film("Some Film!", 2001), film("some  film", 2001)},
		{album("AC/DC", "Songs", 0), album("Ac Dc", "SONGS", 0)},
	} {
		if a, b := of(same[0]), of(same[1]); a != b || a == "" {
			t.Errorf("%q and %q", a, b)
		}
	}
	for _, other := range [][2]store.OnlineQuestion{
		{film("The Ring", 2002), film("Ring", 2002)}, // both exist
		{film("Some Film", 2001), film("Some Film", 2002)},
		{album("Someone", "Songs", 0), album("Someone Else", "Songs", 0)},
	} {
		if a, b := of(other[0]), of(other[1]); a == b {
			t.Errorf("both are %q", a)
		}
	}
	for _, q := range []store.OnlineQuestion{
		film("", 0), film("...", 0), film("VID_20200101_120000", 0), film("IMG 1234", 0), film("2020-01-01 Birthday", 0), film("Video 3", 0), film("Home Videos", 0),
		film("DJI_0001", 0), film("Title 01", 0), film("Trailer", 2001), film("Untitled", 0), film("WhatsApp Video 2020-01-01 at 12.00.00", 0),
		series("Season 1"), album("Unknown Artist", "Songs", 0), album("<unknown>", "Songs", 0), album("Someone", "Unknown Album", 0), album("Someone", "CD1", 0), album("", "Songs", 0),
	} {
		if k := of(q); k != "" {
			t.Errorf("%q by %q would be asked for as %q", q.Title, q.Artist, k)
		}
	}
	for _, q := range []store.OnlineQuestion{
		film("1917", 2019), film("300", 2006), film("M", 1931), film("Signs", 2002), film("Movie Night at Home", 2001), film("Unknown Pleasures", 2002),
		album("Someone", "1", 2000), album("Various Artists", "Songs", 0), series("Video Nation"), film("Samurai", 2002), film("Moving On", 2022), film("No", 2012),
	} {
		if of(q) == "" {
			t.Errorf("%q wouldn't be asked for", q.Title)
		}
	}
	if key(store.OnlineSubject{Kind: store.OnlineFilm, Title: "Some Film", HasOwn: true}) != "" {
		t.Error("something with its own picture would be asked for")
	}
}

package library

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// summary shows a description's groups as "kind:Title > kind:Title @position".
func summary(d *store.Description) string {
	var groups []string
	for _, m := range d.Memberships {
		var parts []string
		for _, c := range m.Path {
			parts = append(parts, string(c.Kind)+":"+c.Title)
		}
		if parts[0] == "folder:Folders" { // every item has this one
			if parts = parts[1:]; len(parts) == 0 {
				continue
			}
		}
		groups = append(groups, fmt.Sprintf("%s @%d", strings.Join(parts, " > "), m.Position))
	}
	return strings.Join(groups, "; ")
}

func TestDescribeVideo(t *testing.T) {
	tests := []struct {
		file, title string
		year        int
		groups      string
	}{
		{"Alien (1979).mkv", "Alien", 1979, ""},
		{"The.Matrix.1999.1080p.BluRay.mkv", "The Matrix", 1999, ""},
		{"Blade.Runner.2049.2017.2160p.mkv", "Blade Runner 2049", 2017, ""},
		{"2001 A Space Odyssey.mkv", "2001 A Space Odyssey", 0, ""},
		{"Some.Film.1080p.x264-GRP.mkv", "Some Film", 0, ""},
		{"h264-aac.mp4", "h264-aac", 0, ""}, // nothing else to go by
		{"1080p.mkv", "1080p", 0, ""},
		{"Charlotte's Web (2006).mkv", "Charlotte's Web", 2006, ""},
		{"The.Wire.S03E11.Middle.Ground.WEB.x264.mkv", "Middle Ground", 0, "series:The Wire > season:Season 3 @11"},
		{"Webster.mkv", "Webster", 0, ""},
		{"1917.mkv", "1917", 0, ""},
		{"Films/clip_1920x1080.mp4", "clip 1920x1080", 0, "folder:Films @0"},
		{"Dark/Season 1/Dark.S01E02.Lies.mkv", "Lies", 0, "series:Dark > season:Season 1 @2; folder:Dark > folder:Season 1 @0"},
		{"Lost (2004)/S02/lost 2x05.mkv", "Episode 5", 2004, "series:Lost > season:Season 2 @5; folder:Lost (2004) > folder:S02 @0"},
		{"The.Wire.s03e11.720p.mkv", "Episode 11", 0, "series:The Wire > season:Season 3 @11"},
		{"Fargo/S01E01.mkv", "Episode 1", 0, "series:Fargo > season:Season 1 @1; folder:Fargo @0"},
		{"Sherlock/Specials/Sherlock S00E01 - Pilot.mkv", "Pilot", 0, "series:Sherlock > season:Specials @1; folder:Sherlock > folder:Specials @0"},
		{"S01E01.mkv", "S01E01", 0, ""}, // no series to put it in
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			d := Describe(media.Videos, tt.file, 0, &media.Info{Tags: map[string]string{"title": "Encoded by someone"}}, nil)
			if d.Title != tt.title || d.Year != tt.year || summary(d) != tt.groups {
				t.Errorf("got %q, %d, %q", d.Title, d.Year, summary(d))
			}
		})
	}
}

func TestDescribeMusic(t *testing.T) {
	tests := []struct {
		name   string
		tags   map[string]string
		title  string
		groups string
	}{
		{
			"full tags", map[string]string{"title": "Jóga", "artist": "Björk", "album": "Homogenic", "track": "2/10", "disc": "1/1", "date": "1997-09-22"},
			"Jóga", "artist:Björk > album:Homogenic @10002",
		},
		{
			"album artist wins", map[string]string{"title": "x", "artist": "Björk feat. Y", "albumartist": "Björk", "album": "Homogenic"},
			"x", "artist:Björk > album:Homogenic @0",
		},
		{
			"compilation", map[string]string{"artist": "Someone", "album": "Hits", "compilation": "1", "track": "3"},
			"01 file", "artist:Various Artists > album:Hits @3",
		},
		{"no album", map[string]string{"artist": "Someone"}, "01 file", "artist:Someone @0"},
		{"no tags", nil, "01 file", ""},
		{"silly numbers", map[string]string{"artist": "A", "album": "B", "track": "-3", "disc": "99999999999"}, "01 file", "artist:A > album:B @0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Describe(media.Music, "01 file.flac", 0, &media.Info{Tags: tt.tags}, nil)
			if d.Title != tt.title || summary(d) != tt.groups {
				t.Errorf("got %q, %q", d.Title, summary(d))
			}
		})
	}
}

func TestDescribePhoto(t *testing.T) {
	taken := time.Date(2024, 7, 14, 18, 30, 5, 0, time.UTC)
	d := Describe(media.Photos, "IMG_1.jpg", 0, &media.Info{Taken: taken}, nil)
	if want := fmt.Sprintf("year:2024 > month:July 2024 @%d", taken.Unix()); summary(d) != want {
		t.Errorf("got %q, want %q", summary(d), want)
	}

	// Without EXIF, the file's date in local time decides the month.
	modified := time.Date(2023, 12, 31, 23, 59, 0, 0, time.Local)
	d = Describe(media.Photos, "IMG_2.jpg", modified.UnixNano(), &media.Info{}, nil)
	if !strings.HasPrefix(summary(d), "year:2023 > month:December 2023") {
		t.Errorf("got %q", summary(d))
	}
}

func TestGroupKeyMergesSpellings(t *testing.T) {
	for _, same := range [][2]string{{"The Beatles", "the  beatles"}, {"AC/DC", "ACDC"}, {"Mr. Robot", "Mr Robot"}} {
		if groupKey(same[0]) != groupKey(same[1]) {
			t.Errorf("%q and %q are kept apart", same[0], same[1])
		}
	}
	if groupKey("!!!") == groupKey("???") || groupKey("Björk") == groupKey("Bjork") {
		t.Error("different names were merged")
	}
}

func TestPrintable(t *testing.T) {
	if got := printable("a\x00b\xffc\nd"); got != "a b\uFFFDc d" {
		t.Errorf("got %q", got)
	}
}

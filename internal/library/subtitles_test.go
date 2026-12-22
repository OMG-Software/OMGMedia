package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// subtitles describes the subtitles of each film, and returns their IDs by
// path.
func (f *fixture) subtitles() (films map[string]string, ids map[string]string) {
	f.t.Helper()
	files, err := f.store.Files(f.t.Context(), f.lib.ID)
	f.must(err)
	films, ids = map[string]string{}, map[string]string{}
	for _, file := range files {
		var all []string
		for _, s := range file.Subtitles {
			about := strings.TrimSpace(s.Path + " " + s.Language)
			for _, flag := range []struct {
				is   bool
				name string
			}{{s.Forced, "forced"}, {s.HearingImpaired, "hi"}, {s.Default, "default"}} {
				if flag.is {
					about += " " + flag.name
				}
			}
			all = append(all, about)
			ids[s.Path] = s.ID
		}
		films[file.Path] = strings.Join(all, ", ")
	}
	return films, ids
}

func TestSubtitleFiles(t *testing.T) {
	odd := "\xff\xfe odd" // not text
	if runtime.GOOS == "windows" {
		odd = "ÿþ odd" // every name there is
	}
	f := newFixture(t, media.Videos)
	for _, name := range []string{
		"A Film (2020)/A Film (2020).mkv", "Show/Season 1/Show S01E01.mkv", "Show/Season 1/Show S01E02.mkv", "loose.mp4", odd + ".mp4",
	} {
		f.write(name, name)
	}
	for _, name := range []string{
		"A Film (2020)/A Film (2020).en.srt", "A Film (2020)/A Film (2020).fr.forced.srt", "A Film (2020)/Another.srt", "A Film (2020)/.A Film (2020).de.srt",
		"A Film (2020)/Subs/3_English,SDH.srt", "A Film (2020)/Subs/readme.txt", "A Film (2020)/Other/A Film (2020).es.srt",
		"A Film (2020)/A Film (2020).dvd.sub", "A Film (2020)/A Film (2020).dvd.idx",
		"Show/Season 1/Show S01E01.default.en.ass", "Show/Season 1/subtitles/Show S01E02.sdh.srt", "Show/Season 1/subtitles/Show S01E01/2_French.srt",
		"Show/Season 1/subtitles/English.srt", "loose.sub", odd + ".en.srt",
	} {
		f.write(name, name)
	}
	f.must(os.Symlink(filepath.Join(f.root, "loose.sub"), filepath.Join(f.root, "loose.en.srt")))
	f.run(Summary{Added: 5}, "A Film (2020).mkv", "Show S01E01.mkv", "Show S01E02.mkv", "loose.mp4", odd+".mp4")
	want := map[string]string{
		"A Film (2020)/A Film (2020).mkv": "A Film (2020)/A Film (2020).en.srt en, A Film (2020)/A Film (2020).fr.forced.srt fr forced, A Film (2020)/Subs/3_English,SDH.srt en hi",
		"Show/Season 1/Show S01E01.mkv":   "Show/Season 1/Show S01E01.default.en.ass en default, Show/Season 1/subtitles/Show S01E01/2_French.srt fr",
		"Show/Season 1/Show S01E02.mkv":   "Show/Season 1/subtitles/Show S01E02.sdh.srt hi",
		"loose.mp4":                       "loose.sub",
		odd + ".mp4":                      odd + ".en.srt en",
	}
	check := func(what string) map[string]string {
		t.Helper()
		got, ids := f.subtitles()
		for film, list := range want {
			if got[film] != list {
				t.Errorf("%s: %q has\n%s\nwant\n%s", what, film, got[film], list)
			}
		}
		return ids
	}
	before := check("at first")
	f.run(Summary{Unchanged: 5})

	// Changes are noticed, without reading any film again.
	f.write("loose.sub", "longer than before")
	f.write("loose.de.vtt", "new")
	f.must(os.Remove(filepath.Join(f.root, "A Film (2020)/A Film (2020).fr.forced.srt")))
	f.run(Summary{Unchanged: 5})
	want["loose.mp4"] = "loose.sub, loose.de.vtt de"
	want["A Film (2020)/A Film (2020).mkv"] = "A Film (2020)/A Film (2020).en.srt en, A Film (2020)/Subs/3_English,SDH.srt en hi"
	after := check("after changes")
	if after["loose.sub"] != before["loose.sub"] || after["loose.sub"] == "" || after["loose.de.vtt"] == after["loose.sub"] {
		t.Errorf("the IDs were %v, and are %v", before, after)
	}
	for _, file := range func() []int64 { ids := f.ids(); return []int64{ids["loose.mp4"]} }() {
		found, _, err := f.store.ItemFile(t.Context(), file)
		f.must(err)
		if s := found.Subtitles; len(s) != 2 || s[0].Size != int64(len("longer than before")) || s[0].Codec != "microdvd" {
			t.Errorf("found %+v", s)
		}
	}

	// They follow a film that's renamed along with them.
	f.rename("loose.mp4", "tight.mp4")
	f.rename("loose.sub", "tight.sub")
	f.run(Summary{Unchanged: 4, Moved: 1})
	if got, _ := f.subtitles(); got["tight.mp4"] != "tight.sub" {
		t.Errorf("after moving: %q", got["tight.mp4"])
	}
	f.must(f.store.DeleteLibrary(t.Context(), f.lib.ID))
}

func TestManySubtitleFiles(t *testing.T) {
	f := newFixture(t, media.Videos)
	f.write("a.mkv", "one")
	for i := range maxSubtitles + 20 {
		f.write(fmt.Sprintf("a.%d.srt", i), "x")
	}
	f.run(Summary{Added: 1}, "a.mkv")
	files, err := f.store.Files(t.Context(), f.lib.ID)
	f.must(err)
	if len(files[0].Subtitles) != maxSubtitles {
		t.Errorf("found %d", len(files[0].Subtitles))
	}
}

// Real files and events, so it can't fake time.
func TestManagerNoticesSubtitles(t *testing.T) {
	f := newFixture(t, media.Videos)
	f.write("a.mkv", "one")
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { (&Manager{Scanner: f.scan, Interval: time.Hour}).Run(ctx) })
	defer wg.Wait()
	defer cancel()
	eventually := func(want string) {
		t.Helper()
		got := ""
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); <-time.After(20 * time.Millisecond) {
			films, _ := f.subtitles()
			if list, ok := films["a.mkv"]; ok {
				if got = list; got == want {
					return
				}
			}
		}
		t.Fatalf("found %q, want %q", got, want)
	}
	eventually("")
	f.write("a.en.srt", "x")
	eventually("a.en.srt en")
	f.write("Subs/a.fr.srt", "x")
	eventually("a.en.srt en, Subs/a.fr.srt fr")
	f.must(os.Remove(filepath.Join(f.root, "a.en.srt")))
	eventually("Subs/a.fr.srt fr")
	if len(f.prober.probed) != 1 {
		t.Errorf("read %v", f.prober.probed)
	}
}

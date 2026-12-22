package online

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/fakeonline"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const testKey = "0123456789abcdef0123456789abcdef"

// direct hands requests to pretend services without a network, so that a test
// can have a clock of its own.
type direct struct{ s *fakeonline.Services }

func (d direct) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	in := r.Clone(r.Context())
	in.Host = r.URL.Host
	d.s.ServeHTTP(w, in)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	a := w.Result()
	a.Request = r
	return a, nil
}

type fixture struct {
	*testing.T
	db       *store.Store
	services *fakeonline.Services
	m        *Manager
	dir      string
	log      *bytes.Buffer
	pictures int // times that Changed said so

	films, music store.Library
}

// newFixture has two libraries. Run it in a bubble.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	_, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("needs ffmpeg")
	}
	f := &fixture{T: t, dir: t.TempDir(), log: &bytes.Buffer{}, services: &fakeonline.Services{
		Key:    testKey,
		Films:  []fakeonline.Entry{{Title: "Some Film", Year: 2001}, {Title: "Another Film", Year: 2005}, {Title: "Twins", Year: 1999}, {Title: "Twins", Year: 1999, Look: 1}},
		Series: []fakeonline.Entry{{Title: "Harbour", Year: 2010}},
		Albums: []fakeonline.Entry{{Artist: "The Testers", Title: "First Album", Year: 1990}, {Artist: "The Testers", Title: "Bare Album", Year: 1991, Bare: true}},
	}}
	if f.db, err = store.Open(t.Context(), filepath.Join(f.dir, "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	add := func(name string, kind media.LibraryKind) store.Library {
		l, err := f.db.AddLibrary(t.Context(), store.Library{Name: name, Kind: kind, Root: "/" + name, DLNAVisible: true})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	f.films, f.music = add("films", media.Videos), add("music", media.Music)
	f.start()
	return f
}

// start makes a manager, as when the server starts.
func (f *fixture) start() {
	f.Helper()
	cache, err := artwork.OpenCache(filepath.Join(f.dir, "artwork"), 100<<20, "ffmpeg")
	if err != nil {
		f.Fatal(err)
	}
	cache.Online = artwork.Folder(filepath.Join(f.dir, "online"))
	f.m = New(Config{
		Store: f.db, Artwork: cache, KeyFile: filepath.Join(f.dir, "tmdb.key"), Log: slog.New(slog.NewTextHandler(f.log, nil)),
		Changed: func(pictures bool) {
			if pictures {
				f.pictures++
			}
		},
	})
	f.m.ask.client.http.Transport = only{direct{f.services}}
}

// run lets the manager work for some time, and then stops it.
func (f *fixture) run(d time.Duration) {
	f.Helper()
	ctx, cancel := context.WithCancel(f.Context())
	done := make(chan error)
	go func() { done <- f.m.Run(ctx) }()
	time.Sleep(d)
	cancel()
	if err := <-done; err != nil {
		f.Error(err)
	}
}

func (f *fixture) save(l store.Library, files ...store.ScannedFile) {
	f.Helper()
	if err := f.db.SaveScanned(f.Context(), l.ID, files, time.Now()); err != nil {
		f.Fatal(err)
	}
	f.m.Look()
}

func (f *fixture) turnOn(l store.Library, on bool) {
	f.Helper()
	if err := f.m.SetLibrary(f.Context(), l.ID, on); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) setKey() {
	f.Helper()
	if err := f.m.SetKey(f.Context(), testKey); err != nil {
		f.Fatal(err)
	}
}

func aFilm(title string, year int) store.ScannedFile {
	return store.ScannedFile{
		File:        store.File{Path: title + ".mkv", Fingerprint: title},
		Info:        &media.Info{Format: "matroska,webm", Duration: time.Minute, Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264"}}},
		Description: &store.Description{Item: store.Item{Kind: media.Video, Title: title, SortTitle: title, Year: year}},
	}
}

func anEpisode(name string, number int) store.ScannedFile {
	e := aFilm(fmt.Sprint(name, " ", number), 0)
	e.Description.Series = name
	e.Description.Memberships = []store.Membership{{Path: []store.ContainerRef{
		{Kind: store.Series, Key: name, Title: name}, {Kind: store.Season, Key: name + "/1", Title: "Season 1", Position: 1},
	}, Position: number}}
	return e
}

func aSong(artist, album string, track int) store.ScannedFile {
	title := fmt.Sprint(artist, " ", album, " ", track)
	return store.ScannedFile{
		File: store.File{Path: title + ".mp3", Fingerprint: title},
		Info: &media.Info{Format: "mp3", Duration: time.Minute},
		Description: &store.Description{Item: store.Item{Kind: media.Audio, Title: title, SortTitle: title, Artist: artist, Album: album}, Memberships: []store.Membership{{Path: []store.ContainerRef{
			{Kind: store.Artist, Key: artist, Title: artist}, {Kind: store.Album, Key: artist + "/" + album, Title: album},
		}, Position: track}}},
	}
}

func (f *fixture) item(title string) store.Item {
	f.Helper()
	items, err := f.db.Search(f.Context(), title, store.Page{Limit: 10})
	if err != nil {
		f.Fatal(err)
	}
	for _, i := range items {
		if i.Title == title {
			return i
		}
	}
	f.Fatalf("there's no %q", title)
	return store.Item{}
}

// online returns the hash of the picture that an item has from the internet.
func (f *fixture) online(title string) string {
	f.Helper()
	file, _, err := f.db.ItemFile(f.Context(), f.item(title).ID)
	if err != nil {
		f.Fatal(err)
	}
	return file.Online
}

func (f *fixture) state(title string) store.OnlineQuestion {
	f.Helper()
	q, err := f.db.OnlineQuestionOf(f.Context(), f.item(title).ID, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		f.Fatal(err)
	}
	return q
}

// kept returns how many pictures there are, thumbnails left out.
func (f *fixture) kept() int {
	entries, err := os.ReadDir(filepath.Join(f.dir, "online"))
	if err != nil && !os.IsNotExist(err) {
		f.Fatal(err)
	}
	return len(entries)
}

func (f *fixture) asked(host string) int { return len(f.services.Requests(host)) }

// everythingIn puts something of every kind in both libraries.
func (f *fixture) everythingIn() {
	f.save(f.films, aFilm("Some Film", 2001), aFilm("Another Film", 2005), aFilm("Twins", 1999), aFilm("No Such Film", 2001), anEpisode("Harbour", 1), anEpisode("Harbour", 2))
	f.save(f.music, aSong("The Testers", "First Album", 1), aSong("The Testers", "First Album", 2), aSong("The Testers", "Bare Album", 1))
}

// The most important test here: without the tick box, nothing leaves.
func TestNothingLeavesWithoutTheTickBox(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.run(100 * day)
		if n := f.asked(""); n > 0 {
			t.Errorf("%d requests", n)
		}
		f.start()
		f.turnOn(f.music, true)
		f.turnOn(f.music, false)
		f.run(day)
		if n := f.asked(""); n > 0 {
			t.Errorf("%d requests after changing one's mind", n)
		}
		f.turnOn(f.music, true)
		f.run(day)
		if f.asked("musicbrainz.org") != 2 || f.asked("tvmaze") > 0 || f.asked("themoviedb") > 0 || f.asked("tmdb") > 0 {
			t.Errorf("got %d requests in all, of which %d to MusicBrainz", f.asked(""), f.asked("musicbrainz.org"))
		}
	})
}

func TestFindsPictures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.films, true)
		f.turnOn(f.music, true)
		before, err := f.db.Shared().UpdateID(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		f.run(time.Hour)
		if n := f.asked("tmdb") + f.asked("themoviedb"); n > 0 {
			t.Errorf("asked TMDB %d times without a key", n)
		}
		if one, two := f.online("The Testers First Album 1"), f.online("The Testers First Album 2"); one == "" || one != two {
			t.Errorf("an album's songs have %q and %q", one, two)
		}
		if f.online("The Testers Bare Album 1") != "" || f.state("The Testers Bare Album 1").State != store.OnlineNone {
			t.Error("a picture that isn't there was found")
		}
		if f.online("Harbour 1") != "" {
			t.Error("an episode has the poster of its series")
		}
		var series store.Container
		if all, err := f.db.Containers(t.Context(), f.films.ID, store.Series, store.Page{Limit: 10}); err != nil || len(all) != 1 {
			t.Fatal(all, err)
		} else {
			series = all[0]
		}
		inside, err := f.db.Representatives(t.Context(), series.ID)
		if err != nil {
			t.Fatal(err)
		}
		for name, poster := range map[string]func(context.Context, int64, []int64) (string, error){"users": f.db.Poster, "devices": f.db.Shared().Poster} {
			if hash, err := poster(t.Context(), series.ID, inside); hash == "" || err != nil {
				t.Errorf("for %s: %q, %v", name, hash, err)
			}
		}
		if after, err := f.db.Shared().UpdateID(t.Context()); err != nil || after == before {
			t.Errorf("devices weren't told: %d, %v", after, err)
		}
		if f.pictures == 0 {
			t.Error("browsers weren't told")
		}

		f.setKey()
		f.run(time.Hour)
		if f.online("Some Film") == "" || f.online("Some Film") == f.online("Another Film") {
			t.Errorf("films have %q and %q", f.online("Some Film"), f.online("Another Film"))
		}
		if s := f.state("Twins").State; s != store.OnlineUnsure {
			t.Errorf("one of two films with the same name is %q", s)
		}
		if s := f.state("No Such Film").State; s != store.OnlineNone {
			t.Errorf("a film that isn't known is %q", s)
		}
		if n := f.kept(); n != 4 {
			t.Errorf("%d pictures are kept", n)
		}
		if s := f.m.Status(); !s.Key || len(s.Problems) > 0 {
			t.Errorf("got %+v", s)
		}

		// Not twice, whatever happens.
		so := f.asked("")
		f.m.Look()
		f.run(30 * day)
		f.start()
		f.run(30 * day)
		if n := f.asked(""); n != so {
			t.Errorf("asked %d more times", n-so)
		}
		// But once more after some months, for what wasn't found.
		f.run(60 * day)
		if n := f.asked("musicbrainz.org"); n != 3 {
			t.Errorf("asked MusicBrainz %d times", n)
		}
		if strings.Contains(f.log.String(), testKey) || strings.Contains(f.log.String(), "Film") || strings.Contains(f.log.String(), "Testers") {
			t.Errorf("the log says too much: %s", f.log)
		}
	})
}

// Nothing is asked about what has a picture of its own, nor about its spelling.
func TestOwnPicturesComeFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		beside, inside := aSong("The Testers", "First Album", 1), aSong("The Testers", "First Album", 2)
		inside.Info.Streams = []media.Stream{{Type: media.VideoStream, Codec: "mjpeg", Cover: true}}
		sidecar := aFilm("Some Film", 2001)
		sidecar.Sidecar = "poster.jpg"
		beside.Sidecar = ""
		f.save(f.music, beside, inside)
		f.save(f.films, sidecar, aFilm("Another Film", 2005))
		chosen := f.item("Another Film")
		if err := f.db.SetPicture(t.Context(), chosen, []byte("jpeg")); err != nil {
			t.Fatal(err)
		}
		f.turnOn(f.films, true)
		f.turnOn(f.music, true)
		f.setKey()
		so := f.asked("")
		f.run(day)
		if n := f.asked(""); n != so {
			t.Errorf("%d requests", n-so)
		}
		if err := f.db.SetPicture(t.Context(), chosen, nil); err != nil {
			t.Fatal(err)
		}
		f.m.Look()
		f.run(day)
		if f.online("Another Film") == "" {
			t.Error("nothing was found once the user's picture had gone")
		}
		if err := f.db.SetPicture(t.Context(), chosen, []byte("jpeg")); err != nil {
			t.Fatal(err)
		}
		f.m.Look()
		f.run(time.Hour)
		if f.kept() != 0 {
			t.Error("a picture that nobody sees is kept")
		}
	})
}

func TestTurningItOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.films, true)
		f.turnOn(f.music, true)
		f.setKey()
		f.run(time.Hour)
		so := f.asked("")
		f.turnOn(f.music, false)
		if f.online("The Testers First Album 1") != "" {
			t.Error("a picture is still shown")
		}
		f.run(time.Hour)
		if f.online("Some Film") == "" {
			t.Error("another library lost its pictures")
		}
		if n := f.kept(); n != 3 {
			t.Errorf("%d pictures are kept", n)
		}
		if f.asked("") != so {
			t.Error("asked again")
		}
		// In the middle of asking, too.
		f.services.Change(func(s *fakeonline.Services) {
			s.Answer = func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Host == "archive.org" {
					f.turnOn(f.music, false)
				}
				return false
			}
		})
		f.turnOn(f.music, true)
		f.run(time.Hour)
		if f.asked("pretend.archive.org") != 1 { // the time before
			t.Error("the request went on")
		}
		if f.online("The Testers First Album 1") != "" || f.kept() != 3 {
			t.Error("the answer was kept")
		}
	})
}

func TestRefusing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.music, true)
		f.run(time.Hour)
		q := f.state("The Testers First Album 2")
		if q.State != store.OnlineFound {
			t.Fatalf("got %+v", q)
		}
		so := f.asked("")
		if err := f.m.Refuse(t.Context(), q.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.m.AgainFor(t.Context(), f.music.ID); err != nil { // which goes for everything else
			t.Fatal(err)
		}
		f.run(50 * day)
		if f.online("The Testers First Album 1") != "" || f.kept() != 0 {
			t.Error("a wrong picture is still there")
		}
		if n := f.asked(""); n != so+2 { // about the bare album
			t.Errorf("asked %d more times", n-so)
		}
		f.turnOn(f.music, false)
		f.turnOn(f.music, true)
		f.run(120 * day)
		if f.online("The Testers First Album 1") != "" {
			t.Error("the wrong picture came back")
		}
		if err := f.m.Again(t.Context(), q.ID); err != nil {
			t.Fatal(err)
		}
		f.run(time.Hour)
		if f.online("The Testers First Album 1") == "" {
			t.Error("asking again found nothing")
		}
	})
}

// TMDB lets nobody keep anything for more than six months.
func TestSixMonths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.films, true)
		f.setKey()
		f.run(time.Hour)
		old := f.online("Some Film")
		f.services.Change(func(s *fakeonline.Services) { s.Films[0].Look = 7 })
		f.run(170 * day)
		if now := f.online("Some Film"); now == "" || now == old {
			t.Errorf("went from %q to %q", old, now)
		}
		if n := f.kept(); n != 3 {
			t.Errorf("%d pictures are kept", n)
		}

		// Also if it can't be reached.
		f.services.Change(func(s *fakeonline.Services) {
			s.Answer = func(w http.ResponseWriter, r *http.Request) bool {
				if strings.Contains(r.Host, "tmdb") || strings.Contains(r.Host, "themoviedb") {
					w.WriteHeader(http.StatusServiceUnavailable)
					return true
				}
				return false
			}
		})
		if f.run(100 * day); f.online("Some Film") == "" {
			t.Error("it was forgotten far too early")
		}
		if f.run(80 * day); f.online("Some Film") != "" || f.kept() != 1 {
			t.Errorf("%d pictures are kept", f.kept())
		}
		if s := f.m.Status(); !slices.Equal(s.Problems, []string{"TMDB is busy."}) {
			t.Errorf("got %+v", s)
		}

		// And if the server wasn't on.
		f.services.Change(func(s *fakeonline.Services) { s.Answer = nil })
		if f.run(4 * time.Hour); f.online("Some Film") == "" { // the longest pause, and a bit
			t.Fatal("it didn't come back")
		}
		time.Sleep(180 * day)
		f.services.Change(func(s *fakeonline.Services) { s.Key = "another" })
		f.start()
		if f.run(time.Minute); f.online("Some Film") != "" || f.kept() != 1 {
			t.Errorf("%d pictures are kept", f.kept())
		}
	})
}

func TestKeyForTMDB(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.films, true)
		for _, wrong := range []string{"", "hello", strings.Repeat("f", 32)} {
			err := f.m.SetKey(t.Context(), wrong)
			if _, ok := errors.AsType[KeyError](err); !ok || f.m.Status().Key || wrong != "" && strings.Contains(err.Error(), wrong) {
				t.Errorf("%q: %v", wrong, err)
			}
		}
		f.setKey()
		f.run(time.Hour)
		if f.online("Some Film") == "" {
			t.Fatal("no poster")
		}
		f.start()
		if !f.m.Status().Key {
			t.Error("the key was forgotten")
		}
		if err := f.m.RemoveKey(t.Context()); err != nil {
			t.Fatal(err)
		}
		if f.online("Some Film") != "" || f.m.Status().Key {
			t.Error("something from TMDB is still used")
		}
		so := f.asked("tmdb") + f.asked("themoviedb")
		f.run(120 * day)
		if n := f.asked("tmdb") + f.asked("themoviedb"); n != so || f.kept() != 1 {
			t.Errorf("%d more requests, and %d pictures are kept", n-so, f.kept())
		}
		if _, err := os.Stat(filepath.Join(f.dir, "tmdb.key")); !os.IsNotExist(err) {
			t.Error("the key is still there")
		}

		// One that TMDB has withdrawn.
		f.setKey()
		f.services.Change(func(s *fakeonline.Services) { s.Key = "another" })
		so = f.asked("themoviedb")
		f.run(100 * day)
		if n := f.asked("themoviedb"); n != so+1 {
			t.Errorf("asked %d times with a key that's no good", n-so)
		}
		if s := f.m.Status(); !slices.Equal(s.Problems, []string{"TMDB doesn't accept the key any more."}) {
			t.Errorf("got %+v", s)
		}
	})
}

// The services say how often they may be asked.
func TestPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.services.Albums = nil
		var songs []store.ScannedFile
		for i := range 200 {
			songs = append(songs, aSong("Someone", fmt.Sprint("Album No ", i), 1), aSong("Someone", fmt.Sprint("Album No ", i), 2))
		}
		f.save(f.music, songs...)
		f.turnOn(f.music, true)
		started := time.Now()
		f.run(2 * time.Hour)
		all := f.services.Requests("musicbrainz.org")
		if len(all) != 200 {
			t.Fatalf("%d requests", len(all))
		}
		if at := all[0].At.Sub(started); at > usual.settle+time.Second {
			t.Errorf("it took %v to begin", at)
		}
		for i := range all[1:] {
			if apart := all[i+1].At.Sub(all[i].At); apart < time.Second || apart > 5*time.Second {
				t.Errorf("two requests are %v apart", apart)
			}
		}
	})
}

func TestBackingOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.films, true)
		f.turnOn(f.music, true)
		f.services.Answer = func(w http.ResponseWriter, r *http.Request) bool {
			switch r.Host {
			case "musicbrainz.org":
				w.WriteHeader(http.StatusServiceUnavailable)
				return true
			case "api.tvmaze.com":
				if len(f.services.Requests("api.tvmaze.com")) == 1 {
					w.Header().Set("Retry-After", "7200")
					w.WriteHeader(http.StatusTooManyRequests)
					return true
				}
			}
			return false
		}
		f.run(day)
		// After 1, 2, 4, 8, 16, 32, 64 and 128 minutes, and then every three hours or so.
		all := f.services.Requests("musicbrainz.org")
		if len(all) < 11 || len(all) > 16 {
			t.Errorf("%d requests in a day to a service that's down", len(all))
		}
		if apart := all[1].At.Sub(all[0].At); apart < time.Minute || apart > 2*time.Minute {
			t.Errorf("tried again after %v", apart)
		}
		tv := f.services.Requests("api.tvmaze.com")
		if len(tv) != 2 || tv[1].At.Sub(tv[0].At) < 2*time.Hour {
			t.Errorf("%d requests to a service that wants to be left alone", len(tv))
		}
		if s := f.m.Status(); !slices.Equal(s.Problems, []string{"MusicBrainz is busy."}) {
			t.Errorf("got %+v", s)
		}
		f.services.Change(func(s *fakeonline.Services) { s.Answer = nil })
		f.run(4 * time.Hour) // the longest pause, and a bit
		if f.online("The Testers First Album 1") == "" || len(f.m.Status().Problems) > 0 {
			t.Errorf("it didn't get going again: %+v", f.m.Status())
		}
	})
}

// MusicBrainz often says that it's busy, and to try again in a second.
func TestBusyForAMoment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.music, true)
		busy := 0
		f.services.Answer = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Host != "musicbrainz.org" || busy == 3 {
				return false
			}
			busy++
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		f.run(3 * time.Minute)
		if f.online("The Testers First Album 1") == "" {
			t.Errorf("there's no cover yet: %+v", f.m.Status())
		}
		all := f.services.Requests("musicbrainz.org")
		for i := range 3 {
			if apart := all[i+1].At.Sub(all[i].At); apart < shortPause<<i {
				t.Errorf("tried again after %v", apart)
			}
		}
	})
}

// A picture that's locked away is no reason to doubt the key.
func TestLockedPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.setKey()
		f.turnOn(f.films, true)
		f.services.Answer = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Host != "image.tmdb.org" {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		f.run(10 * time.Minute)
		if s := f.m.Status(); len(s.Problems) > 0 {
			t.Errorf("got %+v", s)
		}
		counts, err := f.db.OnlineCounts(t.Context())
		if err != nil || !slices.ContainsFunc(counts, func(c store.OnlineCount) bool { return c.Kind == store.OnlineFilm && c.State == store.OnlineFailed }) {
			t.Errorf("got %+v, %v", counts, err)
		}
	})
}

// Something can be wrong with one answer, or with all of them.
func TestBadAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.services.Answer = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Host == "pretend.archive.org" {
				_, _ = w.Write([]byte("<html>This isn't a picture</html>"))
				return true
			}
			return false
		}
		f.everythingIn()
		f.turnOn(f.music, true)
		f.run(30 * time.Minute)
		if q := f.state("The Testers First Album 1"); q.State != store.OnlineFailed || q.Error != "What the Cover Art Archive sent isn't a picture." || q.Attempts != 1 {
			t.Errorf("got %+v", q)
		}
		f.run(60 * day)
		if n := f.asked("pretend.archive.org"); n < 5 || n > 9 {
			t.Errorf("tried %d times", n)
		}
		f.services.Change(func(s *fakeonline.Services) { s.Answer = nil })
		if err := f.m.AgainFor(t.Context(), f.music.ID); err != nil {
			t.Fatal(err)
		}
		f.run(time.Hour)
		if f.online("The Testers First Album 1") == "" {
			t.Error("asking again found nothing")
		}
	})
}

// What's called something else is something else.
func TestEdits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.save(f.films, aFilm("Some Film", 2001))
		f.turnOn(f.films, true)
		f.setKey()
		f.run(time.Hour)
		old := f.online("Some Film")
		item := f.item("Some Film")
		file, info, err := f.db.ItemFile(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		f.save(f.films, store.ScannedFile{File: file, Info: info, Description: aFilm("Another Film", 2005).Description})
		f.run(time.Hour)
		if now := f.online("Another Film"); now == "" || now == old || f.kept() != 1 {
			t.Errorf("went from %q to %q, and %d pictures are kept", old, now, f.kept())
		}

		// A drive that isn't there loses nothing, and nothing is asked.
		so, now := f.asked(""), f.online("Another Film")
		if err := f.db.Reconcile(t.Context(), f.films.ID, store.Reconcile{Missing: []int64{file.ID}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		f.m.Look()
		f.run(100 * day)
		if f.asked("") != so || f.kept() != 1 {
			t.Errorf("%d more requests, and %d pictures are kept", f.asked("")-so, f.kept())
		}
		file.Missing = false
		if err := f.db.Reconcile(t.Context(), f.films.ID, store.Reconcile{Present: []store.ScannedFile{{File: file}}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		f.m.Look()
		if f.run(time.Hour); f.online("Another Film") != now {
			t.Error("the poster is another")
		}

		// A library that goes takes its pictures with it.
		if err := f.db.DeleteLibrary(t.Context(), f.films.ID); err != nil {
			t.Fatal(err)
		}
		f.m.Look()
		if f.run(time.Hour); f.kept() != 0 {
			t.Error("a picture is left")
		}
	})
}

// A backup has none of the pictures.
func TestLostPictures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		f.turnOn(f.music, true)
		f.run(time.Hour)
		if err := os.RemoveAll(filepath.Join(f.dir, "online")); err != nil {
			t.Fatal(err)
		}
		f.start()
		f.run(time.Hour)
		if f.online("The Testers First Album 1") == "" || f.kept() != 1 {
			t.Error("a picture that was lost wasn't fetched again")
		}
	})
}

// Whoever watches something goes first.
func TestGivesWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.everythingIn()
		busy := true
		f.m.Quiet = func(ctx context.Context) error {
			for busy {
				if err := sleep(ctx, time.Second); err != nil {
					return err
				}
			}
			return nil
		}
		f.turnOn(f.music, true)
		if f.run(time.Hour); f.asked("") > 0 {
			t.Error("it didn't wait")
		}
		busy = false
		if f.run(time.Hour); f.online("The Testers First Album 1") == "" {
			t.Error("it didn't go on")
		}
	})
}

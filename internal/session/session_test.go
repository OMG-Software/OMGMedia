package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/dlna"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/testnet"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	ourAddress = "192.168.1.5"
	tvAddress  = "192.168.1.20"
	tvUUID     = "00112233-4455-6677-8899-aabbccddee00"
	tvID       = "dlna:" + tvUUID
)

// fixture is the whole of casting, from sessions down to a pretend TV that
// fetches files, on a network and a clock that only exist in the test.
type fixture struct {
	*testing.T
	*Manager
	network *testnet.Network
	tv      *fakerenderer.Device
	db      *store.Store
	user    store.User
	lib     store.Library
	stop    func() // the manager

	mu        sync.Mutex
	converted []transcode.Request // what was asked of the converter
	released  []string
	cantStart error // what it answers with instead
	ended     []Reason
	changes   int

	sounds map[string][]string // the languages of films to add, by title
}

// test runs a test in a bubble. The library isn't shared with devices.
func test(t *testing.T, name string, do func(f *fixture)) {
	t.Run(name, func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { do(newFixture(t)) })
	})
}

func newFixture(t *testing.T) *fixture {
	log := slog.New(slog.DiscardHandler)
	f := &fixture{T: t, network: testnet.New(t)}
	var err error
	if f.db, err = store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	if f.user, err = f.db.AddUser(t.Context(), store.User{Name: "jo", PasswordHash: "x", Role: store.Viewer}, false); err != nil {
		t.Fatal(err)
	}
	if f.lib, err = f.db.AddLibrary(t.Context(), store.Library{Name: "Private", Kind: media.Videos, Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	f.tv = fakerenderer.New(fakerenderer.Config{Name: "TV", UUID: tvUUID, HTTP: upnp.NewHTTPClient(f.network.Dialer(tvAddress)), Log: log})
	f.run(f.tv.Run)
	f.network.Serve(t, tvAddress+":80", f.tv.Handler())

	client := upnp.NewHTTPClient(f.network.Dialer(ourAddress))
	events := &gena.Subscriber{HTTP: client, Log: log}
	registry := &renderer.Registry{}
	book, err := device.OpenBook(t.Context(), f.db, device.LoadProfiles(filepath.Join(t.TempDir(), "profiles"), log), log)
	if err != nil {
		t.Fatal(err)
	}
	registry.Changed = func() { book.Found(registry.List()) }
	finder := dlna.NewFinder(dlna.Config{
		Client: &upnp.Client{HTTP: client}, Events: events, Log: log,
		Here: func(netip.Addr) (netip.AddrPort, error) { return netip.MustParseAddrPort(ourAddress + ":8200"), nil },
	}, registry)
	f.run(finder.Run)
	f.Manager = &Manager{
		Store: f.db, Renderers: registry, Devices: book, Signer: auth.NewSigner([]byte("key")), Log: log,
		Address: func(_ netip.Addr, token string) (string, error) {
			return "http://" + ourAddress + ":8200" + mediaserver.CastPath + token + "/", nil
		},
		Changed: func() { f.mu.Lock(); f.changes++; f.mu.Unlock() },
		Ended:   func(_ Session, why Reason) { f.mu.Lock(); f.ended = append(f.ended, why); f.mu.Unlock() },
	}
	f.stop = f.run(f.Manager.Run)
	texts, err := subtitle.OpenCache(t.TempDir(), 1<<20, "none", log)
	if err != nil {
		t.Fatal(err)
	}
	f.run(texts.Run)
	f.ReadSubtitles = func(ctx context.Context, film subtitle.Film, track media.Subtitle) error {
		_, err := texts.All(ctx, film, track)
		return err
	}
	server := mediaserver.New(mediaserver.Config{
		Library: f.db.Shared(), UUID: "x", Name: "x", Log: log, Cast: f.File, Copies: copies{f}, Notify: events, Subtitles: texts,
	}).Handler()
	f.network.Serve(t, ourAddress+":8200", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Real conversions need processes, which don't go with a pretend clock.
		parts := strings.Split(r.URL.Path, "/")
		switch name := parts[len(parts)-1]; {
		case strings.HasPrefix(name, "converted."), name == mediaserver.CastPlaylist:
			c, err := f.File(r.Context(), parts[len(parts)-2])
			if err != nil || c.Name() != name {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", "*")
			if name == mediaserver.CastPlaylist {
				_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\n"+c.Job+".m4s\n")
			}
			return
		case strings.HasSuffix(name, ".m4s"):
			w.Header().Set("Access-Control-Allow-Origin", "*")
			return
		}
		server.ServeHTTP(w, r)
	}))
	finder.Heard(ssdp.Announcement{Type: dlna.Type, ID: tvUUID, Location: "http://" + tvAddress + "/device.xml", From: netip.MustParseAddr(tvAddress)})
	synctest.Wait()
	return f
}

// converts turns converting on. Like the real one, it can only start at some
// places: here, every ten seconds.
func (f *fixture) converts() {
	f.Outputs = func(i renderer.Info) []string {
		if i.Kind != renderer.DLNA {
			return []string{media.HLS}
		}
		return []string{media.MPEGTS, media.MP3}
	}
	f.Convert = func(_ context.Context, r transcode.Request) (string, time.Duration, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.cantStart != nil {
			return "", 0, f.cantStart
		}
		f.converted = append(f.converted, r)
		return fmt.Sprint("job-", len(f.converted)), r.Start.Truncate(10 * time.Second), nil
	}
	f.Release = func(owner string) { f.mu.Lock(); f.released = append(f.released, owner); f.mu.Unlock() }
}

// run runs a task until the test ends, or the function returned is called.
func (f *fixture) run(task func(context.Context) error) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := task(ctx); err != nil {
			f.Error(err)
		}
	}()
	stop := func() { cancel(); <-done }
	f.Cleanup(stop)
	return stop
}

// add adds files, whose names start with their series or album and then a
// slash. Those with AVI in the name can't be played. It returns their IDs.
func (f *fixture) add(kind media.Kind, length time.Duration, names ...string) (ids []int64) {
	f.Helper()
	var files []store.ScannedFile
	for _, name := range names {
		group, title, _ := strings.Cut(name, "/")
		extension, codec, stream := ".mp4", "h264", media.VideoStream
		if kind == media.Audio {
			extension, codec, stream = ".mp3", "mp3", media.AudioStream
		}
		if strings.Contains(name, "AVI") {
			if extension = ".avi"; kind == media.Audio {
				extension = ".flac"
			}
		}
		if strings.Contains(name, "photo") {
			extension, kind = ".jpg", media.Photo
		}
		path := strings.ReplaceAll(name, "/", "-") + extension
		if err := os.WriteFile(filepath.Join(f.lib.Root, path), []byte("contents of "+name), 0o600); err != nil {
			f.Fatal(err)
		}
		d := &store.Description{Item: store.Item{Kind: kind, Title: title, SortTitle: title, Duration: length}}
		if kind == media.Video {
			d.Series = group
		}
		d.Memberships = []store.Membership{{Path: []store.ContainerRef{{Kind: store.Folder, Key: group, Title: group}}, Position: len(files)}}
		streams := []media.Stream{{Type: stream, Codec: codec, Width: 1920, Height: 1080, Channels: 2, SampleRate: 48000}}
		for i, language := range f.sounds[title] {
			streams = append(streams, media.Stream{Index: i + 1, Type: media.AudioStream, Codec: "aac", Channels: 2, SampleRate: 48000, Language: language})
		}
		files = append(files, store.ScannedFile{
			File: store.File{Path: path, Fingerprint: path, Size: 20, Subtitles: f.beside(path)}, Description: d,
			Info: &media.Info{Format: map[string]string{".avi": "avi", ".flac": "flac", ".mp4": "mov,mp4,m4a,3gp,3g2,mj2", ".mp3": "mp3", ".jpg": "jpeg_pipe"}[extension],
				Duration: length, Streams: streams},
		})
	}
	if err := f.db.SaveScanned(f.Context(), f.lib.ID, files, time.Now()); err != nil {
		f.Fatal(err)
	}
	items, _, err := f.db.Items(f.Context(), f.lib.ID, store.Page{})
	if err != nil {
		f.Fatal(err)
	}
	for _, name := range names {
		_, title, _ := strings.Cut(name, "/")
		ids = append(ids, items[slices.IndexFunc(items, func(i store.Item) bool { return i.Title == title })].ID)
	}
	return ids
}

// beside returns the subtitles in the library whose name starts with that of a
// film, and then a language.
func (f *fixture) beside(film string) (all []media.Subtitle) {
	base := strings.TrimSuffix(film, filepath.Ext(film))
	found, err := filepath.Glob(filepath.Join(f.lib.Root, base+".*.srt"))
	if err != nil {
		f.Fatal(err)
	}
	for _, path := range found {
		name := filepath.Base(path)
		all = append(all, media.Subtitle{Path: name, Codec: "subrip", Language: strings.Split(name, ".")[1]})
	}
	return all
}

// folder returns the queue of a folder, starting at an item.
func (f *fixture) folder(index int) Place {
	all, err := f.db.Containers(f.Context(), f.lib.ID, store.Folder, store.Page{})
	if err != nil || len(all) != 1 {
		f.Fatal(all, err)
	}
	return Place{fmt.Sprintf("/containers/%d/children", all[0].ID), index}
}

func (f *fixture) start(id int64, q Place) Session {
	f.Helper()
	s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: id, Queue: q})
	if err != nil {
		f.Fatal(err)
	}
	time.Sleep(3 * time.Second) // until it's playing
	return f.now(s.ID)
}

// now returns a session as it is now.
func (f *fixture) now(id string) Session {
	f.Helper()
	synctest.Wait()
	s, err := f.Get(id)
	if err != nil {
		f.Fatal(err)
	}
	return s
}

func (f *fixture) expect(s Session, title string, status renderer.Status, position time.Duration) {
	f.Helper()
	if s.Item.Title != title || s.Status != status || (s.Now()-position).Abs() > 5*time.Second {
		f.Errorf("got %q %s at %s with problem %q, want %q %s at %s", s.Item.Title, s.Status, s.Now(), s.Problem, title, status, position)
	}
}

// over checks that there are no sessions, and why the last ended.
func (f *fixture) over(want Reason) {
	f.Helper()
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if all := f.List(); len(all) != 0 || len(f.ended) == 0 || f.ended[len(f.ended)-1] != want {
		f.Errorf("sessions are %+v, and they ended because of %v, not %s", all, f.ended, want)
	}
}

func (f *fixture) progress(id int64) store.Progress {
	f.Helper()
	all, err := f.db.Progress(f.Context(), f.user.ID, []int64{id})
	if err != nil {
		f.Fatal(err)
	}
	return all[id]
}

func (f *fixture) saved(id int64, want time.Duration) {
	f.Helper()
	if p := f.progress(id); (p.Position-want).Abs() > 4*time.Second || p.Completed {
		f.Errorf("saved %+v, want %s", p, want)
	}
}

func ok(t *testing.T, _ Session, err error) {
	t.Helper()
	if err != nil {
		t.Error(err)
	}
}

func TestSessions(t *testing.T) {
	test(t, "controls", func(f *fixture) {
		film := f.add(media.Video, 2*time.Hour, "x/film")[0]
		s := f.start(film, Place{})
		f.expect(s, "film", renderer.Playing, 3*time.Second)
		if s.UserName != "jo" || s.Renderer.Name != "TV" || s.Duration != 2*time.Hour || s.Volume != 20 || s.Next || s.Previous {
			f.Errorf("session is %+v", s)
		}
		// The library is private, so that it can be fetched at all is down to
		// the token.
		if got := f.tv.Status(); !slices.Equal(got.Fetches, []int{206}) || !strings.HasPrefix(got.URI, "http://192.168.1.5:8200/cast/") {
			f.Errorf("the TV fetched %s with %v", got.URI, got.Fetches)
		}
		time.Sleep(time.Minute)
		f.saved(film, 63*time.Second)

		s2, err := f.Seek(f.Context(), s.ID, time.Hour)
		ok(f.T, s2, err)
		f.expect(s2, "film", renderer.Playing, time.Hour) // at once
		time.Sleep(3 * time.Second)
		f.expect(f.now(s.ID), "film", renderer.Playing, time.Hour)
		if at := f.tv.Status().Position; (at - time.Hour).Abs() > 5*time.Second {
			f.Errorf("the TV is at %s", at)
		}

		s2, err = f.SetVolume(f.Context(), s.ID, 55)
		ok(f.T, s2, err)
		s2, err = f.SetMute(f.Context(), s.ID, true)
		ok(f.T, s2, err)
		if tv := f.tv.Status(); s2.Volume != 55 || !s2.Muted || tv.Volume != 55 || !tv.Muted {
			f.Errorf("volume is %d, or %d on the TV", s2.Volume, tv.Volume)
		}

		s2, err = f.Pause(f.Context(), s.ID)
		ok(f.T, s2, err)
		time.Sleep(time.Second)
		f.expect(f.now(s.ID), "film", renderer.Paused, time.Hour)
		f.saved(film, time.Hour)
		s2, err = f.Play(f.Context(), s.ID)
		ok(f.T, s2, err)
		time.Sleep(time.Minute)
		f.expect(f.now(s.ID), "film", renderer.Playing, time.Hour+time.Minute)

		s2, err = f.Stop(f.Context(), s.ID)
		ok(f.T, s2, err)
		f.expect(s2, "film", renderer.Stopped, time.Hour+time.Minute)
		f.saved(film, time.Hour+time.Minute)
		f.over(Stopped)
		if state := f.tv.Status().State; state != "STOPPED" {
			f.Errorf("the TV is %s", state)
		}
		if _, err := f.Pause(f.Context(), s.ID); !errors.Is(err, ErrNotFound) {
			f.Errorf("pausing afterwards: %v", err)
		}

		// It carries on from there.
		f.expect(f.start(film, Place{}), "film", renderer.Playing, time.Hour+time.Minute)
	})

	test(t, "the TV's remote control", func(f *fixture) {
		ids := f.add(media.Audio, time.Hour, "x/one", "x/two")
		s := f.start(ids[0], f.folder(0))
		f.tv.PressPause()
		time.Sleep(time.Second)
		f.expect(f.now(s.ID), "one", renderer.Paused, 3*time.Second)
		f.tv.PressPlay()
		f.tv.PressVolume(70)
		time.Sleep(time.Second)
		if s := f.now(s.ID); s.Status != renderer.Playing || s.Volume != 70 {
			f.Errorf("got %+v", s)
		}
		time.Sleep(30 * time.Minute)
		f.tv.PressStop() // which mustn't lead to the next one
		time.Sleep(time.Second)
		f.over(Stopped)
		f.saved(ids[0], 30*time.Minute)
		if calls := f.tv.Status().Calls; calls[len(calls)-1] != "Play" {
			f.Errorf("the last thing the TV was told was %q", calls[len(calls)-1])
		}
	})

	test(t, "another app", func(f *fixture) {
		s := f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		f.expect(s, "film", renderer.Playing, 3*time.Second)
		f.tv.TakeOver()
		time.Sleep(2 * time.Second)
		f.over(TakenOver)
		if state := f.tv.Status().State; state != "PLAYING" {
			f.Error("the other app was interrupted")
		}
	})

	test(t, "unplugged", func(f *fixture) {
		film := f.add(media.Video, time.Hour, "x/film")[0]
		f.start(film, Place{})
		time.Sleep(10 * time.Minute)
		f.network.Unplug(tvAddress, true)
		time.Sleep(time.Minute)
		f.over(Lost)
		if p := f.progress(film); p.Position < 10*time.Minute || p.Position > 11*time.Minute {
			f.Errorf("saved %+v", p)
		}
	})

	test(t, "one session for each TV", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "x/one", "x/two")
		first := f.start(ids[0], Place{})
		second := f.start(ids[1], Place{})
		f.expect(second, "two", renderer.Playing, 3*time.Second)
		if all := f.List(); len(all) != 1 || all[0].ID == first.ID || f.ended[0] != Replaced {
			f.Errorf("sessions are %+v", all)
		}
	})

	test(t, "shutting down", func(f *fixture) {
		film := f.add(media.Video, time.Hour, "x/film")[0]
		f.start(film, Place{})
		time.Sleep(20 * time.Minute)
		f.stop()
		f.saved(film, 20*time.Minute)
		if state := f.tv.Status().State; state != "STOPPED" {
			f.Errorf("the TV is %s", state)
		}
		if _, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film}); !errors.Is(err, ErrStopping) {
			f.Errorf("starting afterwards: %v", err)
		}
	})
}

func TestQueue(t *testing.T) {
	test(t, "an album", func(f *fixture) {
		// Nobody is watching: this has to carry on by itself.
		ids := f.add(media.Audio, 3*time.Minute, "x/one", "x/two AVI", "x/three", "x/four")
		s := f.start(ids[0], f.folder(0))
		if s.Previous || !s.Next {
			f.Errorf("before and after: %v, %v", s.Previous, s.Next)
		}
		time.Sleep(3 * time.Minute)
		s = f.now(s.ID)
		f.expect(s, "three", renderer.Playing, 2*time.Second)
		if !strings.Contains(s.Problem, "two AVI") || s.Queue.Index != 2 {
			f.Errorf("problem is %q, at %+v", s.Problem, s.Queue)
		}
		time.Sleep(3 * time.Minute)
		s = f.now(s.ID)
		f.expect(s, "four", renderer.Playing, 4*time.Second)
		if s.Next || !s.Previous || s.Problem != "" {
			f.Errorf("last is %+v", s)
		}
		time.Sleep(3 * time.Minute)
		f.over(Finished)
		if p := f.progress(ids[0]); p != (store.Progress{}) {
			f.Errorf("saved a place in a song: %+v", p)
		}
	})

	test(t, "next and previous", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "x/one", "x/two", "x/three AVI")
		s := f.start(ids[0], f.folder(0))
		_, err := f.Skip(f.Context(), s.ID, -1)
		if !errors.Is(err, ErrNoNeighbour) {
			f.Errorf("before the first: %v", err)
		}
		s2, err := f.Skip(f.Context(), s.ID, 1)
		ok(f.T, s2, err)
		time.Sleep(3 * time.Second)
		f.expect(f.now(s.ID), "two", renderer.Playing, 3*time.Second)
		_, err = f.Skip(f.Context(), s.ID, 1)
		if _, unsupported := errors.AsType[*UnsupportedError](err); !unsupported {
			f.Errorf("the next can't be played: %v", err)
		}
		f.expect(f.now(s.ID), "two", renderer.Playing, 3*time.Second) // undisturbed
		s2, err = f.Skip(f.Context(), s.ID, -1)
		ok(f.T, s2, err)
		time.Sleep(3 * time.Second)
		f.expect(f.now(s.ID), "one", renderer.Playing, 3*time.Second)
	})

	test(t, "episodes but not films", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "Show/1", "Show/2")
		s := f.start(ids[0], f.folder(0))
		f.tv.Skip(59*time.Minute + 55*time.Second)
		time.Sleep(10 * time.Second)
		f.expect(f.now(s.ID), "2", renderer.Playing, 3*time.Second)
		if p := f.progress(ids[0]); !p.Completed || p.Position != 0 {
			f.Errorf("the first is %+v", p)
		}
	})
	test(t, "films", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "/1", "/2")
		f.start(ids[0], f.folder(0))
		f.tv.Skip(59*time.Minute + 55*time.Second)
		time.Sleep(10 * time.Second)
		f.over(Finished)
	})

	test(t, "nothing that can be played", func(f *fixture) {
		names := []string{"x/00"}
		for i := range 30 {
			names = append(names, fmt.Sprintf("x/%02d AVI", i+1))
		}
		ids := f.add(media.Audio, time.Minute, names...)
		f.start(ids[0], f.folder(0))
		time.Sleep(time.Minute)
		f.over(Finished)
	})

	test(t, "a library that changes", func(f *fixture) {
		ids := f.add(media.Audio, time.Minute, "x/b", "x/c")
		s := f.start(ids[0], Place{fmt.Sprintf("/libraries/%d/items", f.lib.ID), 0})
		f.add(media.Audio, time.Minute, "x/a") // which comes first, so the others move
		time.Sleep(time.Minute)
		if s = f.now(s.ID); s.Item.Title != "c" || s.Queue.Index != 2 {
			f.Errorf("went on to %q at %d", s.Item.Title, s.Queue.Index)
		}
	})

	test(t, "a long list", func(f *fixture) {
		var names []string
		for i := range 250 {
			names = append(names, fmt.Sprintf("x/%03d", i))
		}
		ids := f.add(media.Audio, time.Minute, names...)
		s := f.start(ids[99], Place{fmt.Sprintf("/libraries/%d/items", f.lib.ID), 99})
		for i, step := range []int{1, 1, -1, -1, -1} {
			s2, err := f.Skip(f.Context(), s.ID, step)
			ok(f.T, s2, err)
			if want := []string{"100", "101", "100", "099", "098"}[i]; s2.Item.Title != want {
				f.Errorf("got %q, want %q", s2.Item.Title, want)
			}
		}
	})

	test(t, "a playlist", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "/one", "/two", "/three", "/four")
		id, err := f.db.AddPlaylist(f.Context(), f.user.ID, "List")
		if err != nil {
			f.Fatal(err)
		}
		if _, err := f.db.AddToPlaylist(f.Context(), id, []int64{ids[2], ids[0], ids[1], ids[3], ids[0]}); err != nil {
			f.Fatal(err)
		}
		list := fmt.Sprintf("/playlists/%d/items", id)
		entries := func() []int64 {
			l, err := f.db.PlaylistItems(f.Context(), id, nil, store.Page{})
			if err != nil {
				f.Fatal(err)
			}
			return l.Entries
		}
		skip := func(s Session, step int, want string) Session {
			f.Helper()
			s, err := f.Skip(f.Context(), s.ID, step)
			ok(f.T, s, err)
			if s.Item.Title != want {
				f.Errorf("got %q, want %q", s.Item.Title, want)
			}
			return s
		}
		e := entries()
		s := f.start(ids[2], Place{list, 0})
		// It carries on by itself, even though these are films.
		f.tv.Skip(59*time.Minute + 55*time.Second)
		time.Sleep(10 * time.Second)
		f.expect(f.now(s.ID), "one", renderer.Playing, 3*time.Second)

		// What's playing moves to the end, and is the second of the two there.
		if err := f.db.MoveInPlaylist(f.Context(), id, e[1], 0); err != nil {
			f.Fatal(err)
		}
		// So the nearest is the other one, which is last but one.
		s = skip(s, -1, "four")
		s = skip(s, -1, "two")
		// Then it's taken out. What followed it is next.
		if err := f.db.RemoveFromPlaylist(f.Context(), id, []int64{e[2]}); err != nil {
			f.Fatal(err)
		}
		s = skip(s, 1, "four")
		s = skip(s, -1, "three")

		// Nobody else can play it, or play on from it, while it's private.
		other, err := f.db.AddUser(f.Context(), store.User{Name: "sam", PasswordHash: "x", Role: store.Viewer}, false)
		if err != nil {
			f.Fatal(err)
		}
		theirs, err := f.Start(f.Context(), Request{User: other, Renderer: tvID, ItemID: ids[2], Queue: Place{list, 0}})
		if err != nil || f.now(theirs.ID).Next {
			f.Errorf("someone else has a next one: %v", err)
		}
		s = f.start(ids[2], Place{list, 0})
		if err := f.db.DeletePlaylist(f.Context(), id); err != nil {
			f.Fatal(err)
		}
		if _, err := f.Skip(f.Context(), s.ID, 1); !errors.Is(err, ErrNoNeighbour) {
			f.Errorf("after deleting it: %v", err)
		}
	})

	test(t, "shuffled", func(f *fixture) {
		names := []string{"x/00"}
		for i := range 20 {
			names = append(names, fmt.Sprintf("x/%02d", i+1))
		}
		f.add(media.Audio, time.Minute, names...)
		for _, list := range []string{fmt.Sprintf("/libraries/%d/items?shuffle=5", f.lib.ID), f.folder(0).List + "?shuffle=5"} {
			first, err := f.db.ShuffledItems(f.Context(), f.lib.ID, 5, store.Page{Limit: 1})
			if err != nil {
				f.Fatal(err)
			}
			s := f.start(first.Items[0].ID, Place{list, 0})
			played := []string{s.Item.Title}
			for s.Next {
				if s, err = f.Skip(f.Context(), s.ID, 1); err != nil {
					f.Fatal(err)
				}
				s = f.now(s.ID)
				played = append(played, s.Item.Title)
			}
			inOrder := slices.IsSorted(played)
			slices.Sort(played)
			if len(slices.Compact(played)) != len(names) || inOrder {
				f.Errorf("played %v", played)
			}
		}
	})

	test(t, "queues that don't exist", func(f *fixture) {
		id := f.add(media.Audio, time.Minute, "x/a")[0]
		for _, list := range []string{
			"nonsense", "/", "/users", "/libraries/x/items", "/libraries/1/containers", "/containers/1", "//evil.example/search?q=a",
			"http://evil.example/search?q=a", "/search?q=" + strings.Repeat("x", 300), "%",
			"/playlists/1", "/playlists/x/items", "/libraries/1/items?shuffle=x", "//evil.example/libraries/1/items",
		} {
			if _, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: id, Queue: Place{list, 0}}); !errors.Is(err, ErrList) {
				f.Errorf("%q: %v", list, err)
			}
		}
		// A place that isn't there only means that nothing follows.
		for _, q := range []Place{{"/libraries/99/items", 0}, {"/search?q=a", 5000}, {"/search?q=a", -5}} {
			if s := f.start(id, q); s.Next || s.Previous {
				f.Errorf("%+v leads somewhere", q)
			}
		}
	})
}

// A file on a device can't be moved or deleted, but only for as long as it's
// there.
func TestUsing(t *testing.T) {
	test(t, "a film", func(f *fixture) {
		s := f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		file := filepath.Join(f.lib.Root, "x-film.mp4")
		if got := f.Using(file); !slices.Equal(got, []string{s.Renderer.Name}) {
			f.Errorf("while playing: %v", got)
		}
		if got := f.Using(file + "x"); len(got) != 0 {
			f.Errorf("another file: %v", got)
		}
		if _, err := f.Stop(f.Context(), s.ID); err != nil {
			f.Fatal(err)
		}
		synctest.Wait()
		if got := f.Using(file); len(got) != 0 {
			f.Errorf("afterwards: %v", got)
		}
	})
}

// TestAwkwardDevices is about TVs that don't do as they're told.
func TestAwkwardDevices(t *testing.T) {
	const start = 40 * time.Minute
	resume := func(f *fixture, b fakerenderer.Behaviour) Session {
		film := f.add(media.Video, time.Hour, "x/film")[0]
		if err := f.db.SetProgress(f.Context(), f.user.ID, film, store.Progress{Position: start}); err != nil {
			f.Fatal(err)
		}
		f.tv.Behave(b)
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film})
		if err != nil {
			f.Fatal(err)
		}
		f.expect(s, "film", renderer.Loading, start) // where it's going to be
		return s
	}
	for name, b := range map[string]fakerenderer.Behaviour{
		"refuses to seek at first":  {SeekAfter: 3 * time.Second},
		"pretends to seek at first": {IgnoreSeek: 3 * time.Second},
		"slow to start":             {StartDelay: 20 * time.Second},
		"not ready to play":         {NotReady: 4 * time.Second},
		"slow to answer":            {Delay: 700 * time.Millisecond},
		"no events":                 {NoEvents: true},
	} {
		test(t, name, func(f *fixture) {
			s := resume(f, b)
			time.Sleep(35 * time.Second)
			s = f.now(s.ID)
			if s.Status != renderer.Playing || s.Now() < start || s.Now() > start+40*time.Second || s.Problem != "" {
				f.Errorf("got %s at %s with problem %q", s.Status, s.Now(), s.Problem)
			}
			if at := f.tv.Status().Position; at < start-time.Second {
				f.Errorf("the TV is at %s", at)
			}
			if p := f.progress(s.Item.ID); p.Position < start {
				f.Errorf("saved %+v", p)
			}
		})
	}
	test(t, "never seeks", func(f *fixture) {
		s := resume(f, fakerenderer.Behaviour{Refuse: map[string]int{"Seek": 710}})
		time.Sleep(30 * time.Second)
		if s = f.now(s.ID); s.Status != renderer.Playing || s.Now() > time.Minute || !strings.Contains(s.Problem, "won't move") {
			f.Errorf("got %s at %s with problem %q", s.Status, s.Now(), s.Problem)
		}
		if n := strings.Count(strings.Join(f.tv.Status().Calls, " "), "Seek"); n != seekTries {
			f.Errorf("tried %d times", n)
		}
	})
	test(t, "slow to start says so", func(f *fixture) {
		s := resume(f, fakerenderer.Behaviour{StartDelay: 45 * time.Second})
		time.Sleep(slowStart + 2*time.Second)
		if s = f.now(s.ID); s.Status != renderer.Loading || !strings.Contains(s.Problem, "long time") {
			f.Errorf("got %s with problem %q", s.Status, s.Problem)
		}
		time.Sleep(20 * time.Second)
		if s = f.now(s.ID); s.Status != renderer.Playing || s.Problem != "" {
			f.Errorf("then got %s with problem %q", s.Status, s.Problem)
		}
	})

	test(t, "accepts what it can't play", func(f *fixture) {
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		s := f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		f.expect(s, "film", renderer.Loading, 0)
		time.Sleep(startGrace)
		if s = f.now(s.ID); s.Status != renderer.Stopped || !strings.Contains(s.Problem, "couldn't play") {
			f.Errorf("got %s with problem %q", s.Status, s.Problem)
		}
		// Trying again works if it has got better.
		f.tv.Behave(fakerenderer.Behaviour{})
		s2, err := f.Play(f.Context(), s.ID)
		ok(f.T, s2, err)
		time.Sleep(3 * time.Second)
		if s = f.now(s.ID); s.Status != renderer.Playing || s.Problem != "" {
			f.Errorf("got %s with problem %q", s.Status, s.Problem)
		}
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		s2, err = f.Seek(f.Context(), s.ID, time.Minute)
		ok(f.T, s2, err)
	})
	test(t, "left alone after a problem", func(f *fixture) {
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		time.Sleep(idleAfter + startGrace)
		f.over(Idle)
	})
	test(t, "a queue of things it can't play after all", func(f *fixture) {
		ids := f.add(media.Audio, time.Minute, "x/1", "x/2", "x/3")
		f.start(ids[0], f.folder(0))
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		time.Sleep(time.Minute + 3*startGrace)
		f.over(Finished)
	})

	for name, b := range map[string]fakerenderer.Behaviour{
		"refuses": {Refuse: map[string]int{"SetAVTransportURI": 716}},
		"silent":  {Silent: true},
	} {
		test(t, name, func(f *fixture) {
			film := f.add(media.Video, time.Hour, "x/film")[0]
			f.tv.Behave(b)
			_, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film})
			if _, device := errors.AsType[*DeviceError](err); !device || !strings.HasPrefix(err.Error(), "TV") {
				f.Errorf("got %v", err)
			}
			synctest.Wait()
			if len(f.List()) != 0 || len(f.ended) != 0 {
				f.Errorf("left %+v, %v", f.List(), f.ended)
			}
		})
	}
	test(t, "stopping while it's stuck", func(f *fixture) {
		s := f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		f.tv.Behave(fakerenderer.Behaviour{Silent: true})
		go func() { _, _ = f.Pause(f.Context(), s.ID) }()
		synctest.Wait()
		begun := time.Now()
		s2, err := f.Stop(f.Context(), s.ID)
		ok(f.T, s2, err)
		if took := time.Since(begun); took > goodbyeTime+time.Second {
			f.Errorf("it took %s", took)
		}
		f.over(Stopped)
	})
}

func TestStarting(t *testing.T) {
	test(t, "what can't be started", func(f *fixture) {
		ids := f.add(media.Video, time.Hour, "x/film", "x/other AVI", "x/photo")
		s := f.start(ids[0], Place{})
		for _, tt := range []struct {
			renderer string
			item     int64
			check    func(error) bool
		}{
			{"dlna:nothing", ids[0], func(err error) bool { return errors.Is(err, ErrNoRenderer) }},
			{tvID, 999, func(err error) bool { return errors.Is(err, store.ErrNotFound) }},
			{tvID, ids[1], func(err error) bool {
				e, ok := errors.AsType[*UnsupportedError](err)
				return ok && len(e.Reasons) == 1 && strings.Contains(e.Reasons[0], "AVI")
			}},
			{tvID, ids[2], func(err error) bool { return errors.Is(err, ErrPhoto) }},
		} {
			if _, err := f.Start(f.Context(), Request{User: f.user, Renderer: tt.renderer, ItemID: tt.item}); !tt.check(err) {
				f.Errorf("%s, %d: %v", tt.renderer, tt.item, err)
			}
		}
		f.expect(f.now(s.ID), "film", renderer.Playing, 3*time.Second) // undisturbed
	})
	test(t, "a user who is removed", func(f *fixture) {
		film := f.add(media.Video, time.Hour, "x/film")[0]
		s := f.start(film, Place{})
		if _, err := f.db.AddUser(f.Context(), store.User{Name: "admin", PasswordHash: "x", Role: store.Admin}, false); err != nil {
			f.Fatal(err)
		}
		if err := f.db.DeleteUser(f.Context(), f.user.ID); err != nil {
			f.Fatal(err)
		}
		time.Sleep(time.Minute)
		f.expect(f.now(s.ID), "film", renderer.Playing, 63*time.Second)
	})
}

func TestTokens(t *testing.T) {
	test(t, "expiry", func(f *fixture) {
		film := f.add(media.Video, 10*time.Minute, "x/film")[0]
		s := f.start(film, Place{})
		token := strings.Split(f.tv.Status().URI, "/")[4]
		s2, err := f.Pause(f.Context(), s.ID)
		ok(f.T, s2, err)
		// However long the pause, the TV can go on afterwards.
		time.Sleep(10*time.Minute + tokenSlack)
		if status := f.tv.Fetch(f.Context()); status != http.StatusPartialContent {
			f.Errorf("after a long pause: status %d", status)
		}
		s2, err = f.Stop(f.Context(), s.ID)
		ok(f.T, s2, err)
		if status := f.tv.Fetch(f.Context()); status != http.StatusNotFound {
			f.Errorf("after the end: status %d", status)
		}

		for _, bad := range []string{token[1:], token + "x", "x", f.Signer.Sign(film, time.Now().Add(-time.Second)),
			auth.NewSigner([]byte("guess")).Sign(film, time.Now().Add(time.Hour)), f.Signer.Sign(999, time.Now().Add(time.Hour))} {
			if _, err := f.File(f.Context(), bad); !errors.Is(err, store.ErrNotFound) {
				f.Errorf("%s: %v", bad, err)
			}
		}
		if c, err := f.File(f.Context(), f.Signer.Sign(film, time.Now().Add(time.Hour))); err != nil || c.File.ItemID != film {
			f.Errorf("a good one: %+v, %v", c, err)
		}
	})
}

// TestQuiet checks that browsers aren't told each second what they can work
// out.
func TestQuiet(t *testing.T) {
	test(t, "playing", func(f *fixture) {
		f.start(f.add(media.Video, 2*time.Hour, "x/film")[0], Place{})
		f.mu.Lock()
		f.changes = 0
		f.mu.Unlock()
		time.Sleep(10 * time.Minute)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.changes > 2 {
			f.Errorf("%d changes in ten minutes of nothing happening", f.changes)
		}
	})
}

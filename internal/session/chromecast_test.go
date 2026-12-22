package session

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakecast"
	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	controller "github.com/OMG-Software/OMGMedia/internal/renderer/cast"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const castAddress = "192.168.1.30"

// chromecast adds a pretend Chromecast, and returns the ID of its renderer. ca
// is what it says that it can do.
func (f *fixture) chromecast(ca string) (*fakecast.Device, string) {
	f.Helper()
	device := fakecast.New(fakecast.Config{HTTP: upnp.NewHTTPClient(f.network.Dialer(castAddress)), Log: f.Log})
	l := f.network.Listen(castAddress + ":8009")
	f.run(func(ctx context.Context) error { return device.Serve(ctx, l) })
	finder := controller.NewFinder(controller.Config{Log: f.Log, Dial: f.network.Dialer(ourAddress)}, f.Renderers)
	f.run(finder.Run)
	const id = "00112233445566778899aabbccddeeff"
	finder.Heard(mdns.Instance{Name: "x", Port: 8009, From: netip.MustParseAddr(castAddress), Text: map[string]string{"id": id, "fn": "Kitchen", "md": "Chromecast", "ca": ca}})
	synctest.Wait()
	if _, ok := f.Renderers.Get("cast:" + id); !ok {
		f.Fatal("the Chromecast wasn't found")
	}
	return device, "cast:" + id
}

func TestChromecast(t *testing.T) {
	test(t, "a converted film", func(f *fixture) {
		f.converts()
		device, id := f.chromecast("4101")
		f.write("x-film AVI.en.srt")
		film := f.add(media.Video, 2*time.Hour, "x/film AVI")[0]
		at := 65 * time.Second
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film, Position: &at, Subtitle: f.tracks(film)["x-film AVI.en.srt"]})
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		s = f.now(s.ID)
		// It could only start at 60 seconds.
		f.expect(s, "film AVI", renderer.Playing, 63*time.Second)
		if s.Method != playback.Remux || s.Duration != 2*time.Hour || s.Subtitle.How != playback.Text || s.Subtitle.Unsure {
			f.Errorf("session is %+v", s)
		}
		is := device.Status()
		if !strings.HasSuffix(is.URI, "/index.m3u8") || !strings.HasPrefix(is.Subtitles, "WEBVTT\n") || !slices.Equal(is.Fetches, []int{200}) || (is.Position-3*time.Second).Abs() > time.Second {
			f.Errorf("the Chromecast is %+v", is)
		}
		if _, last := f.asked(); last.Plan.Container != media.HLS {
			f.Errorf("converted to %s", last.Plan.Container)
		}
		time.Sleep(time.Minute)
		f.saved(film, 123*time.Second)

		// Moving about here starts again from there. On the device, it moves
		// within what it has.
		s, err = f.Seek(f.Context(), s.ID, time.Hour)
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, time.Hour+5*time.Second)
		if n, last := f.asked(); n != 2 || last.Start != time.Hour {
			f.Errorf("%d conversions, the last from %s", n, last.Start)
		}
		device.Skip(20 * time.Second)
		time.Sleep(3 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, time.Hour+23*time.Second)
		if n, _ := f.asked(); n != 2 {
			f.Errorf("%d conversions", n)
		}

		device.PressPause()
		time.Sleep(2 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Paused, time.Hour+23*time.Second)
		file, _, err := f.db.ItemFile(f.Context(), film)
		if err != nil {
			f.Fatal(err)
		}
		if using := f.Using(filepath.Join(f.lib.Root, file.Path)); !slices.Equal(using, []string{"Kitchen"}) {
			f.Errorf("the film is used by %v", using)
		}
		s, err = f.Stop(f.Context(), s.ID)
		ok(f.T, s, err)
		if is := device.Status(); is.App == "CC1AD845" {
			f.Error("the player is still there")
		}
	})

	test(t, "an album, with nobody watching", func(f *fixture) {
		f.converts()
		device, id := f.chromecast("2052") // a speaker
		songs := f.add(media.Audio, 3*time.Minute, "album/one", "album/two", "album/three")
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: songs[0], Queue: f.folder(0)})
		ok(f.T, s, err)
		for _, title := range []string{"one", "two", "three"} {
			time.Sleep(20 * time.Second)
			if now := f.now(s.ID); now.Item.Title != title || now.Status != renderer.Playing {
				f.Errorf("it's playing %s, want %s: %+v", now.Item.Title, title, now)
			}
			time.Sleep(161 * time.Second)
		}
		time.Sleep(20 * time.Second)
		f.over(Finished)
		if n := len(device.Status().Fetches); n != 3 {
			f.Errorf("it fetched %d things", n)
		}
	})

	test(t, "a film on a speaker", func(f *fixture) {
		f.converts()
		device, id := f.chromecast("2052")
		film := f.add(media.Video, time.Hour, "x/film")[0]
		_, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
		if err == nil || !strings.Contains(err.Error(), "can't be played on this device") {
			f.Errorf("got %v", err)
		}
		if calls := device.Status().Calls; len(calls) > 0 {
			f.Errorf("it was asked for %v", calls)
		}
	})

	for name, b := range map[string]fakecast.Behaviour{
		"refuses the original":         {OnlyPlays: ".m3u8"},
		"accepts it and then gives up": {OnlyPlays: ".m3u8", StartDelay: time.Second, LaunchDelay: 3 * time.Second},
	} {
		test(t, name, func(f *fixture) {
			f.converts()
			device, id := f.chromecast("4101")
			device.Behave(b)
			film := f.add(media.Video, time.Hour, "x/film")[0]
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
			ok(f.T, s, err)
			time.Sleep(15 * time.Second)
			if s = f.now(s.ID); s.Status != renderer.Playing || s.Method != playback.Transcode && s.Method != playback.Remux || s.Problem != "" {
				f.Errorf("session is %+v", s)
			}
		})
	}

	test(t, "another app", func(f *fixture) {
		device, id := f.chromecast("4101")
		film := f.add(media.Video, time.Hour, "x/film")[0]
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
		ok(f.T, s, err)
		time.Sleep(20 * time.Second)
		device.TakeOver()
		time.Sleep(5 * time.Second)
		f.over(TakenOver)
		if is := device.Status(); is.App != "233637DE" {
			f.Errorf("the other app was ended: %+v", is)
		}
	})

	test(t, "Wi-Fi drops out, and then for good", func(f *fixture) {
		device, id := f.chromecast("4101")
		film := f.add(media.Video, time.Hour, "x/film")[0]
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
		ok(f.T, s, err)
		time.Sleep(20 * time.Second)
		device.HangUp()
		time.Sleep(10 * time.Second)
		f.expect(f.now(s.ID), "film", renderer.Playing, 30*time.Second)
		f.network.Unplug(castAddress, true)
		time.Sleep(time.Minute)
		f.over(Lost)
		if p := f.progress(film).Position; p < 25*time.Second {
			f.Errorf("only %s was saved", p)
		}
	})
}

package session

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakefcast"
	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	controller "github.com/OMG-Software/OMGMedia/internal/renderer/fcast"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const receiverAddress = "192.168.1.40"

// receiver adds a pretend FCast receiver, and returns the ID of its renderer.
func (f *fixture) receiver(version int) (*fakefcast.Receiver, string) {
	f.Helper()
	device, err := fakefcast.New(fakefcast.Config{Version: version, HTTP: upnp.NewHTTPClient(f.network.Dialer(receiverAddress)), Log: f.Log})
	if err != nil {
		f.Fatal(err)
	}
	l := f.network.Listen(receiverAddress + ":46899")
	f.run(func(ctx context.Context) error { return device.Serve(ctx, l) })
	finder := controller.NewFinder(controller.Config{Log: f.Log, Dial: f.network.Dialer(ourAddress)}, f.Renderers)
	f.run(finder.Run)
	text := map[string]string{}
	for _, line := range device.Text() {
		name, value, _ := strings.Cut(line, "=")
		text[strings.ToLower(name)] = value
	}
	finder.Heard(mdns.Instance{Name: "FCast-Desk", Port: 46899, From: netip.MustParseAddr(receiverAddress), Text: text})
	synctest.Wait()
	for _, i := range f.Renderers.List() {
		if i.Kind == renderer.FCast {
			return device, i.ID
		}
	}
	f.Fatal("the receiver wasn't found")
	return nil, ""
}

// lasts has the pretend receiver see how long a file is, as it would in a real
// one.
func (f *fixture) lasts(name string, length time.Duration) {
	f.Helper()
	if err := os.WriteFile(filepath.Join(f.lib.Root, name), []byte("lasts "+length.String()), 0o600); err != nil {
		f.Fatal(err)
	}
}

func TestFCast(t *testing.T) {
	for name, version := range map[string]int{"version 3": 3, "version 4": 4} {
		test(t, name+", a converted film with subtitles", func(f *fixture) {
			f.converts()
			device, id := f.receiver(version)
			f.write("x-film AVI.en.srt")
			film := f.add(media.Video, 2*time.Hour, "x/film AVI")[0]
			at := 65 * time.Second
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film, Position: &at, Subtitle: f.tracks(film)["x-film AVI.en.srt"]})
			ok(f.T, s, err)
			time.Sleep(3 * time.Second)
			s = f.now(s.ID)
			f.expect(s, "film AVI", renderer.Playing, 63*time.Second) // it could only start at 60 seconds
			is := device.Status()
			if s.Duration != 2*time.Hour || !strings.HasSuffix(is.URI, "/index.m3u8") || !slices.Equal(is.Fetches, []int{200}) {
				f.Errorf("session is %+v, and the receiver %+v", s, is)
			}
			// Only version 4 has a way to send them, and it doesn't always work.
			if version == 4 && (s.Subtitle.How != playback.Text || !s.Subtitle.Unsure || !strings.Contains(is.Subtitles, "-->")) {
				f.Errorf("the subtitles are %+v, and it has %q", s.Subtitle, is.Subtitles)
			}
			if version == 3 && (s.Subtitle.How != playback.Draw || s.Method != playback.Transcode) {
				f.Errorf("the subtitles are %+v", s.Subtitle)
			}
			s, err = f.Seek(f.Context(), s.ID, time.Hour)
			ok(f.T, s, err)
			time.Sleep(3 * time.Second)
			f.expect(f.now(s.ID), "film AVI", renderer.Playing, time.Hour+3*time.Second)
			device.PressPause()
			time.Sleep(4 * time.Second) // the pretend list is so short that this could be the end
			f.expect(f.now(s.ID), "film AVI", renderer.Paused, time.Hour+3*time.Second)
			s, err = f.Stop(f.Context(), s.ID)
			ok(f.T, s, err)
			if is := device.Status(); is.State != "IDLE" {
				f.Errorf("it still plays: %+v", is)
			}
		})

		test(t, name+", an album, with nobody watching", func(f *fixture) {
			f.converts()
			device, id := f.receiver(version)
			device.Behave(fakefcast.Behaviour{PausesAtEnd: version == 3})
			songs := f.add(media.Audio, 3*time.Minute, "album/one", "album/two", "album/three")
			for _, n := range []string{"one", "two", "three"} {
				f.lasts("album-"+n+".mp3", 3*time.Minute)
			}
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

		test(t, name+", refuses the original", func(f *fixture) {
			f.converts()
			device, id := f.receiver(version)
			device.Behave(fakefcast.Behaviour{OnlyPlays: ".m3u8"})
			film := f.add(media.Video, time.Hour, "x/film")[0]
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
			ok(f.T, s, err)
			time.Sleep(15 * time.Second)
			if s = f.now(s.ID); s.Status != renderer.Playing || s.Method == playback.Direct || s.Problem != "" {
				f.Errorf("session is %+v", s)
			}
		})

		test(t, name+", the original plays from the middle", func(f *fixture) {
			device, id := f.receiver(version)
			film := f.add(media.Video, time.Hour, "x/film")[0]
			f.lasts("x-film.mp4", time.Hour)
			at := 40 * time.Minute
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film, Position: &at})
			ok(f.T, s, err)
			time.Sleep(10 * time.Second)
			f.expect(f.now(s.ID), "film", renderer.Playing, 40*time.Minute+8*time.Second)
			if is := device.Status(); (is.Position - 40*time.Minute - 8*time.Second).Abs() > 5*time.Second {
				f.Errorf("the receiver is at %s", is.Position)
			}
			device.PressStop()
			time.Sleep(10 * time.Second)
			f.over(Stopped)
			if p := f.progress(film).Position; (p - 40*time.Minute - 12*time.Second).Abs() > 8*time.Second {
				f.Errorf("saved %s", p)
			}
		})

		test(t, name+", another app", func(f *fixture) {
			device, id := f.receiver(version)
			film := f.add(media.Video, time.Hour, "x/film")[0]
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
			ok(f.T, s, err)
			time.Sleep(20 * time.Second)
			device.TakeOver()
			time.Sleep(5 * time.Second)
			f.over(TakenOver)
			if is := device.Status(); is.State != "PLAYING" {
				f.Errorf("the other app was ended: %+v", is)
			}
		})

		test(t, name+", Wi-Fi drops out, and then for good", func(f *fixture) {
			device, id := f.receiver(version)
			film := f.add(media.Video, time.Hour, "x/film")[0]
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: id, ItemID: film})
			ok(f.T, s, err)
			time.Sleep(20 * time.Second)
			device.HangUp()
			time.Sleep(10 * time.Second)
			f.expect(f.now(s.ID), "film", renderer.Playing, 30*time.Second)
			f.network.Unplug(receiverAddress, true)
			time.Sleep(time.Minute)
			f.over(Lost)
			if p := f.progress(film).Position; p < 25*time.Second {
				f.Errorf("only %s was saved", p)
			}
		})
	}
}

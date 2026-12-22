package session

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// spoken are films with sound in these languages, for fixture.add.
var spoken = map[string][]string{"one": {"eng", "ger"}, "two": {"fre", "ger"}, "three": {"eng", "fre"}}

func TestSound(t *testing.T) {
	test(t, "choosing a track", func(f *fixture) {
		f.converts()
		f.tv.SetFormats("http-get:*:video/mp4:*,http-get:*:video/mp2t:*,http-get:*:text/srt:*")
		f.write("x-one.de.forced.srt")
		f.sounds = spoken
		ids := f.add(media.Video, time.Hour, "x/one", "x/two", "x/three")
		s := f.start(ids[0], Place{})
		if s.Sound != "a1" || s.Method != playback.Direct {
			f.Errorf("session is %+v", s)
		}
		s, err := f.Seek(f.Context(), s.ID, 10*time.Minute)
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		s, err = f.SetSound(f.Context(), s.ID, "a2")
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		s = f.now(s.ID)
		if s.Sound != "a2" || s.Method != playback.Remux || s.Reasons != "you chose another sound track" || s.Status != renderer.Playing ||
			s.Now() < 10*time.Minute || s.Now() > 10*time.Minute+15*time.Second {
			f.Errorf("session is %+v, at %s", s, s.Now())
		}
		if _, last := f.asked(); last.Plan.Audio == nil || last.Plan.Audio.Index != 2 || !last.Plan.Video.Copy {
			f.Errorf("converted with %+v", last.Plan)
		}
		n, _ := f.asked()
		s, err = f.SetSound(f.Context(), s.ID, "a2")
		ok(f.T, s, err)
		if again, _ := f.asked(); again != n {
			f.Error("it started again for nothing")
		}
		for _, id := range []string{"a9", "e1", "x"} {
			if _, err := f.SetSound(f.Context(), s.ID, id); !errors.Is(err, ErrNoSound) {
				f.Errorf("%q: %v", id, err)
			}
		}
		s, err = f.SetSound(f.Context(), s.ID, "a1")
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		if s = f.now(s.ID); s.Sound != "a1" || s.Method != playback.Direct {
			f.Errorf("back to its own: %+v", s)
		}
	})

	test(t, "the next is in the same language", func(f *fixture) {
		f.converts()
		f.tv.SetFormats("http-get:*:video/mp4:*,http-get:*:video/mp2t:*")
		f.sounds = spoken
		ids := f.add(media.Video, time.Hour, "x/one", "x/two", "x/three")
		if err := f.db.SetSoundChoice(f.Context(), f.user.ID, "fr"); err != nil {
			f.Fatal(err)
		}
		s := f.start(ids[2], Place{List: fmt.Sprintf("/libraries/%d/items", f.lib.ID), Index: 1}) // one, three, two
		if s.Item.Title != "three" || s.Sound != "a2" {
			f.Fatalf("what the user chose last: %+v", s)
		}
		s, err := f.SetSound(f.Context(), s.ID, "a1")
		ok(f.T, s, err)
		s, err = f.Skip(f.Context(), s.ID, 1)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		if s = f.now(s.ID); s.Item.Title != "two" || s.Sound != "a1" { // which has no English
			f.Errorf("session is %+v", s)
		}
		s, err = f.SetSound(f.Context(), s.ID, "a2")
		ok(f.T, s, err)
		for range 2 {
			s, err = f.Skip(f.Context(), s.ID, -1)
			ok(f.T, s, err)
			time.Sleep(3 * time.Second)
		}
		if s = f.now(s.ID); s.Item.Title != "one" || s.Sound != "a2" {
			f.Errorf("session is %+v", s)
		}
	})

	test(t, "without converting", func(f *fixture) {
		f.tv.SetFormats("http-get:*:video/mp4:*")
		f.sounds = spoken
		film := f.add(media.Video, time.Hour, "x/one")[0]
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film, Sound: "a2"})
		ok(f.T, s, err)
		if s.Sound != "a1" || s.SoundReason == "" || s.Method != playback.Direct {
			f.Errorf("session is %+v", s)
		}
	})
}

func TestBlockedRenderer(t *testing.T) {
	test(t, "blocked", func(f *fixture) {
		film := f.add(media.Video, time.Hour, "x/one")[0]
		block := func(id string, blocked bool) {
			f.Helper()
			d, err := f.Devices.Change(f.Context(), id, func(d *store.Device) { d.Blocked = blocked })
			if err != nil {
				f.Fatal(err)
			}
			if err := f.Refresh(f.Context(), d.Device); err != nil {
				f.Error(err)
			}
		}
		s := f.start(film, Place{})
		block(tvID, true)
		if _, err := f.Get(s.ID); !errors.Is(err, ErrNotFound) {
			f.Errorf("it still plays: %v", err)
		}
		if got := f.tv.Status(); got.State != "STOPPED" {
			f.Errorf("the TV is %s", got.State)
		}
		if _, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film}); !errors.Is(err, ErrBlocked) {
			f.Errorf("starting gave %v", err)
		}
		block(tvID, false)
		s = f.start(film, Place{})
		f.expect(s, "one", renderer.Playing, 3*time.Second)
	})
}

func TestProfileOfARenderer(t *testing.T) {
	test(t, "profile", func(f *fixture) {
		// Its profile is what the media server uses for the file as well.
		film := f.add(media.Video, time.Hour, "x/one")[0]
		if _, err := f.Devices.Change(f.Context(), tvID, func(d *store.Device) { d.Profile = "ffmpeg" }); err != nil {
			f.Fatal(err)
		}
		f.start(film, Place{})
		parts := strings.Split(f.tv.Status().URI, "/")
		c, err := f.File(f.Context(), parts[len(parts)-2])
		if err != nil || c.Profile == nil || c.Profile.ID != "ffmpeg" {
			f.Errorf("got %+v, %v", c.Profile, err)
		}
	})
}

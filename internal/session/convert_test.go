package session

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// place checks where the TV is in what it was given.
func (f *fixture) place(want time.Duration) {
	f.Helper()
	if at := f.tv.Status().Position; (at - want).Abs() > 5*time.Second {
		f.Errorf("the TV is at %s, not %s", at, want)
	}
}

// asked returns how many conversions were asked for, and the last.
func (f *fixture) asked() (int, transcode.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.converted) == 0 {
		return 0, transcode.Request{}
	}
	return len(f.converted), f.converted[len(f.converted)-1]
}

func TestConverting(t *testing.T) {
	test(t, "a film", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*")
		film := f.add(media.Video, 2*time.Hour, "x/film AVI")[0]
		at := 65 * time.Second
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film, Position: &at})
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		s = f.now(s.ID)
		// It could only start at 60 seconds.
		f.expect(s, "film AVI", renderer.Playing, 63*time.Second)
		if s.Method != playback.Remux || s.Reasons != "AVI files aren't supported" || s.Duration != 2*time.Hour {
			f.Errorf("session is %+v", s)
		}
		tv := f.tv.Status()
		if !strings.HasSuffix(tv.URI, "/converted.ts") || strings.Contains(tv.Metadata, "size=") ||
			!strings.Contains(tv.Metadata, `protocolInfo="http-get:*:video/mp2t:DLNA.ORG_OP=10;DLNA.ORG_CI=1;`) || !strings.Contains(tv.Metadata, `duration="1:59:00.000"`) {
			f.Errorf("the TV was given %s, %s", tv.URI, tv.Metadata)
		}
		f.place(3 * time.Second)
		time.Sleep(time.Minute)
		f.saved(film, 123*time.Second)

		// Moving means starting again from there.
		s, err = f.Seek(f.Context(), s.ID, time.Hour)
		ok(f.T, s, err)
		f.expect(s, "film AVI", renderer.Loading, time.Hour)
		time.Sleep(5 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, time.Hour+5*time.Second)
		f.place(5 * time.Second)
		if n, last := f.asked(); n != 2 || last.Start != time.Hour || last.Owner.ID != "cast:"+s.ID || last.Owner.Name != "TV" || !last.Owner.Keep {
			f.Errorf("%d conversions, the last %+v", n, last)
		}

		// While it's paused, it only starts again once it goes on.
		s, err = f.Pause(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		s, err = f.Seek(f.Context(), s.ID, 30*time.Minute)
		ok(f.T, s, err)
		time.Sleep(time.Minute)
		f.expect(f.now(s.ID), "film AVI", renderer.Paused, 30*time.Minute)
		if n, _ := f.asked(); n != 2 {
			f.Errorf("%d conversions", n)
		}
		s, err = f.Play(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, 30*time.Minute+3*time.Second)

		// Or once someone presses play on the TV.
		s, err = f.Pause(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		s, err = f.Seek(f.Context(), s.ID, 90*time.Minute)
		ok(f.T, s, err)
		f.tv.PressPlay()
		time.Sleep(5 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, 90*time.Minute+5*time.Second)
		f.place(5 * time.Second)

		token := strings.Split(f.tv.Status().URI, "/")[4]
		if c, err := f.File(f.Context(), token); err != nil || c.Plan == nil || c.Start != 90*time.Minute {
			f.Errorf("the token is for %+v, %v", c, err)
		}
		f.tv.Skip(30*time.Minute - 5*time.Second)
		time.Sleep(10 * time.Second)
		f.over(Finished)
		if p := f.progress(film); !p.Completed {
			f.Errorf("progress is %+v", p)
		}
		f.mu.Lock()
		if !slices.Contains(f.released, "cast:"+s.ID) {
			f.Errorf("released %v", f.released)
		}
		f.mu.Unlock()
		// How to convert it is forgotten with the session.
		if c, err := f.File(f.Context(), token); err != nil || c.Plan != nil {
			f.Errorf("afterwards the token is for %+v, %v", c, err)
		}
	})

	for name, b := range map[string]fakerenderer.Behaviour{
		"accepts what it can't play": {OnlyPlays: ".ts"},
		"and is slow":                {OnlyPlays: ".ts", StartDelay: 2 * time.Second, Delay: 500 * time.Millisecond},
	} {
		test(t, name, func(f *fixture) {
			f.converts()
			f.tv.SetFormats("") // so everything might work
			f.tv.Behave(b)
			ids := f.add(media.Video, time.Hour, "x/one", "x/two")
			s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: ids[0], Queue: f.folder(0)})
			ok(f.T, s, err)
			if s.Method != playback.Direct {
				f.Errorf("started with %s", s.Method)
			}
			time.Sleep(25 * time.Second)
			s = f.now(s.ID)
			if s.Status != renderer.Playing || s.Method != playback.Remux || !strings.HasPrefix(s.Reasons, "the original didn't play") || s.Problem != "" || !s.Next {
				f.Errorf("session is %+v", s)
			}
		})
	}

	test(t, "nothing works", func(f *fixture) {
		f.converts()
		f.tv.SetFormats("")
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		s := f.start(f.add(media.Video, time.Hour, "x/film")[0], Place{})
		time.Sleep(time.Minute)
		if s = f.now(s.ID); s.Problem != "TV couldn't play this." || s.Status != renderer.Stopped {
			f.Errorf("session is %+v", s)
		}
		if n, _ := f.asked(); n != 1 {
			f.Errorf("%d conversions", n)
		}
	})

	test(t, "quality", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*")
		film := f.add(media.Video, 2*time.Hour, "x/film")[0]
		s := f.start(film, Place{})
		if s.Method != playback.Direct || s.Quality != "" {
			f.Errorf("session is %+v", s)
		}
		s, err := f.Seek(f.Context(), s.ID, time.Hour)
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		choose := func(name string) {
			f.Helper()
			q, _ := playback.QualityNamed(name)
			if err := f.SetDevice(f.Context(), tvID, Choices{Quality: &q}); err != nil {
				f.Error(err)
			}
		}
		choose("720p")
		time.Sleep(5 * time.Second)
		s = f.now(s.ID)
		f.expect(s, "film", renderer.Playing, time.Hour+5*time.Second) // it could only start a little before
		if _, last := f.asked(); s.Method != playback.Transcode || s.Quality != "720p" || s.Reasons != "you chose at most 720p" || last.Plan.Video.Height != 720 {
			f.Errorf("session is %+v", s)
		}
		before := f.tv.Status().URI
		choose("720p")
		if f.tv.Status().URI != before {
			f.Error("it started again for nothing")
		}
		s, err = f.Pause(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(2 * time.Second)
		choose("")
		s, err = f.Play(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		s = f.now(s.ID)
		f.expect(s, "film", renderer.Playing, time.Hour+10*time.Second)
		if s.Method != playback.Direct || s.Reasons != "" {
			f.Errorf("session is %+v", s)
		}
		choose("480p")
		s, err = f.Stop(f.Context(), s.ID)
		ok(f.T, s, err)
		// It's remembered.
		if s = f.start(film, Place{}); s.Quality != "480p" || s.Method != playback.Transcode {
			f.Errorf("session is %+v", s)
		}
		if err := f.SetDevice(f.Context(), "dlna:other", Choices{}); !errors.Is(err, ErrNoRenderer) {
			f.Errorf("another device: %v", err)
		}
	})

	test(t, "it can't be converted", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*")
		ids := f.add(media.Video, time.Hour, "x/one", "x/two AVI", "x/three AVI")
		s := f.start(ids[0], f.folder(0))
		uri := f.tv.Status().URI
		f.cantStart = transcode.ErrBusy
		if _, err := f.Skip(f.Context(), s.ID, 1); !errors.Is(err, transcode.ErrBusy) {
			f.Errorf("got %v", err)
		}
		f.cantStart = &transcode.FailedError{Err: errors.New("bad")}
		if _, err := f.Skip(f.Context(), s.ID, 1); err == nil || !strings.Contains(err.Error(), "it has to be converted, and that failed") {
			f.Errorf("got %v", err)
		}
		time.Sleep(time.Second)
		f.expect(f.now(s.ID), "one", renderer.Playing, 4*time.Second)
		if f.tv.Status().URI != uri {
			f.Error("the TV was given something else")
		}
	})
}

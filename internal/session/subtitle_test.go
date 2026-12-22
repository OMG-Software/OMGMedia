package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// write puts subtitles in the library. They say what they're called at one
// second, and at 30 minutes and 5 seconds.
func (f *fixture) write(names ...string) {
	f.Helper()
	for _, name := range names {
		text := "1\n00:00:01,000 --> 00:00:02,000\nstart " + name + "\n\n2\n00:30:05,000 --> 00:30:06,000\nmiddle " + name + "\n"
		if strings.Contains(name, "bad") {
			text = "nothing at all"
		}
		if err := os.WriteFile(filepath.Join(f.lib.Root, name), []byte(text), 0o600); err != nil {
			f.Fatal(err)
		}
	}
}

// tracks returns the subtitles of an item, by their names.
func (f *fixture) tracks(id int64) map[string]string {
	f.Helper()
	file, _, err := f.db.ItemFile(f.Context(), id)
	if err != nil {
		f.Fatal(err)
	}
	all := map[string]string{}
	for _, s := range file.Subtitles {
		all[s.Path] = s.ID
	}
	return all
}

// shows checks which file of subtitles the TV has.
func (f *fixture) shows(want string) {
	f.Helper()
	switch got := f.tv.Status(); {
	case want == "" && (got.Subtitles != "" || strings.Contains(got.Metadata, "subtitles")):
		f.Errorf("the TV was given subtitles: %q, %s", got.Subtitles, got.Metadata)
	case !strings.Contains(got.Subtitles, want):
		f.Errorf("the TV shows %q, not %s", got.Subtitles, want)
	}
}

func TestSubtitles(t *testing.T) {
	test(t, "sent as text", func(f *fixture) {
		f.converts()
		f.write("x-one.en.srt", "x-one.fr.srt", "x-two.de.srt", "x-two.fr.srt")
		ids := f.add(media.Video, time.Hour, "x/one", "x/two", "x/three")
		s := f.start(ids[0], f.folder(0))
		if s.Subtitle != (Subtitle{}) {
			f.Errorf("nobody asked for %+v", s.Subtitle)
		}
		f.shows("")

		one := f.tracks(ids[0])
		s, err := f.Seek(f.Context(), s.ID, 10*time.Minute)
		ok(f.T, s, err)
		time.Sleep(5 * time.Second)
		s, err = f.SetSubtitle(f.Context(), s.ID, one["x-one.fr.srt"])
		ok(f.T, s, err)
		time.Sleep(10 * time.Second)
		s = f.now(s.ID)
		// The TV has to load it again, and goes on from where it was.
		f.expect(s, "one", renderer.Playing, 10*time.Minute+15*time.Second)
		if s.Subtitle != (Subtitle{ID: one["x-one.fr.srt"], How: playback.Text, Unsure: true}) || s.Method != playback.Direct {
			f.Errorf("session is %+v", s)
		}
		f.shows("start x-one.fr.srt")

		uri := f.tv.Status().URI
		if s, err = f.SetSubtitle(f.Context(), s.ID, one["x-one.fr.srt"]); err != nil || f.tv.Status().URI != uri {
			f.Errorf("the same again: %v, %s", err, f.tv.Status().URI)
		}
		if _, err := f.SetSubtitle(f.Context(), s.ID, "s999"); !errors.Is(err, ErrNoSubtitle) {
			f.Errorf("a track that isn't there: %v", err)
		}

		// The next is in the same language, if there is one.
		s, err = f.Skip(f.Context(), s.ID, 1)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		if s = f.now(s.ID); s.Item.Title != "two" || s.Subtitle.ID != f.tracks(ids[1])["x-two.fr.srt"] {
			f.Errorf("session is %+v", s)
		}
		f.shows("start x-two.fr.srt")
		s, err = f.Skip(f.Context(), s.ID, 1)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		f.shows("")
		s, err = f.Skip(f.Context(), s.ID, -1)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		f.shows("x-two.fr.srt")
		s, err = f.SetSubtitle(f.Context(), s.ID, media.NoSubtitles)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		if s = f.now(s.ID); s.Subtitle != (Subtitle{}) {
			f.Errorf("session is %+v", s)
		}
		f.shows("")
	})

	test(t, "that match where a conversion starts", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*,http-get:*:text/srt:*")
		f.write("x-film AVI.en.srt")
		film := f.add(media.Video, time.Hour, "x/film AVI")[0]
		at := 30 * time.Minute
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film, Position: &at, Subtitle: f.tracks(film)["x-film AVI.en.srt"]})
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		f.shows("1\r\n00:00:05,000 --> 00:00:06,000\r\nmiddle")
		if s = f.now(s.ID); s.Method != playback.Remux || s.Subtitle.Unsure {
			f.Errorf("session is %+v", s)
		}
		s, err = f.Seek(f.Context(), s.ID, 20*time.Minute)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		f.shows("1\r\n00:10:05,000 --> 00:10:06,000\r\nmiddle")
	})

	test(t, "drawn", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*")
		f.write("x-film.en.srt")
		if err := f.db.SetSubtitleChoice(f.Context(), f.user.ID, media.SubtitleChoice{Language: "en"}); err != nil {
			f.Fatal(err)
		}
		film := f.add(media.Video, time.Hour, "x/film")[0]
		s := f.start(film, Place{}) // the user chose this for another film
		if s.Subtitle.How != playback.Text || s.Method != playback.Direct {
			f.Errorf("session is %+v", s)
		}
		draw := func(on bool) {
			f.Helper()
			if err := f.SetDevice(f.Context(), tvID, Choices{DrawSubtitles: &on}); err != nil {
				f.Error(err)
			}
			time.Sleep(5 * time.Second)
			s = f.now(s.ID)
		}
		draw(true)
		if _, last := f.asked(); s.Subtitle.How != playback.Draw || s.Method != playback.Transcode || !s.DrawSubtitles || last.Plan.Drawn() == nil {
			f.Errorf("session is %+v, and asked for %+v", s, last)
		}
		f.shows("") // or it would show them twice
		draw(false)
		if s.Subtitle.How != playback.Text || s.Method != playback.Direct {
			f.Errorf("session is %+v", s)
		}
		f.shows("x-film.en.srt")

		// While it's paused, nothing is loaded before it goes on.
		s, err := f.Pause(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(2 * time.Second)
		n, _ := f.asked()
		draw(true)
		if now, _ := f.asked(); now != n || s.Subtitle.How != playback.Draw {
			f.Errorf("%d conversions, not %d; session is %+v", now, n, s)
		}
		s, err = f.Play(f.Context(), s.ID)
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		if now, _ := f.asked(); now != n+1 || f.now(s.ID).Status != renderer.Playing {
			f.Errorf("%d conversions, not %d; session is %+v", now, n+1, f.now(s.ID))
		}
		s, err = f.Stop(f.Context(), s.ID)
		ok(f.T, s, err)
		// It's remembered, along with the quality.
		q, _ := playback.QualityNamed("720p")
		if err := f.SetDevice(f.Context(), tvID, Choices{Quality: &q}); err != nil {
			f.Error(err)
		}
		if d, err := f.db.Device(f.Context(), tvID); err != nil || d != (store.Device{Quality: "720p", DrawSubtitles: true}) {
			f.Errorf("remembered %+v, %v", d, err)
		}
		if s = f.start(film, Place{}); s.Subtitle.How != playback.Draw || s.Quality != "720p" {
			f.Errorf("session is %+v", s)
		}
	})

	test(t, "that can't be read", func(f *fixture) {
		f.converts()
		f.write("x-bad.en.srt")
		film := f.add(media.Video, time.Hour, "x/bad")[0]
		track := f.tracks(film)["x-bad.en.srt"]
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: film, Subtitle: track})
		ok(f.T, s, err)
		time.Sleep(3 * time.Second)
		s = f.now(s.ID)
		f.expect(s, "bad", renderer.Playing, 3*time.Second)
		if s.Subtitle != (Subtitle{ID: track, How: playback.Hidden, Reason: "these subtitles can't be read"}) {
			f.Errorf("session is %+v", s)
		}
		f.shows("")
	})
}

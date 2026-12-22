package session

import (
	"context"
	"net/http"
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
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

// copies stands in for the prepared package.
type copies struct{ f *fixture }

func (c copies) Usable(s *store.Copy) *playback.Copy {
	return &playback.Copy{Container: media.MP4, Info: s.Info, Sound: s.Sound, PictureKept: s.PictureKept}
}
func (copies) Send(w http.ResponseWriter, r *http.Request, c *store.Copy, named func(string) string) error {
	return stream.FileAs(w, r, c.Folder, c.Name, named("video/mp4"))
}
func (copies) Played(context.Context, *store.Copy) {}
func (copies) Missed(context.Context, store.File, playback.Media, playback.Capabilities, playback.Preferences) {
}

// prepares lets films have copies. It returns how many films were converted for
// want of one.
func (f *fixture) prepares() *int {
	missed := new(int)
	f.Ready = copies{f}.Usable
	f.Missed = func(context.Context, store.File, playback.Media, playback.Capabilities, playback.Preferences) {
		*missed++
	}
	return missed
}

// prepare gives a film a copy, and returns its full path.
func (f *fixture) prepare(item int64) string {
	f.Helper()
	file, info, err := f.db.ItemFile(f.Context(), item)
	if err != nil {
		f.Fatal(err)
	}
	dir := f.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "copy.mp4"), []byte("a copy"), 0o600); err != nil {
		f.Fatal(err)
	}
	if _, err := f.db.WantCopy(f.Context(), file.ID, store.ByAsking, time.Now()); err != nil {
		f.Fatal(err)
	}
	p, err := f.db.Prepared(f.Context(), file.ID)
	if err != nil {
		f.Fatal(err)
	}
	if err := f.db.CopyIsReady(f.Context(), p.ID, file.Fingerprint, store.Copy{
		Folder: dir, Name: "copy.mp4", Size: 6, Sound: -1, PictureKept: true, Made: time.Now(),
		Info: &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: info.Duration, Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264", Width: 1280, Height: 720, BitDepth: 8, Level: 40}}},
	}); err != nil {
		f.Fatal(err)
	}
	return filepath.Join(dir, "copy.mp4")
}

func TestPreparedCopies(t *testing.T) {
	test(t, "a film with a copy", func(f *fixture) {
		f.converts()
		f.tv.SetFormats(fakerenderer.Formats + ",http-get:*:video/mp2t:*")
		missed := f.prepares()
		films := f.add(media.Video, 2*time.Hour, "x/film AVI", "x/other AVI")
		path := f.prepare(films[0])
		at := 65 * time.Second
		s, err := f.Start(f.Context(), Request{User: f.user, Renderer: tvID, ItemID: films[0], Position: &at})
		ok(f.T, s, err)
		time.Sleep(6 * time.Second)
		s = f.now(s.ID)
		f.expect(s, "film AVI", renderer.Playing, 70*time.Second)
		if s.Method != playback.Prepared || s.Reasons != "AVI files aren't supported" {
			f.Errorf("session is %+v", s)
		}
		tv := f.tv.Status()
		if !strings.HasSuffix(tv.URI, "/prepared.mp4") || !strings.Contains(tv.Metadata, `size="6"`) || !strings.Contains(tv.Metadata, `resolution="1280x720"`) ||
			!strings.Contains(tv.Metadata, `protocolInfo="http-get:*:video/mp4:DLNA.ORG_OP=01;DLNA.ORG_CI=1;`) || !strings.Contains(tv.Metadata, `duration="2:00:00.000"`) {
			f.Errorf("the TV was given %s, %s", tv.URI, tv.Metadata)
		}
		// The TV moves around by itself, as in an original.
		s, err = f.Seek(f.Context(), s.ID, time.Hour)
		ok(f.T, s, err)
		time.Sleep(6 * time.Second)
		f.expect(f.now(s.ID), "film AVI", renderer.Playing, time.Hour+5*time.Second)
		f.place(time.Hour + 5*time.Second)
		if again := f.tv.Status().URI; again != tv.URI {
			f.Errorf("it was given %s to move", again)
		}
		if n, _ := f.asked(); n != 0 || *missed != 0 {
			f.Errorf("%d conversions, %d missed", n, *missed)
		}
		for _, file := range []string{path, filepath.Join(f.lib.Root, "x-film AVI.avi")} {
			if who := f.Using(file); len(who) != 1 {
				f.Errorf("%s is used by %v", file, who)
			}
		}
		token := strings.Split(tv.URI, "/")[4]
		if c, err := f.File(f.Context(), token); err != nil || c.Copy == nil || c.Plan != nil {
			f.Errorf("the token is for %+v, %v", c, err)
		}

		// The other has none, so it's converted.
		s = f.start(films[1], Place{})
		if s.Method != playback.Remux || *missed != 1 {
			f.Errorf("session is %+v, %d missed", s, *missed)
		}
		if who := f.Using(path); len(who) != 0 {
			f.Errorf("afterwards the copy is used by %v", who)
		}
	})

	test(t, "converting is off", func(f *fixture) {
		f.prepares()
		film := f.add(media.Video, time.Hour, "x/film AVI")[0]
		f.prepare(film)
		if s := f.start(film, Place{}); s.Method != playback.Prepared || s.Status != renderer.Playing {
			f.Errorf("session is %+v", s)
		}
	})

	test(t, "neither plays", func(f *fixture) {
		f.converts()
		f.prepares()
		f.tv.SetFormats("")
		f.tv.Behave(fakerenderer.Behaviour{OnlyPlays: ".ts"})
		film := f.add(media.Video, time.Hour, "x/film")[0]
		f.prepare(film)
		s := f.start(film, Place{})
		if s.Method != playback.Direct {
			f.Errorf("started with %s", s.Method)
		}
		time.Sleep(time.Minute)
		s = f.now(s.ID)
		if s.Status != renderer.Playing || s.Method != playback.Remux || !strings.Contains(s.Reasons, "the original didn't play") || !strings.Contains(s.Reasons, "the prepared copy didn't play") || s.Problem != "" {
			f.Errorf("session is %+v", s)
		}
	})

	test(t, "nothing plays", func(f *fixture) {
		f.converts()
		f.prepares()
		f.tv.Behave(fakerenderer.Behaviour{CantPlay: true})
		film := f.add(media.Video, time.Hour, "x/film AVI")[0]
		f.prepare(film)
		s := f.start(film, Place{})
		time.Sleep(time.Minute)
		if s = f.now(s.ID); s.Problem != "TV couldn't play this." {
			f.Errorf("session is %+v", s)
		}
	})
}

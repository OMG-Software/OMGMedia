package mediaserver

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

// shelf stands in for the prepared package.
type shelf struct {
	away           bool // its drive is
	played, missed atomic.Int32
}

func (s *shelf) Usable(c *store.Copy) *playback.Copy {
	if s.away {
		return nil
	}
	return &playback.Copy{Container: media.MP4, Info: c.Info, Sound: c.Sound, PictureKept: c.PictureKept}
}

func (s *shelf) Send(w http.ResponseWriter, r *http.Request, c *store.Copy, named func(string) string) error {
	return stream.FileAs(w, r, c.Folder, c.Name, named("video/mp4"))
}
func (s *shelf) Played(context.Context, *store.Copy) { s.played.Add(1) }
func (s *shelf) Missed(context.Context, store.File, playback.Media, playback.Capabilities, playback.Preferences) {
	s.missed.Add(1)
}

// prepare gives a film a copy, and returns what's in that.
func (f *fixture) prepare(film object) (*shelf, string) {
	f.Helper()
	item, err := strconv.ParseInt(film.ID[1:], 10, 64)
	if err != nil {
		f.Fatal(err)
	}
	file, info, err := f.db.ItemFile(f.Context(), item)
	if err != nil {
		f.Fatal(err)
	}
	dir := f.TempDir()
	text := strings.Repeat("a copy of a film", 1000)
	if err := os.WriteFile(filepath.Join(dir, "copy.mp4"), []byte(text), 0o600); err != nil {
		f.Fatal(err)
	}
	if _, err := f.db.WantCopy(f.Context(), file.ID, store.ByAsking, time.Now()); err != nil {
		f.Fatal(err)
	}
	p, err := f.db.Prepared(f.Context(), file.ID)
	if err != nil {
		f.Fatal(err)
	}
	streams := []media.Stream{
		{Index: 0, Type: media.VideoStream, Codec: "h264", Width: 1280, Height: 720, BitDepth: 8, Level: 40},
		{Index: 1, Type: media.AudioStream, Codec: "aac", Channels: 8, SampleRate: 48000},
	}
	sound, _ := info.Main(media.AudioStream)
	if err := f.db.CopyIsReady(f.Context(), p.ID, file.Fingerprint, store.Copy{
		Folder: dir, Name: "copy.mp4", Size: int64(len(text)), Sound: sound.Index, PictureKept: true, Made: time.Now(),
		Info: &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: info.Duration, Streams: streams},
	}); err != nil {
		f.Fatal(err)
	}
	s := &shelf{}
	f.server.Copies = s
	return s, text
}

func (f *fixture) updateID() string {
	f.Helper()
	out, _ := f.call("ContentDirectory", "GetSystemUpdateID")
	return out["Id"]
}

func TestPrepared(t *testing.T) {
	f := newFixture(t)
	f.server.Uses = &stream.Uses{}
	list := func() object {
		t.Helper()
		return f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Episode 2")
	}
	film := list()
	if !strings.Contains(film.Res[0].URL, "/converted/") {
		t.Fatalf("without a copy it has %+v", film.Res)
	}
	old, before := film.Res[0].URL, f.updateID()
	s, text := f.prepare(film)
	if f.updateID() == before {
		t.Error("devices aren't told that there's something new")
	}
	id := film.ID
	film = list()
	if film.ID != id {
		t.Errorf("the ID changed from %s to %s", id, film.ID)
	}
	r := film.Res[0]
	if !strings.HasSuffix(r.URL, "/prepared/"+id+".mp4") || !strings.HasPrefix(r.ProtocolInfo, "http-get:*:video/mp4:DLNA.ORG_OP=01;DLNA.ORG_CI=1;") ||
		r.Size != int64(len(text)) || r.Resolution != "1280x720" || !strings.Contains(film.Res[1].URL, "/media/") {
		t.Errorf("listed as %+v", film.Res)
	}

	resp, body := f.do("GET", r.URL, "", "Range", "bytes=1000-1999", "getcontentFeatures.dlna.org", "1", "transferMode.dlna.org", "Streaming")
	if resp.StatusCode != 206 || body != text[1000:2000] || resp.Header.Get("Content-Type") != "video/mp4" || !strings.Contains(r.ProtocolInfo, resp.Header.Get("Contentfeatures.dlna.org")) {
		t.Errorf("status %d, headers %v, %d bytes", resp.StatusCode, resp.Header, len(body))
	}
	if resp, _ := f.do("HEAD", r.URL, ""); resp.StatusCode != 200 || resp.ContentLength != int64(len(text)) || resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Errorf("status %d, headers %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := f.do("GET", r.URL, "", "TimeSeekRange.dlna.org", "npt=1-"); resp.StatusCode != 406 {
		t.Errorf("seeking by time: status %d", resp.StatusCode)
	}
	if n := s.played.Load(); n != 1 {
		t.Errorf("played %d times", n)
	}
	if jobs := f.server.Convert.List(); len(jobs) != 0 {
		t.Errorf("converting %+v", jobs)
	}
	if who := f.server.Uses.Of(filepath.Join(f.videos.Root, "Show", "Season 1", "Show S01E02.mkv")); len(who) != 1 {
		t.Errorf("the film is used by %v", who)
	}

	// A device can remember the address from before.
	if resp, body := f.do("GET", old, ""); resp.StatusCode != 200 || len(body) == 0 || resp.Header.Get("Accept-Ranges") != "none" {
		t.Errorf("the old address: status %d, headers %v", resp.StatusCode, resp.Header)
	}

	// Without its drive there's still the other way.
	s.away = true
	if resp, _ := f.do("GET", r.URL, ""); resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("without its drive: status %d, headers %v", resp.StatusCode, resp.Header)
	}
	if got := list().Res[0].URL; got != old {
		t.Errorf("without its drive it's at %s", got)
	}
	s.away = false

	// If the profile puts the original first, so does this.
	f.choose(func(d *store.Device) { d.Profile = "samsung" })
	if got := list(); len(got.Res) < 2 {
		t.Errorf("with a profile: %+v", got.Res)
	}

	for _, path := range []string{"/prepared/i999.mp4", "/prepared/c1.mp4", "/prepared/x", "/prepared/", "/prepared/" + f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Pilot").ID + ".mp4"} {
		if resp, _ := f.do("GET", path, ""); resp.StatusCode != 404 {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}
	// What isn't shared can't be reached.
	f.share(f.videos, false)
	for _, method := range []string{"GET", "HEAD"} {
		if resp, _ := f.do(method, r.URL, ""); resp.StatusCode != 404 {
			t.Errorf("%s of a private film: status %d", method, resp.StatusCode)
		}
	}
}

// TestMissed checks that only a film that's really played counts, and not each
// one that a TV has a look at.
func TestMissed(t *testing.T) {
	f := newFixture(t)
	s := &shelf{}
	f.server.Copies = s
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Episode 2").Res[0].URL
	f.server.watchedFor = time.Hour
	f.do("GET", film, "")
	f.do("HEAD", film, "")
	if n := s.missed.Load(); n != 0 {
		t.Errorf("%d missed after a look", n)
	}
	done := make(chan struct{})
	f.server.watchedFor = time.Millisecond
	defer f.server.watched(t.Context(), func(context.Context) { close(done) })()
	<-done
}

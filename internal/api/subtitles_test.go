package api

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

func (f *fixture) subtitles() {
	f.Helper()
	c, err := subtitle.OpenCache(f.TempDir(), 1<<20, "ffmpeg", slog.New(slog.DiscardHandler))
	if err != nil {
		f.Fatal(err)
	}
	f.run(c.Run)
	f.server.Subtitles = c
}

type textOf struct {
	Complete bool
	Cues     []cueJSON
}

func TestSubtitles(t *testing.T) {
	f := newFixture(t)
	f.subtitles()
	f.converting()
	admin := f.admin()
	id, root := admin.addSamples("videos", "Text Film.mkv=subs-text.mkv", "Picture Film.mkv=subs-pgs.mkv", "Plain Film.mp4=h264-aac.mp4")
	for name, text := range map[string]string{
		"Plain Film.de.srt":        "1\n00:00:00,500 --> 00:00:01,000\n<i>Gr\xfc\xdfe</i> <script>alert(1)</script> & <b onclick=x>mehr</b>\n",
		"Plain Film.en.forced.srt": "1\n00:00:00,500 --> 00:00:01,000\n{\\an8}Signs\n",
		"Plain Film.fr.srt":        "nothing",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sub := f.server.Events.Subscribe(1)
	defer sub.Close()
	admin.want(202, "POST", fmt.Sprintf("/api/v1/libraries/%d/scan", id), "", nil)
	admin.waitForScan(sub, id)
	c := f.viewer(admin)
	path := func(title string) string { return fmt.Sprintf("/api/v1/items/%d", c.item(title)) }

	var item struct{ Subtitles []subtitleJSON }
	c.want(200, "GET", path("Plain"), "", &item)
	german, forced, bad := -1, -1, -1
	for i, s := range item.Subtitles {
		switch {
		case s.Language == "de" && s.File && !s.Pictures && !s.Forced:
			german = i
		case s.Language == "en" && s.Forced:
			forced = i
		case s.Language == "fr":
			bad = i
		}
	}
	if len(item.Subtitles) != 3 || german < 0 || forced < 0 || bad < 0 {
		t.Fatalf("listed as %+v", item)
	}
	de, en, fr := item.Subtitles[german].ID, item.Subtitles[forced].ID, item.Subtitles[bad].ID

	var text textOf
	c.want(200, "GET", path("Plain")+"/subtitles/"+de, "", &text)
	if want := "<i>Grüße</i> &lt;script&gt;alert(1)&lt;/script&gt; &amp; <b>mehr</b>"; !text.Complete || len(text.Cues) != 1 || text.Cues[0] != (cueJSON{0.5, 1, want, false}) {
		t.Errorf("got %+v", text)
	}
	c.want(200, "GET", path("Plain")+"/subtitles/"+en, "", &text)
	if len(text.Cues) != 1 || !text.Cues[0].Top {
		t.Errorf("got %+v", text)
	}
	c.want(409, "GET", path("Plain")+"/subtitles/"+fr, "", nil)
	for _, track := range []string{"s999", "e0", "x", "..%2f..%2fx"} {
		c.want(404, "GET", path("Plain")+"/subtitles/"+track, "", nil)
	}

	// Without a choice there are only the forced ones, and playing the file as
	// it is stays possible.
	play := func(title, body string) (d decision) {
		t.Helper()
		c.want(200, "POST", path(title)+"/playback", body, &d)
		return d
	}
	d := play("Plain", `{"player":"p"}`)
	if d.Method != playback.Direct || d.Subtitle == nil || *d.Subtitle != (shownJSON{ID: en, Method: playback.Text}) || len(d.Subtitles) != 3 {
		t.Errorf("without a choice: %+v", d)
	}
	for _, s := range d.Subtitles {
		if s.Method != playback.Text || !s.Drawable {
			t.Errorf("could be played with %+v", s)
		}
	}
	if d = play("Plain", `{"player":"p","subtitle":"off"}`); d.Subtitle != nil {
		t.Errorf("without subtitles: %+v", d)
	}
	c.want(204, "PUT", "/api/v1/me/subtitles", `{"language":"de"}`, nil)
	if d = play("Plain", `{"player":"p"}`); d.Subtitle == nil || d.Subtitle.ID != de {
		t.Errorf("in German: %+v", d.Subtitle)
	}
	if d = play("Plain", `{"player":"p","subtitle":"s999"}`); d.Subtitle == nil || d.Subtitle.ID != de {
		t.Errorf("after the file has gone: %+v", d.Subtitle)
	}
	d = play("Plain", `{"player":"p","subtitle":"`+de+`","draw":true}`)
	if d.Method != playback.Transcode || d.Subtitle.Method != playback.Draw || !d.Video.Converted || !strings.Contains(strings.Join(d.Reasons, "; "), "you chose to have the subtitles drawn") {
		t.Errorf("drawn: %+v", d)
	}
	for _, body := range []string{`{}`, `{"language":"German"}`, `{"language":"DE"}`, `{"language":3}`, `{"language":"de","x":1}`} {
		c.want(400, "PUT", "/api/v1/me/subtitles", body, nil)
	}

	// Text inside a film takes a moment.
	d = play("Text", `{"player":"p"}`)
	if len(d.Subtitles) == 0 || d.Subtitles[0].File || d.Subtitles[0].Method != playback.Text {
		t.Fatalf("listed as %+v", d.Subtitles)
	}
	deadline := time.Now().Add(30 * time.Second)
	for text.Complete = false; !text.Complete; {
		c.want(200, "GET", path("Text")+"/subtitles/"+d.Subtitles[0].ID, "", &text)
		if time.Now().After(deadline) {
			t.Fatal("the subtitles weren't read")
		}
	}
	if len(text.Cues) == 0 || text.Cues[0].Text == "" {
		t.Errorf("got %+v", text)
	}

	// Pictures can only be drawn.
	d = play("Picture", `{"player":"p"}`)
	if d.Subtitle != nil || len(d.Subtitles) != 1 || !d.Subtitles[0].Pictures || d.Subtitles[0].Method != playback.Draw {
		t.Errorf("pictures: %+v", d)
	}
	c.want(409, "GET", path("Picture")+"/subtitles/"+d.Subtitles[0].ID, "", nil)
	d = play("Picture", `{"player":"p","subtitle":"`+d.Subtitles[0].ID+`"}`)
	if d.Method != playback.Transcode || d.Subtitle == nil || d.Subtitle.Method != playback.Draw {
		t.Errorf("pictures: %+v", d)
	}
}

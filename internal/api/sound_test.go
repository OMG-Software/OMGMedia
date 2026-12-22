package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/playback"
)

func number(n int64) string { return fmt.Sprint(n) }

func TestSoundTracks(t *testing.T) {
	f := newFixture(t)
	f.subtitles()
	f.converting()
	admin := f.admin()
	id, root := admin.addSamples("videos", "Two.mp4=sounds.mp4", "One.mp4=h264-aac.mp4")
	for _, language := range []string{"en", "de"} {
		if err := os.WriteFile(filepath.Join(root, "Two."+language+".forced.srt"), []byte("1\n00:00:00,500 --> 00:00:01,000\nSigns\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sub := f.server.Events.Subscribe(1)
	defer sub.Close()
	admin.want(202, "POST", fmt.Sprintf("/api/v1/libraries/%d/scan", id), "", nil)
	admin.waitForScan(sub, id)
	c := f.viewer(admin)
	path := "/api/v1/items/" + number(c.item("Two"))

	var item struct {
		Sounds    []soundJSON
		Subtitles []subtitleJSON
	}
	c.want(200, "GET", path, "", &item)
	want := []soundJSON{{ID: "a1", Language: "en", Codec: "aac", Channels: 2}, {ID: "a2", Language: "de", Title: "Deutsch", Codec: "aac", Channels: 2}}
	if fmt.Sprint(item.Sounds) != fmt.Sprint(want) {
		t.Errorf("listed as %+v", item.Sounds)
	}
	language := map[string]string{}
	for _, s := range item.Subtitles {
		language[s.ID] = s.Language
	}
	// play checks which sound there is, and that the forced subtitles are in
	// the same language, as they're for what isn't in it.
	play := func(body, sound, spoken string, method playback.Method) (d decision) {
		t.Helper()
		c.want(200, "POST", path+"/playback", body, &d)
		if d.Sound == nil || d.Sound.ID != sound || d.Method != method || len(d.Sounds) != 2 {
			t.Errorf("%s: got %+v with %+v", body, d, d.Sound)
		}
		if d.Subtitle == nil || language[d.Subtitle.ID] != spoken {
			t.Errorf("%s: the subtitles are %+v", body, d.Subtitle)
		}
		return d
	}
	const caps = `{"player":"p"`
	play(caps+`}`, "a1", "en", playback.Direct)
	d := play(caps+`,"sound":"a2","position":1}`, "a2", "de", playback.Remux)
	if strings.Join(d.Reasons, "; ") != "you chose another sound track" || d.Video.Converted {
		t.Errorf("got %+v", d)
	}
	play(caps+`,"sound":"a1"}`, "a1", "en", playback.Direct)
	play(caps+`,"sound":"a77"}`, "a1", "en", playback.Direct) // after the file has changed

	c.want(204, "PUT", "/api/v1/me/sound", `{"language":"de"}`, nil)
	play(caps+`}`, "a2", "de", playback.Remux)
	play(caps+`,"sound":"a1"}`, "a1", "en", playback.Direct)
	c.want(204, "PUT", "/api/v1/me/sound", `{"language":""}`, nil)
	play(caps+`}`, "a1", "en", playback.Direct)
	for _, body := range []string{`{}`, `{"language":"German"}`, `{"language":1}`, `{"language":"de","x":1}`} {
		c.want(400, "PUT", "/api/v1/me/sound", body, nil)
	}
	// It's only for whoever chose it.
	admin.want(200, "POST", path+"/playback", caps+`}`, &d)
	if d.Sound.ID != "a1" {
		t.Errorf("someone else gets %+v", d.Sound)
	}
}

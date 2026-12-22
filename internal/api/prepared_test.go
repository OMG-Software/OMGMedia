package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

type copyEntry struct {
	ItemID int64 `json:"item_id"`
	Title  string
	State  store.PreparedState
	Error  string
	Size   int64
}

func TestPreparedCopies(t *testing.T) {
	f := newFixture(t)
	f.converting()
	f.server.Uses = &stream.Uses{}
	folder := filepath.Join(t.TempDir(), "copies")
	f.server.Copies = prepared.New(prepared.Config{
		Store: f.server.Store, Convert: f.server.Convert, Prober: probe.Prober{Program: "ffprobe"}, Folder: prepared.Folder{Path: folder}, Limit: 1 << 30,
		Using: f.server.Uses.Of, Changed: f.server.PublishPrepared, Log: f.server.Log,
	})
	f.run(f.server.Copies.Run)
	admin := f.admin()
	library, root := admin.addSamples("videos", "Plain Film.mp4=h264-aac.mp4", "Loud Film.mkv=h264-dts.mkv", "Old Film.ts=mpeg2-ac3.ts")
	viewer := f.viewer(admin)
	me, err := f.server.Store.UserByName(t.Context(), "jo")
	if err != nil {
		t.Fatal(err)
	}
	sub := f.server.Events.Subscribe(me.ID)
	defer sub.Close()
	about := func(title string) (out struct {
		Prepared *struct {
			Needed bool
			Copy   *copyEntry
		}
	}) {
		t.Helper()
		admin.want(200, "GET", fmt.Sprintf("/api/v1/items/%d", admin.item(title)), "", &out)
		return out
	}
	until := func(title string, state store.PreparedState) {
		t.Helper()
		timeout := time.After(time.Minute)
		for {
			if a := about(title); a.Prepared.Copy != nil && a.Prepared.Copy.State == state {
				return
			}
			select {
			case <-sub.C:
			case <-timeout:
				t.Fatalf("%s is still %+v", title, about(title).Prepared.Copy)
			}
		}
	}
	play := func(title, more string) (d decision) {
		t.Helper()
		viewer.want(200, "POST", fmt.Sprintf("/api/v1/items/%d/playback", viewer.item(title)), `{"player":"p"`+more+`}`, &d)
		return d
	}

	// Playing what has to be converted leads to a copy for the next time.
	if d := play("Loud", ""); d.Method != playback.Transcode {
		t.Fatalf("the first time: %+v", d)
	}
	viewer.want(204, "DELETE", "/api/v1/players/p", "", nil)
	until("Loud", store.CopyReady)
	d := play("Loud", "")
	if d.Method != playback.Prepared || d.MIMEType != "video/mp4" || d.Offset != 0 || strings.Join(d.Reasons, "; ") != "MKV files aren't supported; DTS sound isn't supported" || d.Video != nil {
		t.Fatalf("the second time: %+v", d)
	}
	w := viewer.do("GET", d.URL, "", "Range", "bytes=4-7")
	if w.Code != 206 || w.Body.String() != "ftyp" || w.Header().Get("Cache-Control") != "private, no-cache" || w.Header().Get("ETag") == "" {
		t.Errorf("status %d, %q, %v", w.Code, w.Body, w.Header())
	}
	viewer.want(404, "GET", d.URL+"0", "", nil)
	viewer.want(404, "GET", fmt.Sprintf("/api/v1/items/%d/prepared/%s", viewer.item("Plain"), d.URL[strings.LastIndex(d.URL, "/")+1:]), "", nil)
	if other := play("Loud", `,"copy_failed":true`); other.Method != playback.Transcode || !strings.Contains(strings.Join(other.Reasons, "; "), "the prepared copy didn't play") {
		t.Errorf("without the copy: %+v", other)
	}
	viewer.want(204, "DELETE", "/api/v1/players/p", "", nil)

	// Nobody can delete it meanwhile, nor the film.
	loud := admin.item("Loud")
	playing := func(yes bool) {
		t.Helper()
		viewer.want(204, "PUT", fmt.Sprintf("/api/v1/items/%d/playing", loud), fmt.Sprintf(`{"playing":%v,"prepared":true}`, yes), nil)
	}
	playing(true)
	admin.want(409, "DELETE", fmt.Sprintf("/api/v1/items/%d/prepared", loud), "", nil)
	var result map[string]int
	admin.want(200, "DELETE", "/api/v1/prepared", "", &result)
	if result["deleted"] != 0 || result["in_use"] != 1 {
		t.Errorf("got %v", result)
	}
	playing(false)

	var status struct {
		On                     bool
		Folder, Problem        string
		Limit, Used, Free      int64
		Ready, Waiting, Failed int
		Making                 *makingJSON
	}
	admin.want(200, "GET", "/api/v1/prepared", "", &status)
	if !status.On || status.Folder != folder || status.Problem != "" || status.Limit != 1<<30 || status.Used == 0 || status.Free == 0 || status.Ready != 1 {
		t.Errorf("got %+v", status)
	}
	var list struct {
		Total  int
		Copies []copyEntry
	}
	admin.want(200, "GET", "/api/v1/prepared/ready", "", &list)
	if list.Total != 1 || len(list.Copies) != 1 || list.Copies[0].ItemID != loud || list.Copies[0].Title != "Loud Film" || list.Copies[0].Size != status.Used {
		t.Errorf("got %+v", list)
	}
	admin.want(404, "GET", "/api/v1/prepared/deleted", "", nil)

	// By hand.
	admin.want(409, "POST", fmt.Sprintf("/api/v1/items/%d/prepared", admin.item("Plain")), "", nil)
	if a := about("Plain"); a.Prepared.Needed || a.Prepared.Copy != nil {
		t.Errorf("got %+v", a.Prepared)
	}
	old := fmt.Sprintf("/api/v1/items/%d/prepared", admin.item("Old"))
	admin.want(204, "POST", old, "", nil)
	until("Old", store.CopyReady)
	admin.want(204, "DELETE", old, "", nil)
	if a := about("Old"); !a.Prepared.Needed || a.Prepared.Copy.State != store.CopyDeleted {
		t.Errorf("got %+v", a.Prepared)
	}

	// Viewers aren't told.
	var seen map[string]any
	viewer.want(200, "GET", fmt.Sprintf("/api/v1/items/%d", loud), "", &seen)
	if _, ok := seen["prepared"]; ok {
		t.Error("viewers are told about copies")
	}

	// The setting.
	set := fmt.Sprintf("/api/v1/libraries/%d", library)
	var lib libraryJSON
	admin.want(400, "PATCH", set, `{"prepare":"sometimes"}`, nil)
	admin.want(200, "PATCH", set, `{"prepare":"all"}`, &lib)
	if lib.Prepare != store.PrepareAll {
		t.Errorf("got %+v", lib)
	}
	until("Old", store.CopyReady)
	admin.want(200, "PATCH", set, `{"name":"Other"}`, &lib)
	if lib.Prepare != store.PrepareAll {
		t.Errorf("another name changed it to %s", lib.Prepare)
	}
	// Copies can't end up in a library.
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{folder, filepath.Dir(folder)} {
		admin.want(400, "POST", "/api/v1/libraries", fmt.Sprintf(`{"kind":"videos","dlna_visible":false,"root":%q}`, root), nil)
	}

	admin.want(200, "DELETE", "/api/v1/prepared", "", &result)
	if result["deleted"] != 2 || result["in_use"] != 0 {
		t.Errorf("got %v", result)
	}
	if left, _ := filepath.Glob(filepath.Join(folder, "*.mp4")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if files, _ := os.ReadDir(root); len(files) != 3 {
		t.Errorf("the library has %v", files)
	}
}

// TestWithoutCopies checks that nothing goes wrong on a server that has none.
func TestWithoutCopies(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	admin.addSamples("videos", "Loud Film.mkv=h264-dts.mkv")
	path := fmt.Sprintf("/api/v1/items/%d/prepared", admin.item("Loud"))
	admin.want(200, "GET", "/api/v1/prepared", "", nil)
	admin.want(200, "GET", "/api/v1/prepared/ready", "", nil)
	admin.want(200, "DELETE", "/api/v1/prepared", "", nil)
	admin.want(409, "POST", path, "", nil)
	admin.want(404, "DELETE", path, "", nil)
	admin.want(404, "GET", path+"/1", "", nil)
}

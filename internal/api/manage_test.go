package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func (c *client) writable(id int64) {
	c.Helper()
	c.want(200, "PATCH", fmt.Sprintf("/api/v1/libraries/%d", id), `{"writable":true}`, nil)
}

// titles returns what's in a list.
func (c *client) titles(path string) []string {
	c.Helper()
	var list listJSON
	c.want(200, "GET", "/api/v1"+path, "", &list)
	titles := convert(list.Items, func(i itemJSON) string { return i.Title })
	if len(titles) != list.Total {
		c.Errorf("%s has %d items and a total of %d", path, len(titles), list.Total)
	}
	return titles
}

func files(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	return convert(slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.Name() == ".omgmedia" }), os.DirEntry.Name)
}

func TestManaging(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, root := admin.addSamples("videos", "Film.mp4=h264-aac.mp4", "Other.mp4=h264-aac.mp4")
	film, other := admin.item("Film"), admin.item("Other")
	path := fmt.Sprintf("/api/v1/items/%d", film)
	was := files(t, root)

	// Read-only is what a library starts as, and then its files stay as they are.
	for _, r := range [][3]string{
		{"DELETE", path, ""}, {"POST", path + "/move", `{"name":"New"}`},
		{"POST", "/api/v1/uploads", fmt.Sprintf(`{"library_id":%d,"name":"a.mp4","size":5}`, id)},
	} {
		if w := admin.do(r[0], r[1], r[2]); w.Code != 409 || !strings.Contains(w.Body.String(), `"read_only"`) {
			t.Errorf("%s %s in a read-only library: %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
	if all, _ := os.ReadDir(root); len(all) != len(was) {
		t.Errorf("a read-only library now has %v", all)
	}
	var edits struct {
		Fields  []valueJSON
		Picture bool
	}
	admin.want(200, "PATCH", path, `{"fields":{"title":"Better","year":"1999"}}`, &edits)
	if edits.Fields[0] != (valueJSON{"title", "Better", "Film", true}) || admin.item("Better") != film {
		t.Errorf("edits are %+v", edits)
	}
	admin.want(400, "PATCH", path, `{"fields":{"year":"soon"}}`, nil)
	admin.want(400, "PATCH", path, `{"fields":{"file":"x"}}`, nil)
	admin.want(200, "PATCH", path, `{"fields":{"title":null}}`, nil)

	picture, err := os.ReadFile(filepath.Join(testmedia.Dir(t), "photo.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	before := admin.do("GET", path+"/artwork", "").Body.String()
	admin.want(415, "PUT", path+"/artwork", string(picture), nil)
	if w := admin.do("PUT", path+"/artwork", "not a picture", "Content-Type", "image/jpeg"); w.Code != 400 {
		t.Errorf("text as a picture: %d %s", w.Code, w.Body)
	}
	if w := admin.do("PUT", path+"/artwork", string(picture), "Content-Type", "image/jpeg"); w.Code != 204 {
		t.Fatalf("a picture: %d %s", w.Code, w.Body)
	}
	admin.want(200, "GET", path+"/edits", "", &edits)
	if after := admin.do("GET", path+"/artwork", ""); after.Code != 200 || after.Body.String() == before || !edits.Picture {
		t.Errorf("the picture didn't change: %d", after.Code)
	}
	admin.want(204, "DELETE", path+"/artwork", "", nil)
	if after := admin.do("GET", path+"/artwork", ""); after.Body.String() != before {
		t.Error("the old picture isn't back")
	}

	admin.writable(id)
	var libs struct{ Libraries []libraryJSON }
	admin.want(200, "GET", "/api/v1/libraries", "", &libs)
	if !libs.Libraries[0].Writable {
		t.Error("it isn't writable")
	}
	admin.want(204, "POST", path+"/move", `{"name":"New","folder":"Films/Good"}`, nil)
	var folders struct{ Folders []string }
	admin.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/folders", id), "", &folders)
	if !slices.Equal(folders.Folders, []string{"Films"}) {
		t.Errorf("folders are %v", folders.Folders)
	}
	admin.want(404, "GET", fmt.Sprintf("/api/v1/libraries/%d/folders?path=nothing", id), "", nil)
	admin.want(400, "GET", fmt.Sprintf("/api/v1/libraries/%d/folders?path=../..", id), "", nil)
	admin.want(400, "POST", path+"/move", `{"name":"../x"}`, nil)
	admin.want(400, "POST", path+"/move", `{}`, nil)
	if w := admin.do("POST", fmt.Sprintf("/api/v1/items/%d/move", other), `{"name":"New","folder":"Films/Good"}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"exists"`) {
		t.Errorf("over another: %d %s", w.Code, w.Body)
	}

	// Several at once, of which some fail.
	var result struct {
		Done   int
		Failed []failureJSON[int64]
	}
	admin.want(200, "POST", "/api/v1/items/bulk", fmt.Sprintf(`{"action":"delete","ids":[%d,%d,999]}`, film, other), &result)
	if result.Done != 2 || len(result.Failed) != 1 || result.Failed[0].ID != 999 {
		t.Errorf("the result is %+v", result)
	}
	admin.want(400, "POST", "/api/v1/items/bulk", `{"action":"delete","ids":[]}`, nil)
	admin.want(400, "POST", "/api/v1/items/bulk", `{"action":"move","ids":[1]}`, nil)
	admin.want(400, "POST", "/api/v1/items/bulk", `{"action":"delete","ids":[1`+strings.Repeat(",1", maxBulk)+`]}`, nil)
	admin.want(404, "GET", path, "", nil)
	var trash struct {
		Entries []trashedJSON
		Total   int
	}
	admin.want(200, "GET", "/api/v1/trash", "", &trash)
	if trash.Total != 2 || trash.Entries[0].User != "jo" || trash.Entries[0].Size == 0 {
		t.Fatalf("the trash has %+v", trash)
	}
	i := slices.IndexFunc(trash.Entries, func(e trashedJSON) bool { return e.Path == "Films/Good/New.mp4" })
	if err := os.WriteFile(filepath.Join(root, "Other.mp4"), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	var restored struct {
		Done   int
		Failed []failureJSON[string]
	}
	admin.want(200, "POST", "/api/v1/trash/restore", fmt.Sprintf(`{"ids":[%q,%q]}`, trash.Entries[i].ID, trash.Entries[1-i].ID), &restored)
	if restored.Done != 1 || len(restored.Failed) != 1 || restored.Failed[0].Title != "Other" || !strings.Contains(restored.Failed[0].Message, "Other.mp4") {
		t.Errorf("restoring gave %+v", restored)
	}
	admin.want(200, "GET", path, "", nil)
	admin.want(200, "POST", "/api/v1/trash/delete", fmt.Sprintf(`{"ids":[%q]}`, trash.Entries[1-i].ID), &restored)
	admin.want(200, "GET", "/api/v1/trash", "", &trash)
	if restored.Done != 1 || trash.Total != 0 {
		t.Errorf("deleting for good gave %+v, and left %+v", restored, trash)
	}

	// Removing the library leaves its files, trash included.
	admin.want(204, "DELETE", path, "", nil)
	admin.want(204, "DELETE", fmt.Sprintf("/api/v1/libraries/%d", id), "", nil)
	found := 0
	filepath.WalkDir(filepath.Join(root, ".omgmedia/trash"), func(p string, _ os.DirEntry, _ error) error {
		if strings.HasSuffix(filepath.ToSlash(p), "Films/Good/New.mp4") {
			found++
		}
		return nil
	})
	if found != 1 {
		t.Error("the trash went with the library")
	}
}

func TestPlayingKeepsAFile(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, _ := admin.addSamples("videos", "Film.mp4=h264-aac.mp4")
	admin.writable(id)
	viewer := f.viewer(admin)
	path := fmt.Sprintf("/api/v1/items/%d", admin.item("Film"))
	viewer.want(204, "PUT", path+"/playing", `{"playing":true}`, nil)
	if w := admin.do("DELETE", path, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "played by sam") {
		t.Errorf("deleted while playing: %d %s", w.Code, w.Body)
	}
	if w := viewer.do("GET", path+"/stream", ""); w.Code != 200 {
		t.Errorf("stream: %d", w.Code)
	}
	viewer.want(204, "PUT", path+"/playing", `{"playing":false}`, nil)
	admin.want(204, "DELETE", path, "", nil)
	viewer.want(404, "PUT", path+"/playing", `{"playing":true}`, nil)
}

func partPath(u uploadJSON, offset int, part []byte) string {
	return fmt.Sprintf("/api/v1/uploads/%s?offset=%d&crc32=%x", u.ID, offset, crc32.ChecksumIEEE(part))
}

// halfway starts to send a part, up to where the server is reading it.
func (c *client) halfway(server *httptest.Server, u uploadJSON, offset int, part []byte) net.Conn {
	c.Helper()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		c.Fatal(err)
	}
	fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: 127.0.0.1\r\nCookie: %s=%s\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n",
		partPath(u, offset, part), cookieName, c.cookie.Value, len(part))
	// The server asks for the rest once it reads.
	if _, err := io.ReadFull(conn, make([]byte, len("HTTP/1.1 100 Continue"))); err != nil {
		c.Fatal(err)
	}
	return conn
}

// This goes over a real connection, because that's where deadlines matter.
func TestUploading(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, root := admin.addSamples("videos", "Film.mp4=h264-aac.mp4")
	admin.writable(id)
	data, err := os.ReadFile(filepath.Join(testmedia.Dir(t), "h264-aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, "\x00\x00\x00\x08free"...) // so it isn't the same as the other
	server := httptest.NewServer(f.handler)
	defer server.Close()

	start := func(name string, size int) (u uploadJSON) {
		t.Helper()
		admin.want(201, "POST", "/api/v1/uploads", fmt.Sprintf(`{"library_id":%d,"folder":"New","name":%q,"size":%d,"modified":1000000000000}`, id, name, size), &u)
		return u
	}
	send := func(u uploadJSON, offset int, part []byte) (status int, out uploadJSON) {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), "PUT", server.URL+partPath(u, offset, part), bytes.NewReader(part))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/octet-stream")
		r.AddCookie(admin.cookie)
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer answer.Body.Close()
		if answer.StatusCode == 200 {
			if err := json.NewDecoder(answer.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
		}
		return answer.StatusCode, out
	}

	u := start("Clip.mp4", len(data))
	half := len(data) / 2
	if status, got := send(u, 0, data[:half]); status != 200 || got.Received != int64(half) {
		t.Fatalf("the first half: %d, %+v", status, got)
	}
	// The connection breaks in the middle of the second.
	conn := admin.halfway(server, u, half, data[half:])
	conn.Write(data[half : half+100])
	conn.Close()
	// Someone who gets no answer asks where to go on from.
	var now uploadJSON
	admin.want(200, "GET", "/api/v1/uploads/"+u.ID, "", &now)
	if now.Received != int64(half) || now.Name != "Clip.mp4" || now.Folder != "New" {
		t.Errorf("after breaking off: %+v", now)
	}
	if status, _ := send(u, 0, data[:half]); status != 409 {
		t.Errorf("the same again: %d", status)
	}
	admin.want(409, "POST", "/api/v1/uploads/"+u.ID+"/finish", `{}`, nil)
	if status, got := send(u, half, data[half:]); status != 200 || got.Received != int64(len(data)) {
		t.Errorf("the second half: %d, %+v", status, got)
	}
	var added struct {
		ItemID int64 `json:"item_id"`
	}
	admin.want(200, "POST", "/api/v1/uploads/"+u.ID+"/finish", `{}`, &added)
	if got, err := os.ReadFile(filepath.Join(root, "New/Clip.mp4")); err != nil || !bytes.Equal(got, data) || added.ItemID != admin.item("Clip") {
		t.Errorf("the file isn't what was sent: %v", err)
	}

	// Something that only looks like a film never gets in.
	playlist := []byte("#EXTM3U\n#EXTINF:1,\nfile:///etc/passwd\n")
	bad := start("Bad.avi", len(playlist))
	send(bad, 0, playlist)
	admin.want(400, "POST", "/api/v1/uploads/"+bad.ID+"/finish", `{}`, nil)
	admin.want(404, "GET", "/api/v1/uploads/"+bad.ID, "", nil)

	gone := start("Gone.mp4", 100)
	if w := admin.do("PUT", "/api/v1/uploads/"+gone.ID+"?offset=0&crc32=0", "x"); w.Code != 415 {
		t.Errorf("as JSON: %d", w.Code)
	}
	if w := admin.do("PUT", "/api/v1/uploads/"+gone.ID, "x", "Content-Type", "application/octet-stream"); w.Code != 400 {
		t.Errorf("without a place: %d", w.Code)
	}
	admin.want(204, "DELETE", "/api/v1/uploads/"+gone.ID, "", nil)
	var left struct{ Uploads []uploadJSON }
	admin.want(200, "GET", "/api/v1/uploads", "", &left)
	if len(left.Uploads) != 0 {
		t.Errorf("uploads left: %+v", left)
	}
}

// A connection that stops halfway must not keep its successor waiting.
func TestUploadTakesOver(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, _ := admin.addSamples("videos", "Film.mp4=h264-aac.mp4")
	admin.writable(id)
	server := httptest.NewServer(f.handler)
	defer server.Close()
	var u uploadJSON
	admin.want(201, "POST", "/api/v1/uploads", fmt.Sprintf(`{"library_id":%d,"name":"b.mp4","size":10}`, id), &u)
	part := []byte("0123456789")
	stuck := admin.halfway(server, u, 0, part)
	defer stuck.Close()
	stuck.Write(part[:3])

	r, err := http.NewRequestWithContext(t.Context(), "PUT", server.URL+partPath(u, 0, part), bytes.NewReader(part))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/octet-stream")
	r.AddCookie(admin.cookie)
	answer, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.StatusCode != 200 {
		t.Errorf("the second got %d", answer.StatusCode)
	}
}

func TestPlaylists(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	id, _ := admin.addSamples("videos", "A.mp4=h264-aac.mp4", "B.mp4=h264-aac.mp4", "C.mp4=h264-aac.mp4")
	viewer := f.viewer(admin)
	a, b, c := admin.item("A"), admin.item("B"), admin.item("C")

	var mine playlistJSON
	viewer.want(201, "POST", "/api/v1/playlists", `{"name":" Evening "}`, &mine)
	if mine.Name != "Evening" || !mine.Mine || mine.Shared || mine.Owner != "sam" {
		t.Errorf("made %+v", mine)
	}
	viewer.want(400, "POST", "/api/v1/playlists", `{"name":" "}`, nil)
	path := fmt.Sprintf("/playlists/%d", mine.ID)
	items := path + "/items"
	viewer.want(200, "POST", "/api/v1"+items, fmt.Sprintf(`{"item_ids":[%d,%d,%d,%d,999]}`, a, b, c, a), nil)
	if got := viewer.titles(items); !slices.Equal(got, []string{"A", "B", "C", "A"}) {
		t.Errorf("it has %v", got)
	}
	var list listJSON
	viewer.want(200, "GET", "/api/v1"+items, "", &list)
	e := list.Entries
	viewer.want(204, "POST", "/api/v1"+path+"/move", fmt.Sprintf(`{"entry":%d,"before":%d}`, e[2], e[0]), nil)
	viewer.want(204, "POST", "/api/v1"+path+"/move", fmt.Sprintf(`{"entry":%d,"before":0}`, e[0]), nil)
	viewer.want(204, "POST", "/api/v1"+path+"/remove", fmt.Sprintf(`{"entries":[%d]}`, e[3]), nil)
	if got := viewer.titles(items); !slices.Equal(got, []string{"C", "B", "A"}) {
		t.Errorf("after moving, it has %v", got)
	}
	mixed := viewer.titles(items + "?shuffle=7")
	if again := viewer.titles(items + "?shuffle=7"); !slices.Equal(again, mixed) {
		t.Errorf("the order changed from %v to %v", mixed, again)
	}
	slices.Sort(mixed)
	if !slices.Equal(mixed, []string{"A", "B", "C"}) {
		t.Errorf("shuffled, it has %v", mixed)
	}
	if got := viewer.titles(fmt.Sprintf("/libraries/%d/items?shuffle=7", id)); len(got) != 3 {
		t.Errorf("the library shuffled is %v", got)
	}
	viewer.want(400, "GET", "/api/v1"+items+"?shuffle=x", "", nil)

	// It's private, even from an admin, until its owner shares it.
	admin.want(404, "GET", "/api/v1"+path, "", nil)
	admin.want(404, "GET", "/api/v1"+items, "", nil)
	admin.want(404, "GET", "/api/v1"+path+"/artwork", "", nil)
	admin.want(404, "DELETE", "/api/v1"+path, "", nil)
	viewer.want(200, "PATCH", "/api/v1"+path, `{"shared":true}`, nil)
	if got := admin.titles(items); len(got) != 3 {
		t.Errorf("an admin sees %v", got)
	}
	admin.want(200, "GET", "/api/v1"+path+"/artwork", "", nil)
	for _, r := range [][3]string{
		{"DELETE", path, ""}, {"PATCH", path, `{"name":"x"}`}, {"POST", items, `{"item_ids":[1]}`},
		{"POST", path + "/remove", `{"entries":[1]}`}, {"POST", path + "/move", `{"entry":1,"before":0}`},
	} {
		admin.want(403, r[0], "/api/v1"+r[1], r[2], nil)
	}
	var top listJSON
	admin.want(200, "GET", fmt.Sprintf("/api/v1/libraries/%d/containers?kind=folder", id), "", &top)
	viewer.want(200, "POST", "/api/v1"+items, fmt.Sprintf(`{"container_id":%d}`, top.Containers[0].ID), nil)
	if got := viewer.titles(items); !slices.Equal(got, []string{"C", "B", "A", "A", "B", "C"}) {
		t.Errorf("with a folder added, it has %v", got)
	}
	viewer.want(204, "DELETE", "/api/v1"+path, "", nil)
	viewer.want(404, "GET", "/api/v1"+path, "", nil)
}

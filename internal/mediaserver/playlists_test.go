package mediaserver

import (
	"bytes"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

func TestPlaylists(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	number := func(o object) int64 { id, _ := parseID(o.ID); return id.key }
	song := f.search("0", `dc:title = "plain"`).objects[0]
	film := f.search("0", `dc:title contains "Film &"`).objects[0]
	photo := f.search("0", `dc:title = "turned"`).objects[0]

	user, err := f.db.AddUser(ctx, store.User{Name: "jo", PasswordHash: "x", Role: store.Admin}, true)
	must(err)
	id, err := f.db.AddPlaylist(ctx, user.ID, `Mine & "yours"`)
	must(err)
	_, err = f.db.AddToPlaylist(ctx, id, []int64{number(photo), number(song), number(film), number(song)})
	must(err)
	list := objectID{'p', id, ""}.String()

	hidden := func(what string) {
		t.Helper()
		if got := f.children("0"); got.total != 3 {
			t.Errorf("%s: the root has %s", what, got.titles())
		}
		for _, flag := range []string{browseMetadata, browseChildren} {
			if got := f.browse(list, flag, 0, 0, ""); got.code != 701 {
				t.Errorf("%s: %s gave %+v", what, flag, got)
			}
		}
		if got := f.search(list, "*"); got.code != 710 {
			t.Errorf("%s: searching gave %+v", what, got)
		}
		if resp, _ := f.do("GET", f.http.URL+"/art/"+list+".jpg", ""); resp.StatusCode != 404 {
			t.Errorf("%s: its picture gave %d", what, resp.StatusCode)
		}
	}
	hidden("private")
	if got := f.children(playlistsID); got.total != 0 || got.code != 0 {
		t.Errorf("without playlists: %+v", got)
	}
	before, _ := f.call("ContentDirectory", "GetSystemUpdateID")
	p := store.Playlist{ID: id, Name: `Mine & "yours"`, Shared: true}
	must(f.db.UpdatePlaylist(ctx, p))
	if after, _ := f.call("ContentDirectory", "GetSystemUpdateID"); after["Id"] == before["Id"] {
		t.Error("devices weren't told")
	}

	seen := 0
	f.walk("0", func(o object) {
		if o.ID == list {
			seen++
			if o.Class != "object.container.playlistContainer" || o.Title != p.Name || len(o.Art) == 0 {
				t.Errorf("the playlist is %+v", o)
			} else if resp, _ := f.do("GET", o.Art[0], ""); resp.StatusCode != 200 {
				t.Errorf("its picture gave %d", resp.StatusCode)
			}
		}
	})
	if seen != 1 {
		t.Errorf("the playlist was found %d times", seen)
	}
	if got := f.children(list).titles(); got != `turned, plain, Film & "Friends", plain` {
		t.Errorf("it holds %s", got)
	}
	if got := f.browse(list, browseChildren, 1, 2, ""); got.total != 4 || got.titles() != `plain, Film & "Friends"` {
		t.Errorf("a page of it is %+v", got)
	}
	if got := f.search(list, `upnp:class derivedfrom "object.item.audioItem"`); got.total != 2 || got.titles() != "plain, plain" {
		t.Errorf("the songs in it are %+v", got)
	}
	if got := f.search(playlistsID, "*"); got.total != 0 || got.code != 0 {
		t.Errorf("searching all playlists gave %+v", got)
	}

	// Only what's in shared libraries counts, everywhere.
	f.share(f.photos, false)
	if got := f.children(list); got.titles() != `plain, Film & "Friends", plain` || got.total != 3 {
		t.Errorf("with a private photo: %+v", got)
	}
	f.walk("0", func(o object) {
		if o.Title == "turned" {
			t.Errorf("found the private photo: %+v", o)
		}
	})
	if resp, _ := f.do("GET", f.browse(list, browseMetadata, 0, 0, "").objects[0].Art[0], ""); resp.StatusCode != 200 {
		t.Errorf("the picture is that of the private photo, or %d", resp.StatusCode)
	}
	f.share(f.music, false)
	f.share(f.videos, false)
	if got := f.children("0"); got.total != 0 {
		t.Errorf("with nothing shared, the root has %s", got.titles())
	}
	f.share(f.music, true)
	f.share(f.videos, true)
	f.share(f.photos, true)
	p.Shared = false
	must(f.db.UpdatePlaylist(ctx, p))
	hidden("private again")
}

// What users change has to reach devices.
func TestEditsReachDevices(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	film := f.search("0", `dc:title contains "Film &"`).objects[0]
	id, _ := parseID(film.ID)
	_, was := f.do("GET", film.Art[0], "")
	picture := testPicture(t)
	if err := f.db.SetPicture(ctx, store.Item{ID: id.key, LibraryID: f.videos.ID}, picture); err != nil {
		t.Fatal(err)
	}
	again := f.browse(film.ID, browseMetadata, 0, 0, "").objects[0]
	if resp, now := f.do("GET", again.Art[0], ""); resp.StatusCode != 200 || now == was || !strings.HasPrefix(now, "\xff\xd8") {
		t.Errorf("the chosen picture gave %d", resp.StatusCode)
	}
}

func testPicture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 300, 200)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

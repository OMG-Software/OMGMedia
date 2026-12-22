package store

import (
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

func TestPlaylists(t *testing.T) {
	s, ctx := openStore(t, filepath.Join(t.TempDir(), "test.db")), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lib := addLibrary(t, s, "/a", media.Music)
	other := addLibrary(t, s, "/b", media.Music)
	save(t, s, lib, record("1", "A", "B", "C", 1, 0), record("2", "B", "B", "C", 2, 0), record("3", "C", "B", "C", 3, 0))
	save(t, s, other, record("1", "Secret", "B", "C", 1, 0))
	items, err := s.Search(ctx, "", Page{})
	must(err)
	if len(items) == 0 { // an empty search finds nothing
		for _, l := range []Library{lib, other} {
			some, _, err := s.Items(ctx, l.ID, Page{})
			must(err)
			items = append(items, some...)
		}
	}
	jo, err := s.AddUser(ctx, User{Name: "jo", PasswordHash: "x", Role: Admin}, true)
	must(err)
	sam, err := s.AddUser(ctx, User{Name: "sam", PasswordHash: "x", Role: Admin}, false)
	must(err)
	other.DLNAVisible = false
	must(s.UpdateLibrary(ctx, other))

	last, err := s.Shared().UpdateID(ctx)
	must(err)
	expect := func(what string, change bool) {
		t.Helper()
		id, err := s.Shared().UpdateID(ctx)
		if err != nil || (id != last) != change {
			t.Errorf("%s: went from %d to %d, %v", what, last, id, err)
		}
		last = id
	}
	id, err := s.AddPlaylist(ctx, jo.ID, "List")
	must(err)
	_, err = s.AddToPlaylist(ctx, id, []int64{items[3].ID})
	must(err)
	expect("a private playlist", false)
	must(s.UpdatePlaylist(ctx, Playlist{ID: id, Name: "List", Shared: true}))
	expect("shared, but with nothing for devices", false)
	if all, err := s.Shared().Playlists(ctx); err != nil || len(all) != 0 {
		t.Errorf("devices see %+v, %v", all, err)
	}
	n, err := s.AddToPlaylist(ctx, id, []int64{items[0].ID, 999, items[1].ID, items[0].ID})
	if must(err); n != 3 {
		t.Errorf("added %d", n)
	}
	expect("with something for them", true)
	if p, err := s.Shared().Playlist(ctx, id); err != nil || p.Items != 3 {
		t.Errorf("devices see %+v, %v", p, err)
	}
	if p, err := s.Playlist(ctx, sam.ID, id); err != nil || p.Items != 4 || p.Owner != "jo" {
		t.Errorf("sam sees %+v, %v", p, err)
	}

	l, err := s.PlaylistItems(ctx, id, nil, Page{})
	must(err)
	e := l.Entries
	order := func(what string, want ...int64) {
		t.Helper()
		l, err := s.PlaylistItems(ctx, id, nil, Page{})
		if err != nil || !slices.Equal(l.Entries, want) {
			t.Errorf("%s: the order is %v, want %v, %v", what, l.Entries, want, err)
		}
	}
	must(s.MoveInPlaylist(ctx, id, e[3], e[0]))
	order("last to first", e[3], e[0], e[1], e[2])
	expect("moving", true)
	must(s.MoveInPlaylist(ctx, id, e[3], e[3]))
	order("before itself", e[3], e[0], e[1], e[2])
	must(s.MoveInPlaylist(ctx, id, e[0], 0))
	order("to the end", e[3], e[1], e[2], e[0])
	for _, bad := range [][2]int64{{999, 0}, {e[0], 999}} {
		if err := s.MoveInPlaylist(ctx, id, bad[0], bad[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("moving %v: %v", bad, err)
		}
	}
	must(s.RemoveFromPlaylist(ctx, id, []int64{e[1], 999}))
	order("one removed", e[3], e[2], e[0])

	// What's missing is left out, and comes back to its place.
	files, err := s.Files(ctx, lib.ID)
	must(err)
	i := slices.IndexFunc(files, func(f File) bool { return f.ItemID == items[1].ID })
	must(s.Reconcile(ctx, lib.ID, Reconcile{Missing: []int64{files[i].ID}}, time.Now()))
	order("one missing", e[3], e[0])

	seen := map[int64]bool{}
	for page := range 2 {
		l, err := s.PlaylistItems(ctx, id, new(int64(3)), Page{Offset: page, Limit: 1})
		if must(err); l.Total != 2 {
			t.Errorf("shuffled, it has %d", l.Total)
		}
		seen[l.Entries[0]] = true
	}
	if len(seen) != 2 {
		t.Errorf("shuffled, the pages overlap: %v", seen)
	}

	if _, err := s.AddToPlaylist(ctx, id, make([]int64, MaxEntries)); !errors.Is(err, ErrFull) {
		t.Errorf("too many: %v", err)
	}
	last, err = s.Shared().UpdateID(ctx)
	must(err)
	must(s.DeleteUser(ctx, jo.ID))
	expect("its owner is gone", true)
	if _, err := s.Playlist(ctx, sam.ID, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("without its owner: %v", err)
	}
}

// A device must never be told of a total that disagrees with the list it gets,
// whatever is being changed at that moment.
func TestSharedListWhileChanging(t *testing.T) {
	s, ctx := openStore(t, filepath.Join(t.TempDir(), "test.db")), t.Context()
	lib := addLibrary(t, s, "/a", media.Music)
	save(t, s, lib, record("1", "A", "B", "C", 1, 0), record("2", "B", "B", "C", 2, 0))
	user, err := s.AddUser(ctx, User{Name: "jo", PasswordHash: "x", Role: Admin}, true)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.AddPlaylist(ctx, user.ID, "List")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePlaylist(ctx, Playlist{ID: id, Name: "List", Shared: true}); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.Items(ctx, lib.ID, Page{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddToPlaylist(ctx, id, []int64{items[0].ID}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(done)
		for range 200 {
			if _, err := s.AddToPlaylist(ctx, id, []int64{items[1].ID}); err != nil {
				t.Error(err)
				return
			}
			l, err := s.PlaylistItems(ctx, id, nil, Page{})
			if err == nil {
				err = s.RemoveFromPlaylist(ctx, id, l.Entries[1:])
			}
			if err != nil {
				t.Error(err)
				return
			}
		}
	})
	defer wg.Wait()
	for {
		l, err := s.Shared().List(ctx, Query{List: id})
		if err != nil || len(l.Items) != l.Total {
			t.Fatalf("got %d of %d items, %v", len(l.Items), l.Total, err)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

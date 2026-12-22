package session

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Place is a queue: a list and where we are in it. What plays next is
// whatever follows. Nothing is copied, so the list can be a library of any
// size.
//
// List is the list's path in the API, so another kind of list only has to be
// added to listAt.
type Place struct {
	List  string
	Index int
}

const (
	window       = 100 // entries to read at a time
	queueTimeout = 10 * time.Second
)

// ErrList means that a queue isn't one we know.
var ErrList = errors.New("no such list to play from")

type list func(ctx context.Context, p store.Page) (store.Listing, error)

// listAt returns the list with a path, which comes from a browser. The user
// matters because playlists can be private.
func listAt(db *store.Store, userID int64, path string) (list, error) {
	u, err := url.Parse(path)
	if err != nil || u.IsAbs() || u.Host != "" {
		return nil, ErrList
	}
	query := u.Query()
	if u.Path == "/search" {
		text := query.Get("q")
		if len(text) > 200 {
			return nil, ErrList
		}
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			items, err := db.Search(ctx, text, p)
			return store.Listing{Items: items}, err
		}, nil
	}
	var seed *int64 // for a random but fixed order
	if text := query.Get("shuffle"); text != "" {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, ErrList
		}
		seed = &n
	}
	kind, rest, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	number, what, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(number, 10, 64)
	switch {
	case err != nil:
	case kind == "libraries" && what == "items":
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			if seed != nil {
				return db.ShuffledItems(ctx, id, *seed, p)
			}
			items, total, err := db.Items(ctx, id, p)
			return store.Listing{Items: items, Total: total}, err
		}, nil
	case kind == "containers" && what == "children":
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			if seed != nil {
				return db.ShuffledContainer(ctx, id, *seed, p)
			}
			return db.Browse(ctx, id, p)
		}, nil
	case kind == "playlists" && what == "items":
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			if _, err := db.Playlist(ctx, userID, id); err != nil {
				return store.Listing{}, err // it may be private by now
			}
			return db.PlaylistItems(ctx, id, seed, p)
		}, nil
	}
	return nil, ErrList
}

// chosen reports whether someone meant to play all of a list: a playlist, or
// anything that's shuffled. The web interface has the same rule.
func chosen(list string) bool {
	return strings.HasPrefix(list, "/playlists/") || strings.Contains(list, "shuffle=")
}

// track is something to play and where it was found. The place is empty if it
// isn't in a list.
type track struct {
	item  store.Item
	place Place
}

// reader reads one entry of a list at a time, keeping only what's nearby.
type reader struct {
	list   list
	start  int
	loaded bool
	near   store.Listing
}

// at returns an entry. item is nil for a container, and ok is false past
// either end.
func (r *reader) at(ctx context.Context, index int) (item *store.Item, ok bool, err error) {
	if index < 0 {
		return nil, false, nil
	}
	if start := index / window * window; !r.loaded || start != r.start {
		if r.near, err = r.list(ctx, store.Page{Offset: start, Limit: window}); err != nil {
			return nil, false, err
		}
		r.start, r.loaded = start, true
	}
	i := index - r.start
	if i < len(r.near.Containers) {
		return nil, true, nil
	}
	if i -= len(r.near.Containers); i < len(r.near.Items) {
		return &r.near.Items[i], true, nil
	}
	return nil, false, nil
}

// neighbour finds what comes after a track, or before it if step is -1: the
// nearest of the same kind. ok is false if there's nothing.
func neighbour(ctx context.Context, db *store.Store, userID int64, from track, step int) (found track, ok bool, err error) {
	if from.place.List == "" {
		return track{}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queueTimeout)
	defer cancel()
	entries, err := listAt(db, userID, from.place.List)
	if err != nil {
		return track{}, false, err
	}
	r := &reader{list: entries}
	index, there, err := r.find(ctx, from)
	if there || step < 0 {
		index += step
	} // else what followed it has taken its place
	for ; err == nil; index += step {
		var item *store.Item
		if item, ok, err = r.at(ctx, index); err != nil {
			break
		}
		if !ok || item == nil { // an end, or the containers before the items
			return track{}, false, nil
		}
		if item.Kind == from.item.Kind {
			return track{*item, Place{from.place.List, index}}, true, nil
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return track{}, false, nil // the list was deleted, so nothing follows
	}
	return track{}, false, fmt.Errorf("read the queue: %w", err)
}

// find returns where a track is now, as the list may have changed: the place
// nearest to where it was. If it isn't anywhere near, there is false, and the
// index is where it was.
func (r *reader) find(ctx context.Context, t track) (index int, there bool, err error) {
	was := t.place.Index
	item, ok, err := r.at(ctx, was)
	if err != nil || (ok && item != nil && item.ID == t.item.ID) {
		return was, err == nil, err
	}
	for _, page := range []int{was, was - window, was + window} {
		if _, _, err := r.at(ctx, page); err != nil {
			return was, false, err
		}
		if page < 0 {
			continue // nothing was read
		}
		for i := range r.near.Items {
			at := r.start + len(r.near.Containers) + i
			if r.near.Items[i].ID == t.item.ID && (!there || abs(at-was) < abs(index-was)) {
				index, there = at, true
			}
		}
	}
	if !there {
		return was, false, nil
	}
	return index, true, nil
}

func abs(n int) int { return max(n, -n) }

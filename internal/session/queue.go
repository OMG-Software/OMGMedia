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
// List is the list's path in the API, so another kind of list, such as a
// playlist or one in a random but fixed order, only has to be added to listAt.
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

// listAt returns the list with a path, which comes from a browser.
func listAt(db *store.Store, path string) (list, error) {
	u, err := url.Parse(path)
	if err != nil {
		return nil, ErrList
	}
	if u.Path == "/search" && !u.IsAbs() && u.Host == "" {
		text := u.Query().Get("q")
		if len(text) > 200 {
			return nil, ErrList
		}
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			items, err := db.Search(ctx, text, p)
			return store.Listing{Items: items}, err
		}, nil
	}
	kind, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	number, what, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(number, 10, 64)
	switch {
	case err != nil:
	case kind == "libraries" && what == "items":
		return func(ctx context.Context, p store.Page) (store.Listing, error) {
			items, total, err := db.Items(ctx, id, p)
			return store.Listing{Items: items, Total: total}, err
		}, nil
	case kind == "containers" && what == "children":
		return func(ctx context.Context, p store.Page) (store.Listing, error) { return db.Browse(ctx, id, p) }, nil
	}
	return nil, ErrList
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
func neighbour(ctx context.Context, db *store.Store, from track, step int) (found track, ok bool, err error) {
	if from.place.List == "" {
		return track{}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queueTimeout)
	defer cancel()
	entries, err := listAt(db, from.place.List)
	if err != nil {
		return track{}, false, err
	}
	r := &reader{list: entries}
	index, err := r.find(ctx, from)
	if err != nil {
		return track{}, false, fmt.Errorf("read the queue: %w", err)
	}
	for i := index + step; ; i += step {
		item, ok, err := r.at(ctx, i)
		if err != nil {
			return track{}, false, fmt.Errorf("read the queue: %w", err)
		}
		if !ok || item == nil { // an end, or the containers before the items
			return track{}, false, nil
		}
		if item.Kind == from.item.Kind {
			return track{*item, Place{from.place.List, i}}, true, nil
		}
	}
}

// find returns where a track is now, as the list may have changed. If it
// isn't nearby, we carry on from where it was.
func (r *reader) find(ctx context.Context, t track) (int, error) {
	item, ok, err := r.at(ctx, t.place.Index)
	if err != nil || (ok && item != nil && item.ID == t.item.ID) {
		return t.place.Index, err
	}
	for i := range r.near.Items {
		if r.near.Items[i].ID == t.item.ID {
			return r.start + len(r.near.Containers) + i, nil
		}
	}
	return t.place.Index, nil
}

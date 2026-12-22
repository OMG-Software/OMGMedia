package subsonic

import (
	"net/url"
	"strconv"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// An ID is a letter and a database key, so it stays the same when files are
// renamed or read again. Apps keep them, so never change what one means:
//
//	i7  a song
//	c7  an artist, an album or a folder
//	s7  the songs of the artist c7 that aren't in an album
//	p7  a playlist
//
// A library is a number alone, as apps expect one there. The ID of a picture is
// that of what it shows.
type objectID struct {
	what byte
	key  int64
}

func (id objectID) String() string {
	if id.key == 0 {
		return ""
	}
	return string(id.what) + strconv.FormatInt(id.key, 10)
}

func parseID(text string) (objectID, bool) {
	if len(text) < 2 {
		return objectID{}, false
	}
	switch text[0] {
	case 'i', 'c', 's', 'p':
	default:
		return objectID{}, false
	}
	key, ok := number(text[1:])
	return objectID{text[0], key}, ok && key > 0
}

// number reads a whole number that's written in the only way that we write it.
func number(text string) (int64, bool) {
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0 && strconv.FormatInt(n, 10) == text
}

func song(id int64) objectID      { return objectID{'i', id} }
func container(id int64) objectID { return objectID{'c', id} }

// id returns the ID that has to be in a parameter. If it isn't one, there's
// nothing with that ID.
func (r *request) id(name string, what ...byte) (objectID, error) {
	text := r.params.Get(name)
	if text == "" {
		return objectID{}, missing(name)
	}
	id, ok := parseID(text)
	if ok {
		for _, w := range what {
			if id.what == w {
				return id, nil
			}
		}
	}
	return id, store.ErrNotFound
}

// ids returns the keys in a parameter that can be repeated, which all have to be
// of one kind.
func ids(params url.Values, name string, what byte) ([]int64, error) {
	var all []int64
	for _, text := range params[name] {
		id, ok := parseID(text)
		if !ok || id.what != what {
			return nil, store.ErrNotFound
		}
		all = append(all, id.key)
	}
	return all, nil
}

// count returns a number in a parameter, or usual if it's not there.
func (r *request) count(name string, usual int) (int, error) {
	text := r.params.Get(name)
	if text == "" {
		return usual, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 || n > 1<<30 {
		return 0, missing(name)
	}
	return n, nil
}

// page reads how much of a list to return. most is the limit.
func (r *request) page(count, offset string, usual, most int) (store.Page, error) {
	n, err := r.count(count, usual)
	if err != nil {
		return store.Page{}, err
	}
	from, err := r.count(offset, 0)
	return store.Page{Offset: from, Limit: min(n, most)}, err
}

// library returns the library that an app wants to see, or 0 for all.
func (r *request) library() (int64, error) {
	n, err := r.count("musicFolderId", 0)
	return int64(n), err
}

// yes reads a parameter that's true or false.
func (r *request) yes(name string, usual bool) (bool, error) {
	text := r.params.Get(name)
	if text == "" {
		return usual, nil
	}
	b, err := strconv.ParseBool(text)
	if err != nil {
		return false, missing(name)
	}
	return b, nil
}

// position reads a place in a song, in units of one.
func (r *request) position(name string, one time.Duration) (time.Duration, error) {
	n, err := r.count(name, 0)
	return time.Duration(n) * one, err
}

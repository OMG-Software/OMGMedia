package library

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Field is something about an item that users can change.
type Field struct {
	Name string // as it's stored, so it never changes
	get  func(store.Item) string
	set  func(*store.Item, string) error // an empty string clears it
}

const (
	maxText = 300 // characters
	// takenLayout is how a browser writes a local date and time.
	takenLayout = "2006-01-02T15:04:05"
)

func textField(name string, of func(*store.Item) *string) Field {
	return Field{name, func(i store.Item) string { return *of(&i) }, func(i *store.Item, s string) error {
		if s = strings.TrimSpace(printable(s)); len([]rune(s)) > maxText {
			return fmt.Errorf("can't be longer than %d characters", maxText)
		}
		*of(i) = s
		return nil
	}}
}

func whole(s string, most int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > most {
		return 0, fmt.Errorf("must be a whole number up to %d", most)
	}
	return n, nil
}

// numberField is one where 0 means that it isn't known.
func numberField(name string, most int, of func(*store.Item) *int) Field {
	return Field{name, func(i store.Item) string {
		if n := *of(&i); n != 0 {
			return strconv.Itoa(n)
		}
		return ""
	}, func(i *store.Item, s string) (err error) {
		n := 0
		if s != "" {
			if n, err = whole(s, most); err != nil {
				return err
			}
		}
		*of(i) = n
		return nil
	}}
}

// countField is one where 0 is a number like any other.
func countField(name string, most int, of func(*store.Item) **int) Field {
	return Field{name, func(i store.Item) string {
		if n := *of(&i); n != nil {
			return strconv.Itoa(*n)
		}
		return ""
	}, func(i *store.Item, s string) error {
		if s == "" {
			*of(i) = nil
			return nil
		}
		n, err := whole(s, most)
		if err == nil {
			*of(i) = &n
		}
		return err
	}}
}

var (
	titleField = func() Field {
		f := textField("title", func(i *store.Item) *string { return &i.Title })
		set := f.set
		f.set = func(i *store.Item, s string) error {
			if strings.TrimSpace(printable(s)) == "" {
				return errors.New("can't be empty")
			}
			return set(i, s)
		}
		return f
	}()
	yearField   = numberField("year", 9999, func(i *store.Item) *int { return &i.Year })
	videoFields = []Field{
		titleField, yearField,
		textField("series", func(i *store.Item) *string { return &i.Series }),
		countField("season", 999, func(i *store.Item) **int { return &i.Season }),
		countField("episode", 9999, func(i *store.Item) **int { return &i.Episode }),
	}
	musicFields = []Field{
		titleField,
		textField("artist", func(i *store.Item) *string { return &i.Artist }),
		textField("album_artist", func(i *store.Item) *string { return &i.AlbumArtist }),
		textField("album", func(i *store.Item) *string { return &i.Album }),
		numberField("disc", 999, func(i *store.Item) *int { return &i.Disc }),
		numberField("track", 9999, func(i *store.Item) *int { return &i.Track }),
		yearField,
	}
	photoFields = []Field{titleField, {"taken", func(i store.Item) string {
		if i.Taken.IsZero() {
			return ""
		}
		return i.Taken.Format(takenLayout)
	}, func(i *store.Item, s string) error {
		// Browsers leave out seconds that are zero.
		for _, layout := range []string{takenLayout, "2006-01-02T15:04"} {
			if t, err := time.Parse(layout, s); err == nil && t.Year() >= 1000 {
				i.Taken = t
				return nil
			}
		}
		return errors.New("must be a date and a time")
	}}}
)

// fieldsOf returns what can be changed about one kind of item.
func fieldsOf(lib media.LibraryKind, kind media.Kind) []Field {
	switch {
	case lib == media.Photos:
		return photoFields
	case kind == media.Audio:
		return musicFields
	}
	return videoFields
}

// Value is what a field holds.
type Value struct {
	Name   string
	Value  string
	Found  string // what it would be if nobody had changed it
	Edited bool
}

// Values returns everything that can be changed about an item.
func Values(lib media.LibraryKind, f store.File, info *media.Info, edits store.Edits) []Value {
	now, found := Describe(lib, f.Path, f.ModTime, info, edits), Describe(lib, f.Path, f.ModTime, info, nil)
	var all []Value
	for _, field := range fieldsOf(lib, now.Kind) {
		_, edited := edits[field.Name]
		all = append(all, Value{field.Name, field.get(now.Item), field.get(found.Item), edited})
	}
	return all
}

// FieldError means that something can't be what a user wants it to be.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string {
	return "the " + strings.ReplaceAll(e.Field, "_", " ") + " " + e.Err.Error()
}

// Edit changes some fields of an item, where nil means to go back to what was
// found. It returns all of the item's edits, and what they result in. A value
// that's the same as what was found is no edit.
func Edit(lib media.LibraryKind, f store.File, info *media.Info, edits store.Edits, changes map[string]*string) (store.Edits, *store.Description, error) {
	edits = maps.Clone(edits)
	if edits == nil {
		edits = store.Edits{}
	}
	found := Describe(lib, f.Path, f.ModTime, info, nil)
	left := maps.Clone(changes)
	for _, field := range fieldsOf(lib, found.Kind) {
		value, ok := changes[field.Name]
		delete(left, field.Name)
		if !ok {
			continue
		}
		if value == nil {
			delete(edits, field.Name)
			continue
		}
		var i store.Item
		if err := field.set(&i, *value); err != nil {
			return nil, nil, &FieldError{field.Name, err}
		}
		if edits[field.Name] = field.get(i); edits[field.Name] == field.get(found.Item) {
			delete(edits, field.Name)
		}
	}
	for name := range left {
		return nil, nil, &FieldError{name, errors.New("can't be changed for this kind of file")}
	}
	if err := episode(lib, found, edits); err != nil {
		return nil, nil, err
	}
	d := Describe(lib, f.Path, f.ModTime, info, edits)
	for _, m := range d.Memberships {
		for i := range m.Path {
			m.Path[i].Rename = m.Path[i].Kind != store.Folder
		}
	}
	return edits, d, nil
}

// episode checks that something in a series says where in it.
func episode(lib media.LibraryKind, found *store.Description, edits store.Edits) error {
	if found.Kind != media.Video || lib == media.Photos {
		return nil
	}
	i := found.Item
	for _, field := range videoFields {
		if value, ok := edits[field.Name]; ok {
			_ = field.set(&i, value) // it has just been checked
		}
	}
	if i.Series == "" {
		return nil // whatever the numbers are, they say nothing
	}
	if i.Season == nil {
		return &FieldError{"season", errors.New("is needed too for something in a series")}
	}
	if i.Episode == nil {
		return &FieldError{"episode", errors.New("is needed too for something in a series")}
	}
	return nil
}

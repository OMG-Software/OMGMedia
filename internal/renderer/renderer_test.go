package renderer

import (
	"errors"
	"fmt"
	"testing"
)

type device struct {
	Renderer
	id, name string
}

func (d *device) Info() Info { return Info{ID: d.id, Name: d.name} }

func TestRegistry(t *testing.T) {
	changes := 0
	r := &Registry{Changed: func() { changes++ }}
	expect := func(what string, wantChanges int, want string) {
		t.Helper()
		got := ""
		for _, i := range r.List() {
			got += i.Name + " "
		}
		if got != want || changes != wantChanges {
			t.Errorf("%s: %q after %d changes, want %q after %d", what, got, changes, want, wantChanges)
		}
	}
	tv, speaker := &device{id: "1", name: "tv"}, &device{id: "2", name: "Speaker"}
	r.Add(tv)
	r.Add(speaker)
	expect("added", 2, "Speaker tv ")
	renamed := &device{id: "1", name: "Bedroom"}
	r.Add(renamed)
	expect("replaced", 3, "Bedroom Speaker ")
	r.Remove(tv)
	expect("removing the one that was replaced", 3, "Bedroom Speaker ")
	if d, ok := r.Get("1"); !ok || d != Renderer(renamed) {
		t.Errorf("got %v", d)
	}
	r.Remove(renamed)
	expect("removed", 4, "Speaker ")
	if _, ok := r.Get("1"); ok {
		t.Error("it's still there")
	}
}

func TestRefused(t *testing.T) {
	if !Refused(fmt.Errorf("wrapped: %w", &RefusedError{"no"})) || Refused(errors.New("no")) || Refused(nil) {
		t.Error("wrong")
	}
}

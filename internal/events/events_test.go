package events

import "testing"

func TestHub(t *testing.T) {
	var h Hub
	h.Publish(Event{Type: "nobody is listening"})
	jo, sam, slow := h.Subscribe(1), h.Subscribe(2), h.Subscribe(2)
	h.Publish(Event{Type: "all"})
	h.Publish(Event{Type: "jo", UserID: 1})
	if a, b := <-jo.C, <-jo.C; a.Type != "all" || b.Type != "jo" {
		t.Errorf("jo got %v, %v", a, b)
	}
	if e := <-sam.C; e.Type != "all" || len(sam.C) != 0 {
		t.Errorf("sam got %v and %d more", e, len(sam.C))
	}

	for range backlog + 5 {
		h.Publish(Event{Type: "burst"})
		<-sam.C // keeps up
	}
	n := 0
	for range slow.C { // ends, because it was cut off
		n++
	}
	if n != backlog {
		t.Errorf("the slow listener got %d events", n)
	}
	h.Publish(Event{Type: "after"})
	if e := <-sam.C; e.Type != "after" {
		t.Errorf("sam got %v", e)
	}
	slow.Close()
	sam.Close()
	sam.Close()
	if _, open := <-sam.C; open {
		t.Error("still open after Close")
	}
}

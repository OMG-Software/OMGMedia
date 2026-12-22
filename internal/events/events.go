// Package events passes news from the server to connected browsers.
package events

import "sync"

// Event is one piece of news.
type Event struct {
	Type string
	Data any // sent as JSON
	// UserID limits the event to one user. 0 means everyone.
	UserID int64
}

// backlog is how many events may wait for a slow listener.
const backlog = 64

// Hub sends each event to every subscriber. The zero value is ready to use.
type Hub struct {
	mu   sync.Mutex
	subs map[*Subscription]bool
}

// Subscription receives events for one user.
type Subscription struct {
	// C is closed if the listener falls too far behind. It should then
	// subscribe again and fetch the current state.
	C      <-chan Event
	c      chan Event
	userID int64
	hub    *Hub
}

// Subscribe starts listening on behalf of a user. Call Close when done.
func (h *Hub) Subscribe(userID int64) *Subscription {
	c := make(chan Event, backlog)
	s := &Subscription{C: c, c: c, userID: userID, hub: h}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[*Subscription]bool{}
	}
	h.subs[s] = true
	return s
}

// Close stops listening. It's safe to call more than once.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.drop(s)
}

func (h *Hub) drop(s *Subscription) {
	if h.subs[s] {
		delete(h.subs, s)
		close(s.c)
	}
}

// Publish sends an event. It never waits: a listener that can't keep up is
// cut off, so that it can't hold up the others.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if e.UserID != 0 && e.UserID != s.userID {
			continue
		}
		select {
		case s.c <- e:
		default:
			h.drop(s)
		}
	}
}

package mediaserver

import (
	"context"
	"net/http"
	"net/netip"
	"sync"
)

// shares limits what each device can have going on at once, so that one can't
// use up what's there for all of them.
type shares struct {
	each int

	mu    sync.Mutex
	taken map[netip.Addr]*share
}

type share struct {
	slots chan struct{}
	users int // who holds it, or waits for it
}

// take waits until a device has room for one more. The caller has to call done
// if there's no error.
func (s *shares) take(ctx context.Context, device netip.Addr) (done func(), err error) {
	s.mu.Lock()
	if s.taken == nil {
		s.taken = map[netip.Addr]*share{}
	}
	mine := s.taken[device]
	if mine == nil {
		mine = &share{slots: make(chan struct{}, s.each)}
		s.taken[device] = mine
	}
	mine.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if mine.users--; mine.users == 0 {
			delete(s.taken, device)
		}
	}
	select {
	case mine.slots <- struct{}{}:
		return func() { <-mine.slots; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// from returns the address of whoever sent a request. All that can't be read
// are one, but protect has turned those away.
func from(r *http.Request) netip.Addr {
	a, _ := netip.ParseAddrPort(r.RemoteAddr)
	return a.Addr().Unmap().WithZone("")
}

// fairly keeps a device from having many calls answered at once. An answer can
// take megabytes, and stays in memory until the device has read it.
func (s *Server) fairly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		done, err := s.calls.take(r.Context(), from(r))
		if err != nil {
			return // it has gone
		}
		defer done()
		next.ServeHTTP(w, r)
	})
}

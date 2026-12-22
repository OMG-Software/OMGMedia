package mediaserver

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
)

type visitorKey struct{}

// visitor returns who sent a request, and so how to treat them.
func visitor(r *http.Request) device.Visitor {
	if v, ok := r.Context().Value(visitorKey{}).(device.Visitor); ok {
		return v
	}
	return device.Visitor{Profile: device.Unknown(), Name: "A device at " + clientName(r)}
}

// welcome finds out which device it is, and turns away those that are blocked.
// All that a device can ask of us goes through here.
func (s *Server) welcome(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Visit == nil {
			next.ServeHTTP(w, r)
			return
		}
		at, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			http.Error(w, "unknown address", http.StatusForbidden)
			return
		}
		from := at.Addr().Unmap().WithZone("")
		// Something that a device is being sent has to end when it's blocked.
		// Look first, so that blocking it can't fall in between.
		ctx, leave := s.visits.enter(r.Context(), from)
		defer leave()
		v := s.Visit(from, r.Header, purpose(r))
		if v.Blocked {
			s.Log.Debug("turned away a blocked device", "from", from)
			http.Error(w, "this device is blocked", http.StatusForbidden)
			return
		}
		control := http.NewResponseController(w)
		stop := context.AfterFunc(ctx, func() {
			if r.Context().Err() == nil {
				_ = control.SetReadDeadline(time.Now())
				_ = control.SetWriteDeadline(time.Now()) // a paused device doesn't read
			}
		})
		defer stop()
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, visitorKey{}, v)))
		if ctx.Err() != nil && r.Context().Err() == nil {
			panic(http.ErrAbortHandler) // and the connection goes too
		}
	})
}

// purpose returns what a request is for.
func purpose(r *http.Request) device.Purpose {
	if r.Method == http.MethodPost || r.Method == "SUBSCRIBE" {
		return device.Asking
	}
	if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, CastPath) {
		return device.Fetching // which is what it asks about
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		for _, path := range []string{"/media/", preparedPath, "/converted/", "/art/", subtitlePath, CastPath} {
			if strings.HasPrefix(r.URL.Path, path) {
				return device.Fetching
			}
		}
	}
	return device.Looking
}

// TurnAway ends all that a device has from us now: what it's being sent, and
// its subscriptions. It's for one that has just been blocked.
func (s *Server) TurnAway(a netip.Addr) {
	a = a.Unmap().WithZone("")
	s.visits.end(a)
	s.directory.Drop(a)
	s.connections.Drop(a)
}

// visits are the requests that are being answered, by address.
type visits struct {
	mu   sync.Mutex
	last int
	all  map[netip.Addr]map[int]context.CancelFunc
}

func (v *visits) enter(ctx context.Context, from netip.Addr) (_ context.Context, leave func()) {
	ctx, cancel := context.WithCancel(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.all == nil {
		v.all = map[netip.Addr]map[int]context.CancelFunc{}
	}
	if v.all[from] == nil {
		v.all[from] = map[int]context.CancelFunc{}
	}
	v.last++
	id := v.last
	v.all[from][id] = cancel
	return ctx, func() {
		cancel()
		v.mu.Lock()
		defer v.mu.Unlock()
		if delete(v.all[from], id); len(v.all[from]) == 0 {
			delete(v.all, from)
		}
	}
}

func (v *visits) end(from netip.Addr) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, cancel := range v.all[from] {
		cancel()
	}
}

package gena

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NotifyPath is where a Subscriber has to be reachable.
const NotifyPath = "/notify/"

const (
	shortest    = time.Minute // to renew more often than this isn't worth it
	retryAfter  = time.Minute
	goodbyeTime = 3 * time.Second
)

// Subscriber hears about changes on other devices. It handles the NOTIFY
// requests that they send.
//
// It only says that something has changed, and not what. Events can be forged,
// get lost and arrive out of order, and some devices never send any. So a
// listener has to be able to ask the device how things are, and once it can do
// that, there's nothing to gain from having a second version of the truth.
type Subscriber struct {
	HTTP *http.Client
	Log  *slog.Logger

	mu        sync.Mutex
	listeners map[string]*listener // by a secret in the address
}

type listener struct {
	from  netip.Addr
	heard func()
	sid   string // empty until the device has told us
}

// Listen calls heard whenever a device sends an event, until ctx is cancelled.
// to is the service's address for subscribing, and here is an address of ours
// that the device can reach. It keeps trying if the device refuses.
func (s *Subscriber) Listen(ctx context.Context, to *url.URL, here netip.AddrPort, heard func()) {
	from, err := netip.ParseAddr(to.Hostname())
	if err != nil {
		return // it's always an address, as names aren't accepted
	}
	secret := rand.Text()
	l := &listener{from: from.Unmap(), heard: heard}
	s.mu.Lock()
	if s.listeners == nil {
		s.listeners = map[string]*listener{}
	}
	s.listeners[secret] = l
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.listeners, secret)
		s.mu.Unlock()
	}()

	callback := "<http://" + here.String() + NotifyPath + secret + ">"
	sid := ""
	for {
		var wait time.Duration
		if sid != "" {
			_, wait, err = s.ask(ctx, "SUBSCRIBE", to, http.Header{"SID": {sid}, "TIMEOUT": {timeout}})
		}
		if sid == "" || err != nil {
			// The device has started again, or forgotten us.
			s.setSID(l, "")
			sid, wait, err = s.ask(ctx, "SUBSCRIBE", to, http.Header{"CALLBACK": {callback}, "NT": {"upnp:event"}, "TIMEOUT": {timeout}})
			if err == nil && sid == "" {
				err = errors.New("no SID")
			}
			s.setSID(l, sid)
		}
		if err != nil {
			if ctx.Err() == nil {
				s.Log.Debug("a device isn't sending events, so it's only asked now and then", "device", from, "error", err)
			}
			wait = 2 * retryAfter
		}
		timer := time.NewTimer(wait / 2) // well before it runs out
		select {
		case <-ctx.Done():
			timer.Stop()
			if sid != "" {
				goodbye, cancel := context.WithTimeout(context.WithoutCancel(ctx), goodbyeTime)
				defer cancel()
				_, _, _ = s.ask(goodbye, "UNSUBSCRIBE", to, http.Header{"SID": {sid}}) // or it runs out by itself
			}
			return
		case <-timer.C:
		}
	}
}

var timeout = fmt.Sprintf("Second-%d", int(length.Seconds()))

func (s *Subscriber) setSID(l *listener, sid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l.sid = sid
}

// ask sends a request about a subscription. It returns the subscription's ID
// and how long it will last.
func (s *Subscriber) ask(ctx context.Context, method string, to *url.URL, header http.Header) (sid string, lasts time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, to.String(), nil)
	if err != nil {
		return "", 0, err
	}
	r.Header = header // written as it is, since devices may care about the case
	resp, err := s.HTTP.Do(r)
	if err != nil {
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err
		}
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("status %d", resp.StatusCode)
	}
	return resp.Header.Get("Sid"), parseTimeout(resp.Header.Get("Timeout")), nil
}

// parseTimeout reads how long a subscription lasts, such as Second-1800.
func parseTimeout(text string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(text)), "second-"))
	if err != nil || seconds <= 0 {
		return length // it may say infinite
	}
	return min(max(time.Duration(seconds)*time.Second, shortest), length)
}

// ServeHTTP takes an event from a device.
func (s *Subscriber) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	remote, _ := netip.ParseAddrPort(r.RemoteAddr)
	s.mu.Lock()
	l := s.listeners[strings.TrimPrefix(r.URL.Path, NotifyPath)]
	// The first event can arrive before the device has told us the ID.
	ok := l != nil && l.from == remote.Addr().Unmap() && (l.sid == "" || l.sid == r.Header.Get("Sid"))
	s.mu.Unlock()
	if !ok {
		http.Error(w, "no such subscription", http.StatusPreconditionFailed)
		return
	}
	w.Header().Set("Content-Length", "0")
	l.heard()
}

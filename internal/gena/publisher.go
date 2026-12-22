// Package gena tells devices when something changes, using UPnP's events.
package gena

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	// length is how long every subscription lasts unless it's renewed,
	// whatever was asked for. The UPnP specification wants at least this.
	length = 30 * time.Minute

	maxSubscriptions = 64
	// maxEach limits one device. A device that forgets to unsubscribe, such
	// as a TV being unplugged, loses its oldest one.
	maxEach = 8

	maxCallback  = 1024 // characters
	maxCallbacks = 3    // addresses in one subscription
	sendTimeout  = 5 * time.Second
)

// Variable is a state variable and its value.
type Variable struct{ Name, Value string }

// Publisher sends one service's events. It handles its SUBSCRIBE and
// UNSUBSCRIBE requests.
type Publisher struct {
	// State returns every variable that sends events, for new subscribers.
	State func(context.Context) ([]Variable, error)
	Log   *slog.Logger

	send func(ctx context.Context, to *url.URL, header http.Header, body []byte) (status int, err error) // nil for HTTP

	wg   sync.WaitGroup
	mu   sync.Mutex
	ctx  context.Context // nil unless running
	subs []*subscription // oldest first
}

type subscription struct {
	id        string
	from      netip.Addr
	callbacks []*url.URL
	stop      context.CancelFunc
	wake      chan struct{} // holds one signal

	// The publisher's mu protects these.
	expires time.Time
	pending []Variable
}

// Run lets devices subscribe until ctx is cancelled.
func (p *Publisher) Run(ctx context.Context) error {
	p.mu.Lock()
	p.ctx = ctx
	p.mu.Unlock()
	<-ctx.Done()
	p.mu.Lock()
	p.ctx = nil // so nothing can start while waiting
	p.mu.Unlock()
	p.wg.Wait()
	return nil
}

// Subscribed reports whether anyone is listening.
func (p *Publisher) Subscribed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.subs) > 0
}

// Publish tells every subscriber about changes. It doesn't wait. If a device
// is slow, it only gets the latest value of each variable.
func (p *Publisher) Publish(changes ...Variable) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.subs {
		for _, c := range changes {
			s.pending = slices.DeleteFunc(s.pending, func(v Variable) bool { return v.Name == c.Name })
			s.pending = append(s.pending, c)
		}
		s.signal()
	}
}

func (s *subscription) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (p *Publisher) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, why string) {
		p.Log.Debug("refused a subscription", "from", r.RemoteAddr, "reason", why)
		http.Error(w, why, status)
	}
	sid, callback, nt := r.Header.Get("SID"), r.Header.Get("CALLBACK"), r.Header.Get("NT")
	if sid != "" && (callback != "" || nt != "") {
		refuse(http.StatusBadRequest, "SID can't be used with CALLBACK or NT")
		return
	}
	switch {
	case r.Method == "UNSUBSCRIBE":
		if !p.remove(sid) {
			refuse(http.StatusPreconditionFailed, "no such subscription")
		}
	case sid != "":
		if !p.renew(sid) {
			refuse(http.StatusPreconditionFailed, "no such subscription")
			return
		}
		accept(w, sid)
	case nt != "upnp:event":
		refuse(http.StatusPreconditionFailed, "NT must be upnp:event")
	default:
		remote, _ := netip.ParseAddrPort(r.RemoteAddr)
		callbacks := parseCallbacks(callback, remote.Addr())
		if len(callbacks) == 0 {
			refuse(http.StatusPreconditionFailed, "CALLBACK must be an address on the device that's subscribing")
			return
		}
		s, start := p.add(remote.Addr().Unmap(), callbacks)
		if s == nil {
			refuse(http.StatusServiceUnavailable, "too many subscriptions")
			return
		}
		accept(w, s.id)
		// The device needs to know the ID before it gets an event with it.
		_ = http.NewResponseController(w).Flush() // if this fails, so will the event
		start()
	}
}

func accept(w http.ResponseWriter, id string) {
	h := w.Header()
	h["SID"] = []string{id}
	h["TIMEOUT"] = []string{fmt.Sprintf("Second-%d", int(length.Seconds()))}
	h.Set("Content-Length", "0")
	w.WriteHeader(http.StatusOK)
}

// parseCallbacks reads the addresses to send events to, leaving out any that
// aren't on the device that asked. Otherwise anyone could make us send
// requests to other machines, which is known as CallStranger (CVE-2020-12695).
func parseCallbacks(header string, from netip.Addr) []*url.URL {
	from = from.Unmap().WithZone("")
	if len(header) > maxCallback || !lan.IsLocal(from) {
		return nil
	}
	var found []*url.URL
	for rest := header; len(found) < maxCallbacks; {
		_, after, ok := strings.Cut(rest, "<")
		if !ok {
			break
		}
		var text string
		if text, rest, ok = strings.Cut(after, ">"); !ok {
			break
		}
		u, err := url.Parse(text)
		if err != nil || u.Scheme != "http" || u.User != nil || u.Port() == "0" {
			continue
		}
		// Only an IP address will do. A name could lead somewhere else by
		// the time it's used.
		if a, err := netip.ParseAddr(u.Hostname()); err != nil || a.Unmap() != from {
			continue
		}
		u.Fragment = ""
		found = append(found, u)
	}
	return found
}

// add makes a subscription. Calling start sends its first event.
func (p *Publisher) add(from netip.Addr, callbacks []*url.URL) (s *subscription, start func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx == nil {
		return nil, nil
	}
	var same []*subscription
	for _, other := range p.subs {
		if other.from == from {
			same = append(same, other)
		}
	}
	if len(same) >= maxEach {
		p.drop(same[0])
	}
	if len(p.subs) >= maxSubscriptions {
		return nil, nil
	}
	ctx, stop := context.WithCancel(p.ctx)
	s = &subscription{
		id: "uuid:" + uuid.NewV4().String(), from: from, callbacks: callbacks, stop: stop,
		wake: make(chan struct{}, 1), expires: time.Now().Add(length),
	}
	p.subs = append(p.subs, s)
	return s, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.ctx != nil {
			p.wg.Go(func() { p.serve(ctx, s) })
		}
	}
}

// drop ends a subscription. Call it with mu held.
func (p *Publisher) drop(s *subscription) {
	s.stop()
	p.subs = slices.DeleteFunc(p.subs, func(other *subscription) bool { return other == s })
}

func (p *Publisher) find(id string) *subscription {
	if i := slices.IndexFunc(p.subs, func(s *subscription) bool { return s.id == id }); i >= 0 {
		return p.subs[i]
	}
	return nil
}

func (p *Publisher) remove(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.find(id)
	if s != nil {
		p.drop(s)
	}
	return s != nil
}

func (p *Publisher) renew(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.find(id)
	if s != nil {
		s.expires = time.Now().Add(length)
	}
	return s != nil
}

// serve sends a subscription's events until it ends.
func (p *Publisher) serve(ctx context.Context, s *subscription) {
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.drop(s)
	}()
	state, err := p.State(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.Log.Error("can't send an event", "error", err)
		}
		return
	}
	var key uint32
	if !p.deliver(ctx, s, key, state) {
		return
	}
	last := map[string]string{} // what the device was told
	for _, v := range state {
		last[v.Name] = v.Value
	}
	for {
		p.mu.Lock()
		changes, left := s.pending, time.Until(s.expires)
		s.pending = nil
		p.mu.Unlock()
		if left <= 0 {
			return
		}
		changes = slices.DeleteFunc(changes, func(v Variable) bool {
			old, ok := last[v.Name]
			last[v.Name] = v.Value
			return ok && old == v.Value
		})
		if len(changes) > 0 {
			if key = next(key); !p.deliver(ctx, s, key, changes) {
				return
			}
			continue
		}
		expiry := time.NewTimer(left)
		select {
		case <-ctx.Done():
			expiry.Stop()
			return
		case <-s.wake:
		case <-expiry.C:
		}
		expiry.Stop()
	}
}

// next returns the key of the event after one with this key. Only the first
// event of all is 0.
func next(key uint32) uint32 {
	if key++; key == 0 {
		return 1
	}
	return key
}

// deliver sends one event. It returns false if the subscription should end.
// If the device can't be reached that isn't so, as it may be back later.
func (p *Publisher) deliver(ctx context.Context, s *subscription, key uint32, variables []Variable) bool {
	send := p.send
	if send == nil {
		send = notify
	}
	header := http.Header{ // devices may care about the case
		"CONTENT-TYPE": {`text/xml; charset="utf-8"`}, "NT": {"upnp:event"}, "NTS": {"upnp:propchange"},
		"SID": {s.id}, "SEQ": {fmt.Sprint(key)}, "User-Agent": {upnp.Product},
	}
	body := propertySet(variables)
	for _, to := range s.callbacks {
		attempt, cancel := context.WithTimeout(ctx, sendTimeout)
		status, err := send(attempt, to, header, body)
		cancel()
		switch {
		case ctx.Err() != nil:
			return false
		case err != nil:
			p.Log.Debug("couldn't send an event", "to", s.from, "error", err)
		case status == http.StatusPreconditionFailed:
			return false // the device has forgotten the subscription
		case status/100 == 2:
			return true
		}
	}
	return true
}

func propertySet(variables []Variable) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n" + `<e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0">`)
	for _, v := range variables {
		fmt.Fprintf(&b, "<e:property><%s>", v.Name)
		_ = xml.EscapeText(&b, []byte(v.Value)) // a buffer never fails
		fmt.Fprintf(&b, "</%s></e:property>", v.Name)
	}
	b.WriteString(`</e:propertyset>`)
	return b.Bytes()
}

// client sends events. It uses no proxy, follows no redirects, and so only
// ever talks to the address it was given.
var client = &http.Client{
	Timeout:       sendTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext:            (&net.Dialer{Timeout: sendTimeout}).DialContext,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 16 << 10,
	},
}

func notify(ctx context.Context, to *url.URL, header http.Header, body []byte) (int, error) {
	r, err := http.NewRequestWithContext(ctx, "NOTIFY", to.String(), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	r.Header = header.Clone()
	resp, err := client.Do(r)
	if err != nil {
		// The full address may hold something private.
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err
		}
		return 0, err
	}
	return resp.StatusCode, resp.Body.Close()
}

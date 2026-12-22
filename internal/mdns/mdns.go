// Package mdns finds services on the local network that announce themselves
// by multicast DNS (RFC 6762), such as Chromecasts. It only looks. It never
// answers anyone.
//
// Other programs on this computer, such as Avahi, use the same port. So
// questions are sent from another, which devices then answer to, and we listen
// to the shared port in a way that takes nothing away from them.
package mdns

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const (
	port       = 5353
	maxMessage = 9000 // bytes, with the headers of the packet, says RFC 6762
	ttl        = 255  // likewise

	// The first question asks for answers to be sent to us alone, and the
	// second doesn't, in case a device ignores one kind. RFC 6762 asks for a
	// second between them.
	repeatAfter = time.Second

	// These are the same as for package ssdp, for the same reasons.
	checkInterval  = 5 * time.Second
	searchInterval = 2 * time.Minute
	sleptFor       = 10 * time.Second
)

var group = netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 251}), port)

// Browser looks for one kind of service. It copes with the network changing, or
// not being there yet.
type Browser struct {
	Service string // such as _googlecast._tcp
	// Networks returns where to look. It's asked regularly. Nothing is sent
	// anywhere else, and what's heard from elsewhere is ignored.
	Networks func() ([]lan.Network, error)
	// Found is told whenever a device says that it offers the service, which
	// is often, or no longer does. It must return at once.
	Found func(Instance)
	Log   *slog.Logger

	listen, listenShared func() (socket, error) // nil for the real network
	wall                 func() time.Time       // nil for the real clock
}

// socket is what lan.Multicast does. Tests replace it.
type socket interface {
	Read(buf []byte) (n int, from netip.AddrPort, index int, err error)
	Write(data []byte, via lan.Network, to netip.AddrPort) error
	Join(lan.Network) error
	Leave(lan.Network)
	Close() error
}

func listen() (socket, error) {
	s, err := lan.ListenMulticast("0.0.0.0:0", group, ttl)
	if err != nil {
		return nil, err // and not a nil pointer that isn't a nil socket
	}
	return s, nil
}

func listenShared() (socket, error) {
	s, err := lan.ListenShared(group, ttl)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Run looks for the service until ctx is cancelled.
func (b *Browser) Run(ctx context.Context) error {
	r := &running{Browser: b, open: listen, openShared: listenShared, now: time.Now}
	if b.listen != nil {
		r.open, r.openShared = b.listen, b.listenShared
	}
	if b.wall != nil {
		r.now = b.wall
	}
	for i, unicast := range []bool{true, false} {
		q, err := query(b.Service, unicast)
		if err != nil {
			return err
		}
		r.questions[i] = q
	}
	defer r.disconnect()
	r.checked, r.checkedWall = time.Now(), r.now()
	r.check()
	regular := time.NewTicker(checkInterval)
	defer regular.Stop()
	for {
		timer := time.NewTimer(r.untilNext())
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-regular.C:
			r.check()
		case p := <-r.packets:
			if p.failed {
				r.Log.Debug("lost a socket for finding services")
				r.disconnect() // the next check opens others
			} else {
				r.receive(p)
			}
		case <-timer.C:
			r.ask()
		}
		timer.Stop()
	}
}

// running is the state of a browser. Only Run's goroutine uses it.
type running struct {
	*Browser
	questions        [2][]byte
	open, openShared func() (socket, error)
	now              func() time.Time

	asker    socket // to ask from; nil if there isn't one
	listener socket // on the shared port; nil if that isn't possible
	packets  chan packet
	readers  sync.WaitGroup
	networks []*network
	warned   bool // about something that's still wrong

	checked, checkedWall time.Time
}

type network struct {
	lan.Network
	next  time.Time // when to ask again
	asked int       // how often
}

type packet struct {
	data   []byte
	from   netip.AddrPort
	index  int
	failed bool // a socket has stopped working, and there's no packet
}

// check brings things in line with the networks there are now.
func (r *running) check() {
	now, wall := time.Now(), r.now()
	if wall.Round(0).Sub(r.checkedWall.Round(0))-now.Sub(r.checked) > sleptFor {
		for _, n := range slices.Clone(r.networks) {
			r.remove(n) // routers may have forgotten that we want to listen
		}
	}
	r.checked, r.checkedWall = now, wall

	if r.asker == nil && !r.connect() {
		return
	}
	current, err := r.Networks()
	if err != nil {
		r.warn("can't list the network interfaces", err)
		return
	}
	for _, n := range slices.Clone(r.networks) {
		if !slices.Contains(current, n.Network) {
			r.remove(n)
		}
	}
	for _, n := range current {
		if slices.ContainsFunc(r.networks, func(old *network) bool { return old.Network == n }) {
			continue
		}
		if r.listener != nil {
			if err := r.listener.Join(n); err != nil {
				r.Log.Debug("can't listen for announcements", "interface", n.Name, "error", err) // but asking still works
			}
		}
		r.warned = false
		// The delay keeps many computers from all asking at once, such as
		// after a power cut.
		r.networks = append(r.networks, &network{Network: n, next: now.Add(20*time.Millisecond + rand.N(100*time.Millisecond))})
	}
}

// warn logs a problem once, however long it lasts.
func (r *running) warn(what string, err error) {
	if !r.warned {
		r.Log.Warn(what+", so some may not be found; still trying", "service", r.Service, "error", err)
	}
	r.warned = true
}

func (r *running) connect() bool {
	asker, err := r.open()
	if err != nil {
		r.warn("can't look for devices", err)
		return false
	}
	if r.listener, err = r.openShared(); err != nil {
		r.listener = nil
		r.Log.Debug("can't share the port for announcements, so only asking for them", "error", err)
	}
	r.asker, r.packets = asker, make(chan packet)
	for _, s := range []socket{r.asker, r.listener} {
		if s != nil {
			packets := r.packets
			r.readers.Go(func() { read(s, packets) })
		}
	}
	return true
}

// read passes on what a socket receives until it fails or is closed.
func read(s socket, to chan<- packet) {
	buf := make([]byte, maxMessage)
	for {
		n, from, index, err := s.Read(buf)
		if err != nil {
			to <- packet{failed: true}
			return
		}
		to <- packet{data: slices.Clone(buf[:n]), from: from, index: index}
	}
}

func (r *running) disconnect() {
	if r.asker == nil {
		return
	}
	_ = r.asker.Close() // nothing more will be sent, so nothing can be lost
	if r.listener != nil {
		_ = r.listener.Close()
	}
	// The readers may be waiting to pass something on.
	packets := r.packets
	go func() {
		r.readers.Wait()
		close(packets)
	}()
	for range packets {
	}
	r.asker, r.listener, r.packets, r.networks = nil, nil, nil, nil
}

func (r *running) remove(n *network) {
	if r.listener != nil {
		r.listener.Leave(n.Network)
	}
	r.networks = slices.DeleteFunc(r.networks, func(other *network) bool { return other == n })
}

// untilNext returns how long it is until something has to be sent.
func (r *running) untilNext() time.Duration {
	next := time.Now().Add(searchInterval)
	for _, n := range r.networks {
		if n.next.Before(next) {
			next = n.next
		}
	}
	return time.Until(next)
}

func (r *running) ask() {
	now := time.Now()
	for _, n := range r.networks {
		if n.next.After(now) {
			continue
		}
		again := n.asked % 2
		if err := r.asker.Write(r.questions[again], n.Network, group); err != nil {
			r.Log.Debug("couldn't look for devices", "interface", n.Name, "error", err)
		}
		n.asked++
		n.next = now.Add([]time.Duration{repeatAfter, searchInterval}[again])
	}
}

func (r *running) receive(p packet) {
	// Answers come from the port that everyone shares, says RFC 6762.
	if p.from.Port() != port || !r.nearby(p) {
		return
	}
	found, err := parse(p.data, r.Service)
	if err != nil {
		return // most of what's heard is about something else
	}
	for _, i := range found {
		i.From = p.from.Addr()
		r.Found(i)
	}
}

// nearby reports whether a packet came from a network that we look on, and from
// an address that belongs there.
func (r *running) nearby(p packet) bool {
	return slices.ContainsFunc(r.networks, func(n *network) bool {
		if p.index != 0 && p.index != n.Index {
			return false
		}
		// An address from elsewhere is a trick to have us contact something.
		a := p.from.Addr()
		return n.Addr.Contains(a) || (p.index != 0 && lan.Private(a))
	})
}

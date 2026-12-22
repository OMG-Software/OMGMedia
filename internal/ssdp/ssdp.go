// Package ssdp lets devices on the local network find the server.
package ssdp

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
	// checkInterval is how often to look for changes to the network. Asking
	// is cheap, and works the same on every system.
	checkInterval = 5 * time.Second

	// After sleeping, the clock on the wall has moved further than the one
	// that timers use. A difference of this much means that's what happened.
	sleptFor = 10 * time.Second

	// Packets get lost, so announcements are sent twice.
	repeatAfter = 300 * time.Millisecond

	// maxPending limits the answers waiting to be sent, so that a flood of
	// searches can't use up memory.
	maxPending = 256
)

// Server announces a device and answers searches for it. It copes with the
// network changing, or not being there yet.
type Server struct {
	UUID  string
	Types []string // of the device and its services
	// Location returns the address of the device's description for devices
	// that can reach us at an address.
	Location func(netip.Addr) string
	Product  string // the operating system, UPnP version and product, with their versions
	// Networks returns where to announce the device. It's asked regularly.
	Networks func() ([]lan.Network, error)
	Log      *slog.Logger

	listen func() (socket, error) // nil for the real network
	wall   func() time.Time       // nil for the real clock
}

// Run announces the device until ctx is cancelled, then says that it's gone.
func (s *Server) Run(ctx context.Context) error {
	r := &running{Server: s, targets: targets(s.UUID, s.Types), open: listen, now: time.Now}
	if s.listen != nil {
		r.open = s.listen
	}
	if s.wall != nil {
		r.now = s.wall
	}
	defer r.stop()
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
		case p, ok := <-r.packets:
			if ok {
				r.receive(p)
			} else {
				r.lost()
			}
		case <-timer.C:
			r.send()
		}
		timer.Stop()
	}
}

// running is the state of a server. Only Run's goroutine uses it.
type running struct {
	*Server
	targets []target
	open    func() (socket, error)
	now     func() time.Time

	socket   socket // nil if there isn't one
	packets  chan packet
	reader   sync.WaitGroup
	networks []*network
	pending  []outgoing
	warned   bool // about something that's still wrong

	checked, checkedWall time.Time
}

type network struct {
	lan.Network
	announce time.Time // when to do so again
}

type packet struct {
	data  []byte
	from  netip.AddrPort
	index int
}

// outgoing is a message to send later.
type outgoing struct {
	due  time.Time
	via  *network
	to   netip.AddrPort
	data []byte
}

// check brings things in line with the networks there are now.
func (r *running) check() {
	now, wall := time.Now(), r.now()
	if wall.Round(0).Sub(r.checkedWall.Round(0))-now.Sub(r.checked) > sleptFor {
		r.Log.Debug("announcing again after sleeping")
		// Devices may have forgotten us, and routers which of them want
		// announcements. Start again.
		for _, n := range slices.Clone(r.networks) {
			r.remove(n)
		}
	}
	r.checked, r.checkedWall = now, wall

	if r.socket == nil && !r.connect() {
		return
	}
	current, err := r.Networks()
	if err != nil {
		r.warn("can't list the network interfaces", err)
		return
	}
	moved := map[int]bool{}
	for _, n := range slices.Clone(r.networks) {
		if !slices.Contains(current, n.Network) {
			r.Log.Info("no longer announced to devices", "interface", n.Name, "address", n.Addr.Addr())
			r.remove(n)
			moved[n.Index] = true
		}
	}
	for _, n := range current {
		if slices.ContainsFunc(r.networks, func(old *network) bool { return old.Network == n }) {
			continue
		}
		if err := r.socket.join(n); err != nil {
			r.warn("can't listen for devices on "+n.Name, err)
			continue
		}
		r.warned = false
		r.Log.Info("announced to devices", "interface", n.Name, "location", r.Location(n.Addr.Addr()))
		added := &network{Network: n}
		r.networks = append(r.networks, added)
		if moved[n.Index] {
			// Its address has changed. Some devices keep using the old one
			// unless they're told that it's gone.
			r.byebye(added)
		}
		r.alive(added)
	}
}

// warn logs a problem once, however long it lasts.
func (r *running) warn(what string, err error) {
	if !r.warned {
		r.Log.Warn(what+", so they may not find this server; still trying", "error", err)
	}
	r.warned = true
}

func (r *running) connect() bool {
	socket, err := r.open()
	if err != nil {
		r.warn("can't listen for devices searching", err)
		return false
	}
	r.socket, r.packets = socket, make(chan packet)
	packets := r.packets
	r.reader.Go(func() {
		defer close(packets)
		buf := make([]byte, maxMessage)
		for {
			n, from, index, err := socket.read(buf)
			if err != nil {
				return
			}
			packets <- packet{slices.Clone(buf[:n]), from, index}
		}
	})
	return true
}

// lost deals with the socket failing. The next check opens another.
func (r *running) lost() {
	r.Log.Debug("lost the socket for finding devices")
	r.disconnect()
	r.networks, r.pending = nil, nil
}

func (r *running) disconnect() {
	if r.socket == nil {
		return
	}
	_ = r.socket.close()  // nothing more will be sent, so nothing can be lost
	for range r.packets { // lets the reader finish
	}
	r.reader.Wait()
	r.socket, r.packets = nil, nil
}

// stop says goodbye, so that TVs don't go on listing a server that has gone.
func (r *running) stop() {
	for _, n := range r.networks {
		for range 2 {
			r.byebye(n)
		}
	}
	r.disconnect()
}

func (r *running) remove(n *network) {
	r.socket.leave(n.Network)
	r.networks = slices.DeleteFunc(r.networks, func(other *network) bool { return other == n })
	r.pending = slices.DeleteFunc(r.pending, func(o outgoing) bool { return o.via == n })
}

// alive announces everything there is on one network, and again well before
// devices forget.
func (r *running) alive(n *network) {
	// The delays keep many devices from all talking at once, such as after a
	// power cut.
	first := time.Now().Add(rand.N(100 * time.Millisecond))
	for _, due := range []time.Time{first, first.Add(repeatAfter)} {
		for _, t := range r.targets {
			r.pending = append(r.pending, outgoing{due, n, group, alive(t, r.Location(n.Addr.Addr()), r.Product)})
		}
	}
	n.announce = first.Add(maxAge/4 + rand.N(maxAge/4))
}

// byebye withdraws every announcement at once.
func (r *running) byebye(n *network) {
	for _, t := range r.targets {
		r.write(outgoing{via: n, to: group, data: byebye(t)})
	}
}

func (r *running) write(o outgoing) {
	if err := r.socket.write(o.data, o.via.Network, o.to); err != nil {
		r.Log.Debug("couldn't send to devices", "interface", o.via.Name, "error", err)
	}
}

// untilNext returns how long it is until something has to be sent.
func (r *running) untilNext() time.Duration {
	next := time.Now().Add(maxAge)
	for _, n := range r.networks {
		if n.announce.Before(next) {
			next = n.announce
		}
	}
	for _, o := range r.pending {
		if o.due.Before(next) {
			next = o.due
		}
	}
	return time.Until(next)
}

func (r *running) send() {
	now := time.Now()
	for _, n := range r.networks {
		if !n.announce.After(now) {
			r.alive(n)
		}
	}
	r.pending = slices.DeleteFunc(r.pending, func(o outgoing) bool {
		if o.due.After(now) {
			return false
		}
		r.write(o)
		return true
	})
}

// receive answers a search, if that's what a packet is.
func (r *running) receive(p packet) {
	i := slices.IndexFunc(r.networks, func(n *network) bool {
		if p.index == 0 {
			return n.Addr.Contains(p.from.Addr())
		}
		return n.Index == p.index
	})
	if i < 0 || p.from.Port() == 0 {
		return
	}
	n := r.networks[i]
	// An address from elsewhere is a trick to send our answers there.
	if a := p.from.Addr(); !n.Addr.Contains(a) && !lan.Private(a) {
		return
	}
	s, err := parseSearch(p.data)
	if err != nil {
		return // mostly other devices announcing themselves
	}
	for _, t := range r.targets {
		if s.target != "ssdp:all" && s.target != t.kind {
			continue
		}
		if len(r.pending) >= maxPending {
			return
		}
		var delay time.Duration
		if s.wait > 0 {
			delay = rand.N(s.wait)
		}
		r.pending = append(r.pending, outgoing{time.Now().Add(delay), n, p.from, found(t, r.Location(n.Addr.Addr()), r.Product, r.now())})
	}
}

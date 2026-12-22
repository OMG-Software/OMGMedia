// Package ssdp lets devices on the local network find the server, and the
// server find them.
package ssdp

import (
	"context"
	"errors"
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
	// maxPendingEach is the same for one address. It's enough for a few programs
	// on one computer that search at once.
	maxPendingEach = 32

	// searchInterval is how often to look for devices. They also announce
	// themselves, but some rarely do, and packets get lost.
	searchInterval = 2 * time.Minute
)

// Server announces a device and answers searches for it. It can also look for
// other devices. It copes with the network changing, or not being there yet.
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

	// Watch lists the types of device to look for, if any. Heard is told
	// whenever one is announced, which is often, or says goodbye. It must
	// return at once.
	Watch []string
	Heard func(Announcement)
	// AnswerPort is the UDP port to search from, which is where devices answer,
	// so a firewall has to let them in there. If it's taken, or 0, any will do.
	AnswerPort uint16

	listen, listenForAnswers func() (socket, error) // nil for the real network
	wall                     func() time.Time       // nil for the real clock
}

// Run announces the device until ctx is cancelled, then says that it's gone.
func (s *Server) Run(ctx context.Context) error {
	r := &running{Server: s, targets: targets(s.UUID, s.Types), open: listen, openForAnswers: func() (socket, error) { return listenForAnswers(s.AnswerPort) }, now: time.Now}
	if s.listen != nil {
		r.open, r.openForAnswers = s.listen, s.listenForAnswers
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
		case p := <-r.packets:
			switch {
			case p.failed:
				r.lost()
			case p.answer:
				r.hear(p)
			default:
				r.receive(p)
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
	now     func() time.Time

	open, openForAnswers func() (socket, error)

	socket   socket // nil if there isn't one
	searcher socket // to search from; nil unless watching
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
	search   time.Time // likewise; zero unless watching
}

type packet struct {
	data  []byte
	from  netip.AddrPort
	index int

	answer bool // it came to the socket that searches are sent from
	failed bool // the socket has stopped working, and there's no packet
}

// outgoing is a message to send later.
type outgoing struct {
	due  time.Time
	via  *network
	to   netip.AddrPort
	data []byte

	search  bool
	answers string // the type that a search was for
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
		if err := r.socket.Join(n); err != nil {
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
		if len(r.Watch) > 0 {
			r.search(added)
		}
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
	if len(r.Watch) > 0 {
		if r.searcher, err = r.openForAnswers(); err != nil {
			r.warn("can't search for devices", errors.Join(err, socket.Close()))
			return false
		}
	}
	r.socket, r.packets = socket, make(chan packet)
	r.reader.Go(func() { read(r.socket, false, r.packets) })
	if r.searcher != nil {
		r.reader.Go(func() { read(r.searcher, true, r.packets) })
	}
	return true
}

// read passes on what a socket receives until it fails or is closed.
func read(s socket, answers bool, to chan<- packet) {
	buf := make([]byte, maxMessage)
	for {
		n, from, index, err := s.Read(buf)
		if err != nil {
			to <- packet{failed: true}
			return
		}
		to <- packet{data: slices.Clone(buf[:n]), from: from, index: index, answer: answers}
	}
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
	_ = r.socket.Close() // nothing more will be sent, so nothing can be lost
	if r.searcher != nil {
		_ = r.searcher.Close()
	}
	// The readers may be waiting to pass something on.
	packets := r.packets
	go func() {
		r.reader.Wait()
		close(packets)
	}()
	for range packets {
	}
	r.socket, r.searcher, r.packets = nil, nil, nil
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
	r.socket.Leave(n.Network)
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
			r.pending = append(r.pending, outgoing{due: due, via: n, to: group, data: alive(t, r.Location(n.Addr.Addr()), r.Product)})
		}
	}
	n.announce = first.Add(maxAge/4 + rand.N(maxAge/4))
}

// search looks for the watched types on one network, and again later.
func (r *running) search(n *network) {
	first := time.Now().Add(rand.N(100 * time.Millisecond))
	for _, due := range []time.Time{first, first.Add(repeatAfter)} {
		for _, t := range r.Watch {
			r.pending = append(r.pending, outgoing{due: due, via: n, to: group, data: searchMessage(t), search: true})
		}
	}
	n.search = first.Add(searchInterval)
}

// byebye withdraws every announcement at once.
func (r *running) byebye(n *network) {
	for _, t := range r.targets {
		r.write(outgoing{via: n, to: group, data: byebye(t)})
	}
}

func (r *running) write(o outgoing) {
	from := r.socket
	if o.search {
		from = r.searcher
	}
	if err := from.Write(o.data, o.via.Network, o.to); err != nil {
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
		if !n.search.IsZero() && n.search.Before(next) {
			next = n.search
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
		if !n.search.IsZero() && !n.search.After(now) {
			r.search(n)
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

// networkOf returns the network that a packet came from, or nil if it isn't
// one we use or the sender's address is wrong for it.
func (r *running) networkOf(p packet) *network {
	i := slices.IndexFunc(r.networks, func(n *network) bool {
		if p.index == 0 {
			return n.Addr.Contains(p.from.Addr())
		}
		return n.Index == p.index
	})
	if i < 0 || p.from.Port() == 0 {
		return nil
	}
	// An address from elsewhere is a trick to have us send something there.
	if a := p.from.Addr(); !r.networks[i].Addr.Contains(a) && !lan.Private(a) {
		return nil
	}
	return r.networks[i]
}

// receive deals with a packet sent to everyone: a search, which it answers, or
// a device's news of itself.
func (r *running) receive(p packet) {
	n := r.networkOf(p)
	if n == nil {
		return
	}
	s, err := parseSearch(p.data)
	if err != nil {
		r.hear(p)
		return
	}
	for _, t := range r.targets {
		if s.target != "ssdp:all" && s.target != t.kind {
			continue
		}
		// Answers are longer than searches, and the sender's address may be
		// someone else's, who shouldn't be flooded with them. So one that's on
		// its way already isn't sent twice, and none goes at once.
		waiting, same := 0, false
		for _, o := range r.pending {
			if o.to.Addr() == p.from.Addr() {
				waiting++
				same = same || (o.to == p.from && o.answers == t.kind)
			}
		}
		if len(r.pending) >= maxPending || waiting >= maxPendingEach {
			return
		}
		if same {
			continue
		}
		delay := rand.N(max(s.wait, time.Second))
		r.pending = append(r.pending, outgoing{
			due: time.Now().Add(delay), via: n, to: p.from, answers: t.kind, data: found(t, r.Location(n.Addr.Addr()), r.Product, r.now()),
		})
	}
}

// hear passes on news of a device, if it's of a type being watched.
func (r *running) hear(p packet) {
	if len(r.Watch) == 0 || r.networkOf(p) == nil {
		return
	}
	a, err := parseAnnouncement(p.data)
	if err != nil {
		return
	}
	if slices.ContainsFunc(r.Watch, func(t string) bool { return unversioned(t) == unversioned(a.Type) }) {
		a.From = p.from.Addr()
		r.Heard(a)
	}
}

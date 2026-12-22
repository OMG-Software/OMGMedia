// Package testnet is a network in memory, for tests that use testing/synctest.
// A bubble's clock can't move on while a real connection is open.
package testnet

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"testing"
)

// Network connects machines, each with an address.
type Network struct {
	mu        sync.Mutex
	listeners map[netip.AddrPort]*listener
	unplugged map[netip.Addr]bool
	conns     map[*conn]bool
	port      uint16
	over      chan struct{}
}

// New returns a network with nothing on it, for one test.
func New(t testing.TB) *Network {
	n := &Network{
		listeners: map[netip.AddrPort]*listener{}, unplugged: map[netip.Addr]bool{}, conns: map[*conn]bool{},
		port: 40000, over: make(chan struct{}),
	}
	t.Cleanup(func() { close(n.over) }) // or a bubble would wait for connections that nobody wants
	return n
}

// Listen accepts connections to an address, such as 192.168.1.20:80.
func (n *Network) Listen(address string) net.Listener {
	l := &listener{n: n, at: netip.MustParseAddrPort(address), in: make(chan net.Conn), closed: make(chan struct{})}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.listeners[l.at] != nil {
		panic(address + " is in use")
	}
	n.listeners[l.at] = l
	return l
}

// Serve runs an HTTP server on an address until the test ends.
func (n *Network) Serve(t testing.TB, address string, h http.Handler) {
	// Closing a server doesn't wait for its handlers, but a bubble has to. One
	// may even start just after, from a request that had already arrived.
	var mu sync.Mutex
	var handling sync.WaitGroup
	over := false
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if over {
			mu.Unlock()
			return
		}
		handling.Add(1)
		mu.Unlock()
		defer handling.Done()
		h.ServeHTTP(w, r)
	})}
	l := n.Listen(address)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Serve(l) // until it's closed
	}()
	t.Cleanup(func() {
		s.Close()
		<-done
		mu.Lock()
		over = true
		mu.Unlock()
		handling.Wait()
	})
}

// Unplug takes a machine off the network, or puts it back. Connections to it
// break, and new ones are never answered.
func (n *Network) Unplug(machine string, unplugged bool) {
	a := netip.MustParseAddr(machine)
	n.mu.Lock()
	n.unplugged[a] = unplugged
	var broken []*conn
	for c := range n.conns {
		if unplugged && (c.local.Addr() == a || c.remote.Addr() == a) {
			broken = append(broken, c)
		}
	}
	n.mu.Unlock()
	for _, c := range broken {
		c.Close()
	}
}

// Dialer returns a function that connects from a machine.
func (n *Network) Dialer(from string) func(ctx context.Context, network, address string) (net.Conn, error) {
	machine := netip.MustParseAddr(from)
	return func(ctx context.Context, _, address string) (net.Conn, error) {
		to, err := netip.ParseAddrPort(address)
		if err != nil {
			return nil, err
		}
		n.mu.Lock()
		l, off := n.listeners[to], n.unplugged[to.Addr()] || n.unplugged[machine]
		n.port++
		me := netip.AddrPortFrom(machine, n.port)
		n.mu.Unlock()
		switch {
		case off:
			select {
			case <-ctx.Done():
			case <-n.over:
			}
			return nil, fmt.Errorf("dial %s: %w", address, syscall.EHOSTUNREACH)
		case l == nil:
			return nil, fmt.Errorf("dial %s: %w", address, syscall.ECONNREFUSED)
		}
		near, far := net.Pipe()
		ours, theirs := &conn{Conn: near, n: n, local: me, remote: to}, &conn{Conn: far, n: n, local: to, remote: me}
		n.mu.Lock()
		n.conns[ours], n.conns[theirs] = true, true
		n.mu.Unlock()
		select {
		case l.in <- theirs:
			return ours, nil
		case <-l.closed:
			err = syscall.ECONNREFUSED
		case <-ctx.Done():
			err = ctx.Err()
		}
		ours.Close()
		theirs.Close()
		return nil, err
	}
}

type listener struct {
	n      *Network
	at     netip.AddrPort
	in     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.in:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() {
		close(l.closed)
		l.n.mu.Lock()
		defer l.n.mu.Unlock()
		delete(l.n.listeners, l.at)
	})
	return nil
}

func (l *listener) Addr() net.Addr { return net.TCPAddrFromAddrPort(l.at) }

type conn struct {
	net.Conn
	n             *Network
	local, remote netip.AddrPort
}

func (c *conn) LocalAddr() net.Addr  { return net.TCPAddrFromAddrPort(c.local) }
func (c *conn) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.remote) }

func (c *conn) Close() error {
	c.n.mu.Lock()
	delete(c.n.conns, c)
	c.n.mu.Unlock()
	return c.Conn.Close()
}

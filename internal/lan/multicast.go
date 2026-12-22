package lan

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"

	"golang.org/x/net/ipv4"
)

// Multicast is a socket that sends to everyone on a network, and receives.
//
// It's one socket for every interface. With one for each, as the net package
// offers, Linux would give every packet to all of them.
type Multicast struct {
	c     *ipv4.PacketConn
	group netip.AddrPort

	// Windows can't be told with each packet which interface to use. Then it's
	// set before each, and mu is held until the packet is sent.
	oneByOne bool
	mu       sync.Mutex
}

// ListenMulticast opens a socket on an address and port. ttl is how many
// routers a packet to group may pass.
//
// If the address is that of a group, this listens on every address, and lets
// other programs here use the port as well.
func ListenMulticast(address string, group netip.AddrPort, ttl int) (*Multicast, error) {
	c, err := net.ListenPacket("udp4", address)
	if err != nil {
		return nil, err
	}
	return newMulticast(c, group, ttl)
}

func newMulticast(c net.PacketConn, group netip.AddrPort, ttl int) (*Multicast, error) {
	p := ipv4.NewPacketConn(c)
	err := errors.Join(p.SetMulticastTTL(ttl), p.SetMulticastLoopback(true)) // so programs here can find us too
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	// Not every system can do this. If not, the sender's address has to do.
	err = p.SetControlMessage(ipv4.FlagInterface, true)
	return &Multicast{c: p, group: group, oneByOne: err != nil}, nil
}

// Read waits for a packet and reports who sent it, and the index of the
// interface it came in by, or 0 if the system doesn't say.
func (m *Multicast) Read(buf []byte) (n int, from netip.AddrPort, index int, err error) {
	n, control, addr, err := m.c.ReadFrom(buf)
	if err != nil {
		return 0, netip.AddrPort{}, 0, err
	}
	from = addr.(*net.UDPAddr).AddrPort()
	if control != nil {
		index = control.IfIndex
	}
	return n, netip.AddrPortFrom(from.Addr().Unmap(), from.Port()), index, nil
}

// Write sends a packet by way of one network.
func (m *Multicast) Write(data []byte, via Network, to netip.AddrPort) error {
	if m.oneByOne {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.c.SetMulticastInterface(&net.Interface{Index: via.Index, Name: via.Name}); err != nil {
			return err
		}
	}
	control := &ipv4.ControlMessage{IfIndex: via.Index, Src: via.Addr.Addr().AsSlice()}
	_, err := m.c.WriteTo(data, control, net.UDPAddrFromAddrPort(to))
	return err
}

// Join starts to receive what's sent to the group on a network.
func (m *Multicast) Join(n Network) error {
	err := m.c.JoinGroup(&net.Interface{Index: n.Index, Name: n.Name}, net.UDPAddrFromAddrPort(m.group))
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil // already joined
	}
	return err
}

// Leave undoes Join.
func (m *Multicast) Leave(n Network) {
	// This fails if the interface has gone, which has the same effect.
	_ = m.c.LeaveGroup(&net.Interface{Index: n.Index, Name: n.Name}, net.UDPAddrFromAddrPort(m.group))
}

// Close closes the socket. Whoever is reading gets an error.
func (m *Multicast) Close() error { return m.c.Close() }

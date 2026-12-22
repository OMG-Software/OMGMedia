package ssdp

import (
	"errors"
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/net/ipv4"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

// multicastTTL is how many routers an announcement may pass. The UPnP
// specification gives the number.
const multicastTTL = 4

// socket sends and receives packets. Tests replace it.
type socket interface {
	// read waits for a packet and reports who sent it, and the index of the
	// interface it came in by, or 0 if the system doesn't say.
	read(buf []byte) (n int, from netip.AddrPort, index int, err error)
	write(data []byte, via lan.Network, to netip.AddrPort) error
	join(lan.Network) error
	leave(lan.Network)
	close() error
}

// udp is one socket for every interface. With one for each, as the net package
// offers, Linux would give every packet to all of them.
type udp struct{ *ipv4.PacketConn }

func listen() (socket, error) {
	// For a multicast address, this listens on every address and lets other
	// programs here use the port as well.
	return open(group.String())
}

// listenForAnswers returns a socket to search from. Devices answer to the
// address a search came from. Port 1900 wouldn't do for that, as each answer
// goes to only one of the programs that use it.
func listenForAnswers() (socket, error) { return open("0.0.0.0:0") }

func open(address string) (socket, error) {
	c, err := net.ListenPacket("udp4", address)
	if err != nil {
		return nil, err
	}
	p := ipv4.NewPacketConn(c)
	err = errors.Join(p.SetMulticastTTL(multicastTTL), p.SetMulticastLoopback(true)) // so programs here can find us too
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	// Not every system can do this. If not, the sender's address has to do.
	_ = p.SetControlMessage(ipv4.FlagInterface, true)
	return udp{p}, nil
}

func (u udp) read(buf []byte) (int, netip.AddrPort, int, error) {
	n, control, addr, err := u.ReadFrom(buf)
	if err != nil {
		return 0, netip.AddrPort{}, 0, err
	}
	from := addr.(*net.UDPAddr).AddrPort()
	index := 0
	if control != nil {
		index = control.IfIndex
	}
	return n, netip.AddrPortFrom(from.Addr().Unmap(), from.Port()), index, nil
}

func (u udp) write(data []byte, via lan.Network, to netip.AddrPort) error {
	control := &ipv4.ControlMessage{IfIndex: via.Index, Src: via.Addr.Addr().AsSlice()}
	_, err := u.WriteTo(data, control, net.UDPAddrFromAddrPort(to))
	return err
}

func (u udp) join(n lan.Network) error {
	err := u.JoinGroup(&net.Interface{Index: n.Index, Name: n.Name}, net.UDPAddrFromAddrPort(group))
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil // already joined
	}
	return err
}

func (u udp) leave(n lan.Network) {
	// This fails if the interface has gone, which has the same effect.
	_ = u.LeaveGroup(&net.Interface{Index: n.Index, Name: n.Name}, net.UDPAddrFromAddrPort(group))
}

func (u udp) close() error { return u.Close() }

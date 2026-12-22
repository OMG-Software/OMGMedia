// Package lan tells the local network from the rest of the internet.
package lan

import (
	"net"
	"net/netip"
	"slices"
)

// Network is one of this machine's IPv4 addresses and the network it's on.
// DLNA devices only use IPv4.
type Network struct {
	Index int          // of the interface
	Name  string       // of the interface
	Addr  netip.Prefix // our address and the size of the network, like 192.168.1.5/24

	flags net.Flags
}

// Networks returns every network this machine is connected to.
func Networks() ([]Network, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var all []Network
	for _, i := range interfaces {
		// Running means that the cable is in, or the Wi-Fi is connected.
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagRunning == 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue // it has just gone
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
				all = append(all, Network{i.Index, i.Name, p, i.Flags})
			}
		}
	}
	return all, nil
}

// Announceable returns the networks to announce a server on, with one address
// for each interface. names limits it to those interfaces, and addr to the one
// with that address; either may be empty. Loopback and tunnels, where there
// are no TVs, are only used if they're asked for.
func Announceable(names []string, addr netip.Addr) ([]Network, error) {
	all, err := Networks()
	return announceable(all, names, addr), err
}

func announceable(all []Network, names []string, addr netip.Addr) []Network {
	var found []Network
	for _, n := range all {
		named := slices.Contains(names, n.Name)
		if len(names) > 0 && !named {
			continue
		}
		chosen := addr.IsValid() && !addr.IsUnspecified()
		if chosen && n.Addr.Addr() != addr {
			continue
		}
		suitable := n.flags&net.FlagMulticast != 0 && n.flags&(net.FlagLoopback|net.FlagPointToPoint) == 0
		if !suitable && !named && !chosen {
			continue
		}
		if !slices.ContainsFunc(found, func(f Network) bool { return f.Index == n.Index }) {
			found = append(found, n)
		}
	}
	return found
}

// Private reports whether an address can only be reached from nearby: this
// machine, or a home or office network.
func Private(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

// IsLocal reports whether an address is on the local network. That also
// covers networks that give their machines public addresses.
func IsLocal(a netip.Addr) bool {
	a = a.Unmap()
	if Private(a) {
		return true
	}
	if !a.Is4() || a.IsUnspecified() || a.IsMulticast() {
		return false
	}
	networks, err := Networks()
	return err == nil && slices.ContainsFunc(networks, func(n Network) bool { return n.Addr.Contains(a) })
}

// AddrFor returns the address of ours that a device can reach us at: the one
// that anything we send it comes from. This sends nothing.
func AddrFor(device netip.Addr) (netip.Addr, error) {
	c, err := net.Dial("udp4", netip.AddrPortFrom(device.Unmap(), 9).String()) // any port will do
	if err != nil {
		return netip.Addr{}, err
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap(), nil
}

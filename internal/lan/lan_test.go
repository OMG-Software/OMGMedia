package lan

import (
	"net"
	"net/netip"
	"slices"
	"testing"
)

func TestIsLocal(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.9": true, "169.254.3.4": true, "::ffff:192.168.1.9": true,
		"fe80::1%eth0": true, "fd00::1": true, "::1": true,
		"8.8.8.8": false, "172.32.0.1": false, "::ffff:8.8.8.8": false, "2001:4860:4860::8888": false,
		"0.0.0.0": false, "239.255.255.250": false, "255.255.255.255": false,
	} {
		if got := IsLocal(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
	if IsLocal(netip.Addr{}) {
		t.Error("no address at all is local")
	}
}

func TestAnnounceable(t *testing.T) {
	const normal = net.FlagUp | net.FlagRunning | net.FlagBroadcast | net.FlagMulticast
	network := func(index int, name, addr string, flags net.Flags) Network {
		return Network{index, name, netip.MustParsePrefix(addr), flags}
	}
	all := []Network{
		network(1, "lo", "127.0.0.1/8", net.FlagUp|net.FlagRunning|net.FlagLoopback),
		network(2, "eth0", "192.168.1.5/24", normal),
		network(2, "eth0", "192.168.7.5/24", normal), // a second address
		network(3, "wlan0", "10.0.0.5/8", normal),
		network(4, "vpn0", "10.9.0.5/24", normal|net.FlagPointToPoint),
	}
	for _, tt := range []struct {
		names []string
		addr  string
		want  []string
	}{
		{nil, "", []string{"192.168.1.5/24", "10.0.0.5/8"}},
		{nil, "0.0.0.0", []string{"192.168.1.5/24", "10.0.0.5/8"}},
		{[]string{"wlan0", "none"}, "", []string{"10.0.0.5/8"}},
		{[]string{"vpn0", "lo"}, "", []string{"127.0.0.1/8", "10.9.0.5/24"}},
		{nil, "127.0.0.1", []string{"127.0.0.1/8"}}, // and nowhere else
		{nil, "192.168.7.5", []string{"192.168.7.5/24"}},
		{[]string{"wlan0"}, "192.168.7.5", nil},
	} {
		var addr netip.Addr
		if tt.addr != "" {
			addr = netip.MustParseAddr(tt.addr)
		}
		var got []string
		for _, n := range announceable(all, tt.names, addr) {
			got = append(got, n.Addr.String())
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%v %s: got %v, want %v", tt.names, tt.addr, got, tt.want)
		}
	}
}

func TestAddrFor(t *testing.T) {
	loopback := netip.MustParseAddr("127.0.0.1")
	for _, device := range []string{"127.0.0.1", "127.0.0.9", "::ffff:127.0.0.1"} {
		if got, err := AddrFor(netip.MustParseAddr(device)); err != nil || got != loopback {
			t.Errorf("%s reaches us at %s, %v", device, got, err)
		}
	}
	if _, err := AddrFor(netip.MustParseAddr("::1")); err == nil {
		t.Error("DLNA doesn't use IPv6")
	}
}

package ssdp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const uuid = "00112233-4455-6677-8899-aabbccddeeff"

var types = []string{"urn:schemas-upnp-org:device:MediaServer:1", "urn:schemas-upnp-org:service:ContentDirectory:1"}

func ethernet(index int, addr string) lan.Network {
	return lan.Network{Index: index, Name: fmt.Sprint("eth", index), Addr: netip.MustParsePrefix(addr)}
}

// sent is a packet that the server sent.
type sent struct {
	at   time.Duration // since the start
	via  netip.Addr
	to   netip.AddrPort
	text string
}

func (s sent) header(name string) string {
	for line := range strings.SplitSeq(s.text, "\r\n") {
		if v, ok := strings.CutPrefix(line, name+": "); ok {
			return v
		}
	}
	return ""
}

// air stands in for the network. It's also the socket.
type air struct {
	start time.Time
	in    chan packet

	mu       sync.Mutex
	networks []lan.Network
	joined   []lan.Network
	out      []sent
	opened   int
	openErr  error
	slept    time.Duration
	closed   chan struct{}
}

func (a *air) Read(buf []byte) (int, netip.AddrPort, int, error) {
	select {
	case p := <-a.in:
		return copy(buf, p.data), p.from, p.index, nil
	case <-a.closed:
		return 0, netip.AddrPort{}, 0, errors.New("closed")
	}
}

func (a *air) Write(data []byte, via lan.Network, to netip.AddrPort) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.out = append(a.out, sent{time.Since(a.start), via.Addr.Addr(), to, string(data)})
	return nil
}

func (a *air) Join(n lan.Network) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.joined = append(a.joined, n)
	return nil
}

func (a *air) Leave(lan.Network) {}
func (a *air) Close() error      { a.once(); return nil }
func (a *air) once() {
	select {
	case <-a.closed:
	default:
		close(a.closed)
	}
}

// take returns what has been sent since the last call.
func (a *air) take() []sent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.out
	a.out = nil
	return out
}

func (a *air) set(networks ...lan.Network) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.networks = networks
}

// run starts a server in a synctest bubble. Calling stop waits for it to end.
func run(t *testing.T, networks ...lan.Network) (a *air, stop func()) {
	t.Helper()
	a = &air{start: time.Now(), in: make(chan packet), networks: networks, closed: make(chan struct{})}
	s := &Server{
		UUID: uuid, Types: types, Product: "Test/1 UPnP/1.0 Test/1", Log: slog.New(slog.DiscardHandler),
		Location: func(addr netip.Addr) string { return "http://" + addr.String() + ":8200/device.xml" },
		Networks: func() ([]lan.Network, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			return slices.Clone(a.networks), nil
		},
		listen: func() (socket, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.openErr != nil {
				return nil, a.openErr
			}
			a.opened++
			a.closed = make(chan struct{})
			return a, nil
		},
		wall: func() time.Time {
			a.mu.Lock()
			defer a.mu.Unlock()
			return time.Now().Add(a.slept)
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	return a, func() {
		t.Helper()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestAnnouncements(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t, ethernet(2, "192.168.1.5/24"), ethernet(3, "10.0.0.5/8"))
		time.Sleep(time.Second)
		out := a.take()
		if len(out) != 2*2*4 { // networks, times, targets
			t.Errorf("sent %d announcements", len(out))
		}
		want := "NOTIFY * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nCACHE-CONTROL: max-age=1800\r\n" +
			"LOCATION: http://192.168.1.5:8200/device.xml\r\nNT: upnp:rootdevice\r\nNTS: ssdp:alive\r\n" +
			"SERVER: Test/1 UPnP/1.0 Test/1\r\nUSN: uuid:" + uuid + "::upnp:rootdevice\r\n\r\n"
		if !slices.ContainsFunc(out, func(s sent) bool { return s.text == want }) {
			t.Errorf("no message is\n%s", want)
		}
		targets := map[string]int{}
		for _, s := range out {
			if s.to != group {
				t.Errorf("sent to %s", s.to)
			}
			if want := "http://" + s.via.String() + ":8200/device.xml"; s.header("LOCATION") != want {
				t.Errorf("announced %s from %s", s.header("LOCATION"), s.via)
			}
			targets[s.header("NT")]++
		}
		for _, target := range append([]string{"upnp:rootdevice", "uuid:" + uuid}, types...) {
			if targets[target] != 4 {
				t.Errorf("announced %s %d times", target, targets[target])
			}
		}

		// Devices must never go more than half of the time without hearing.
		last := out[len(out)-1].at
		for range 5 {
			time.Sleep(maxAge / 2)
			again := a.take()
			if len(again) == 0 || again[0].at-last > maxAge/2+repeatAfter {
				t.Fatalf("too long after %s", last)
			}
			last = again[len(again)-1].at
		}

		stop()
		bye := a.take()
		if len(bye) != 2*2*4 {
			t.Errorf("said goodbye %d times", len(bye))
		}
		for _, s := range bye {
			if s.header("NTS") != "ssdp:byebye" || s.header("LOCATION") != "" {
				t.Errorf("not a goodbye: %s", s.text)
			}
		}
	})
}

func searchFor(target string, more ...string) []byte {
	headers := append([]string{"HOST", group.String(), "MAN", `"ssdp:discover"`, "MX", "3", "ST", target}, more...)
	return message("M-SEARCH * HTTP/1.1", headers...)
}

func TestSearches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t, ethernet(2, "192.168.1.5/24"), ethernet(3, "10.0.0.5/8"))
		defer stop()
		time.Sleep(time.Second)
		a.take()
		tv := netip.MustParseAddrPort("192.168.1.20:50000")
		for _, tt := range []struct {
			name  string
			data  []byte
			from  string
			index int
			want  int
		}{
			{"everything", searchFor("ssdp:all"), "", 2, 4},
			{"root", searchFor("upnp:rootdevice"), "", 2, 1},
			{"this device", searchFor("uuid:" + uuid), "", 2, 1},
			{"media servers", searchFor(types[0]), "", 2, 1},
			{"interface unknown", searchFor(types[1]), "", 0, 1},
			{"from another network", searchFor(types[1]), "10.3.2.1:1900", 3, 1},
			{"no blank line", []byte(strings.TrimSuffix(string(searchFor(types[0])), "\r\n\r\n")), "", 2, 1},
			{"another kind of device", searchFor("urn:schemas-upnp-org:device:MediaRenderer:1"), "", 2, 0},
			{"another device", searchFor("uuid:other"), "", 2, 0},
			{"from outside", searchFor("ssdp:all"), "8.8.8.8:53", 2, 0},
			{"port zero", searchFor("ssdp:all"), "192.168.1.20:0", 2, 0},
			{"interface not in use", searchFor("ssdp:all"), "", 9, 0},
			{"no MX", message("M-SEARCH * HTTP/1.1", "MAN", `"ssdp:discover"`, "ST", "ssdp:all"), "", 2, 0},
			{"no MAN", message("M-SEARCH * HTTP/1.1", "MX", "1", "ST", "ssdp:all"), "", 2, 0},
			{"our own announcement", alive(target{"x", "y"}, "l", "p"), "", 2, 0},
			{"rubbish", []byte("\x00\xff\r\n\r\n"), "", 2, 0},
			{"too long", searchFor("ssdp:all", "X", strings.Repeat("x", maxMessage)), "", 2, 0},
		} {
			from := tv
			if tt.from != "" {
				from = netip.MustParseAddrPort(tt.from)
			}
			start := time.Since(a.start)
			a.in <- packet{data: tt.data, from: from, index: tt.index}
			time.Sleep(4 * time.Second)
			out := a.take()
			if len(out) != tt.want {
				t.Errorf("%s: %d answers, want %d", tt.name, len(out), tt.want)
			}
			for _, s := range out {
				if s.to != from || s.at-start > 3*time.Second {
					t.Errorf("%s: answered %s after %s", tt.name, s.to, s.at-start)
				}
				if s.header("LOCATION") != "http://"+s.via.String()+":8200/device.xml" || !strings.HasPrefix(s.text, "HTTP/1.1 200 OK\r\n") ||
					!strings.Contains(s.text, "\r\nEXT: \r\n") || s.header("DATE") == "" || !strings.HasPrefix(s.header("USN"), "uuid:"+uuid) {
					t.Errorf("%s: bad answer %q", tt.name, s.text)
				}
				if asked := strings.Contains(string(tt.data), "ssdp:all"); !asked && !strings.Contains(string(tt.data), "ST: "+s.header("ST")) {
					t.Errorf("%s: answered as %s", tt.name, s.header("ST"))
				}
			}
		}
	})
}

func TestSearchDelaysAreLimited(t *testing.T) {
	for mx, want := range map[string]time.Duration{"0": 0, "2": 2 * time.Second, "86400": maxWait} {
		s, err := parseSearch(message("M-SEARCH * HTTP/1.1", "MAN", `"ssdp:discover"`, "MX", mx, "ST", "x"))
		if err != nil || s.wait != want {
			t.Errorf("MX %s: wait %s, %v", mx, s.wait, err)
		}
	}
}

func TestFloodOfSearches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t, ethernet(2, "192.168.1.5/24"))
		defer stop()
		time.Sleep(time.Second)
		a.take()
		for range 10 * maxPending {
			a.in <- packet{data: searchFor("ssdp:all"), from: netip.MustParseAddrPort("192.168.1.20:50000"), index: 2}
		}
		time.Sleep(4 * time.Second)
		if n := len(a.take()); n == 0 || n > maxPending {
			t.Errorf("sent %d answers", n)
		}
	})
}

// Whoever sends searches in someone else's name mustn't get us to flood them,
// or to forget the searches of others.
func TestFloodFromOneAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t, ethernet(2, "192.168.1.5/24"))
		defer stop()
		time.Sleep(time.Second)
		a.take()
		for i := range 10 * maxPending {
			for _, mx := range []string{"0", "5"} {
				a.in <- packet{data: bytes.Replace(searchFor("ssdp:all"), []byte("MX: 3"), []byte("MX: "+mx), 1), from: netip.AddrPortFrom(netip.MustParseAddr("192.168.1.66"), uint16(50000+i%2)), index: 2}
			}
		}
		a.in <- packet{data: searchFor("ssdp:all"), from: netip.MustParseAddrPort("192.168.1.20:50000"), index: 2}
		time.Sleep(6 * time.Second)
		sent := map[string]int{}
		for _, s := range a.take() {
			sent[s.to.Addr().String()]++
		}
		if all := sent["192.168.1.20"]; all == 0 || sent["192.168.1.66"] != 2*all {
			t.Errorf("sent %v", sent)
		}
	})
}

// kinds summarises messages by address and type.
func kinds(out []sent) string {
	var all []string
	for _, s := range out {
		k := s.via.String() + " " + s.header("NTS")
		if len(all) == 0 || all[len(all)-1] != k {
			all = append(all, k)
		}
	}
	return strings.Join(all, ", ")
}

func TestNetworkChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t) // nothing connected yet
		step := func(what, want string, networks ...lan.Network) {
			t.Helper()
			a.set(networks...)
			time.Sleep(checkInterval + time.Second)
			if got := kinds(a.take()); got != want {
				t.Errorf("%s: got %q, want %q", what, got, want)
			}
		}
		step("nothing", "")
		step("connected", "192.168.1.5 ssdp:alive", ethernet(2, "192.168.1.5/24"))
		step("no change", "", ethernet(2, "192.168.1.5/24"))
		step("new address", "192.168.1.77 ssdp:byebye, 192.168.1.77 ssdp:alive", ethernet(2, "192.168.1.77/24"))
		step("Wi-Fi too", "10.0.0.5 ssdp:alive", ethernet(2, "192.168.1.77/24"), ethernet(3, "10.0.0.5/8"))
		step("unplugged", "", ethernet(3, "10.0.0.5/8"))
		step("plugged in", "192.168.1.77 ssdp:alive", ethernet(2, "192.168.1.77/24"), ethernet(3, "10.0.0.5/8"))

		// Timers don't run while a computer sleeps, but the clock moves on.
		a.mu.Lock()
		a.slept, a.joined = time.Hour, nil
		a.mu.Unlock()
		time.Sleep(checkInterval + time.Second)
		if n := len(a.take()); n != 2*2*4 || len(a.joined) != 2 {
			t.Errorf("after sleeping, sent %d announcements and joined %v", n, a.joined)
		}
		stop()
	})
}

func TestSocketFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, stop := run(t, ethernet(2, "192.168.1.5/24"))
		time.Sleep(time.Second)
		a.take()
		a.mu.Lock()
		a.openErr = errors.New("port in use")
		a.mu.Unlock()
		a.once() // the socket breaks
		time.Sleep(time.Minute)
		if out := a.take(); len(out) != 0 {
			t.Errorf("sent %d messages with no socket", len(out))
		}
		a.mu.Lock()
		a.openErr = nil
		a.mu.Unlock()
		time.Sleep(checkInterval + time.Second)
		if got := kinds(a.take()); got != "192.168.1.5 ssdp:alive" || a.opened != 2 {
			t.Errorf("sent %q after opening %d sockets", got, a.opened)
		}
		stop()
	})
}

// TestRealSocket checks the system calls, without leaving this machine.
func TestRealSocket(t *testing.T) {
	networks, err := lan.Announceable(nil, netip.MustParseAddr("127.0.0.1"))
	if err != nil || len(networks) != 1 {
		t.Skipf("no loopback interface: %v", err)
	}
	lo := networks[0]
	s, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := listen() // another program on this machine
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := errors.Join(s.Join(lo), s.Join(lo), other.Join(lo)); err != nil {
		t.Skipf("no multicast on loopback here: %v", err)
	}
	want := fmt.Sprint("M-SEARCH ", t.Name(), time.Now().UnixNano())
	if err := other.Write([]byte(want), lo, group); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(5*time.Second, func() { s.Close() }) // rather than wait for ever
	buf := make([]byte, maxMessage)
	for {
		n, from, index, err := s.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if string(buf[:n]) != want {
			continue // something else on this machine
		}
		if from.Addr() != lo.Addr.Addr() || (index != 0 && index != lo.Index) {
			t.Errorf("came from %s by interface %d", from, index)
		}
		return
	}
}

func TestCapturedSearch(t *testing.T) {
	data, err := os.ReadFile("testdata/gupnp-search.txt")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := parseSearch(data); err != nil || s.target != types[0] || s.wait != 3*time.Second {
		t.Errorf("got %+v, %v", s, err)
	}
}

func FuzzParseSearch(f *testing.F) {
	f.Add(searchFor("ssdp:all"))
	f.Add([]byte("M-SEARCH * HTTP/1.1\r\nMX:\r\n"))
	f.Add([]byte("M-SEARCH * HTTP/9.9\r\nMAN: \"ssdp:discover\"\r\nMX: 99999999999999999999\r\n\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := parseSearch(data)
		if err == nil && (s.wait < 0 || s.wait > maxWait || strings.ContainsAny(s.target, "\r\n")) {
			t.Errorf("%q gave %+v", data, s)
		}
	})
}

func TestAnswerPort(t *testing.T) {
	free, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(free.LocalAddr().(*net.UDPAddr).Port)
	taken, err := listenForAnswers(port)
	if err != nil {
		t.Fatalf("with its port taken: %v", err)
	}
	taken.Close()
	free.Close()
	s, err := listenForAnswers(port)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if c, err := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", port)); err == nil {
		c.Close()
		t.Error("it uses another port, though its own is free")
	}
}

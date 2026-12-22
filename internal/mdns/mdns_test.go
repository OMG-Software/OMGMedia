package mdns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/mdns/fakeannouncer"
)

const service = "_googlecast._tcp"

var (
	tv   = netip.MustParseAddr("192.168.1.20")
	text = []string{"id=0011", "fn=Living room", "md=Chromecast"}
)

func answer(ttl uint32) []byte {
	return fakeannouncer.Answer(service, "Chromecast-0011", 8009, text, tv, 0, ttl)
}

func TestQuery(t *testing.T) {
	const name = "\x0b_googlecast\x04_tcp\x05local\x00"
	for unicast, class := range map[bool]string{false: "\x00\x01", true: "\x80\x01"} {
		got, err := query(service, unicast)
		if want := "\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00" + name + "\x00\x0c" + class; err != nil || string(got) != want {
			t.Errorf("asks %q, %v, want %q", got, err, want)
		}
	}
}

func TestParse(t *testing.T) {
	found := Instance{Name: "Chromecast-0011", Port: 8009, Text: map[string]string{"id": "0011", "fn": "Living room", "md": "Chromecast"}}
	name := dnsmessage.MustNewName
	pack := func(m dnsmessage.Message) []byte {
		t.Helper()
		data, err := m.Pack()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	ptr := func(owner, to string) dnsmessage.Resource {
		return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: name(owner), Class: dnsmessage.ClassINET, TTL: 9}, Body: &dnsmessage.PTRResource{PTR: name(to)}}
	}
	question, _ := query(service, true)
	loop := append([]byte("\x00\x00\x84\x00\x00\x00\x00\x01\x00\x00\x00\x00"), "\xc0\x0c\x00\x0c\x00\x01\x00\x00\x00\x09\x00\x02\xc0\x0c"...)
	var many []dnsmessage.Resource
	for i := range maxRecords + 1 {
		many = append(many, ptr("_googlecast._tcp.local.", fmt.Sprintf("a%d._googlecast._tcp.local.", i)))
	}
	odd := []string{"ID=x\x00y\x1b[1m\xff", "id=second", "=nothing", "flag", "fn=  Tom’s “TV”  "}
	for what, tt := range map[string]struct {
		data []byte
		want []Instance
		bad  bool
	}{
		"a Chromecast": {answer(120), []Instance{found}, false},
		"goodbye":      {answer(0), []Instance{{Name: "Chromecast-0011", Gone: true}}, false},
		"strange text": {fakeannouncer.Answer(service, "a.b", 1, odd, tv, 0, 1), []Instance{{Name: "a.b", Port: 1, Text: map[string]string{"id": "xy[1m", "flag": "", "fn": "Tom’s “TV”"}}}, false},
		"no port":      {fakeannouncer.Answer(service, "a", 0, text, tv, 0, 1), nil, false},
		"another service": {pack(dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Answers: []dnsmessage.Resource{
			ptr("_airplay._tcp.local.", "a._airplay._tcp.local."), ptr("_googlecast._tcp.local.", "a._airplay._tcp.local."), ptr("_googlecast._tcp.local.", "_googlecast._tcp.local."),
		}}), nil, false},
		"nothing else about it": {pack(dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Answers: []dnsmessage.Resource{ptr("_googlecast._tcp.local.", "a._googlecast._tcp.local.")}}), nil, false},
		"a question":            {question, nil, true},
		"an error":              {pack(dnsmessage.Message{Header: dnsmessage.Header{Response: true, RCode: dnsmessage.RCodeNameError}}), nil, true},
		"too much":              {pack(dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Answers: many}), nil, true},
		"a name in a loop":      {loop, nil, true},
		"nothing":               {nil, nil, true},
		"cut off":               {answer(120)[:80], nil, true},
	} {
		got, err := parse(tt.data, service)
		if (err != nil) != tt.bad || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, %v", what, got, err)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(answer(120))
	f.Add(answer(0))
	f.Add([]byte("\x00\x00\x84\x00\x00\x00\x00\x01\x00\x00\x00\x00\xc0\x0c\x00\x0c\x00\x01\x00\x00\x00\x09\x00\x02\xc0\x0c"))
	f.Fuzz(func(t *testing.T, data []byte) {
		all, err := parse(data, service)
		if err != nil && all != nil {
			t.Fatal("found something in a broken message")
		}
		for _, i := range all {
			if i.Name == "" || (!i.Gone && (i.Port == 0 || i.Text == nil)) || len(i.Text) > maxText {
				t.Fatalf("found %+v", i)
			}
		}
	})
}

// sent is a packet that the browser sent.
type sent struct {
	at      time.Duration // since the start
	via     string
	unicast bool // which kind of question it was
}

// air stands in for the network.
type air struct {
	start time.Time

	mu        sync.Mutex
	networks  []lan.Network
	out       []sent
	strange   []string // anything that isn't a question to everyone
	joined    []string
	noSharing bool
	sockets   []*pipe
	slept     time.Duration
	found     []Instance
}

// pipe is one socket.
type pipe struct {
	a      *air
	in     chan packet
	closed chan struct{}
	once   sync.Once
}

func (p *pipe) Read(buf []byte) (int, netip.AddrPort, int, error) {
	select {
	case m := <-p.in:
		return copy(buf, m.data), m.from, m.index, nil
	case <-p.closed:
		return 0, netip.AddrPort{}, 0, errors.New("closed")
	}
}

func (p *pipe) Write(data []byte, via lan.Network, to netip.AddrPort) error {
	p.a.mu.Lock()
	defer p.a.mu.Unlock()
	alone, _ := query(service, true)
	everyone, _ := query(service, false)
	if to != group || (string(data) != string(alone) && string(data) != string(everyone)) {
		p.a.strange = append(p.a.strange, fmt.Sprintf("%q to %s", data, to))
	}
	p.a.out = append(p.a.out, sent{time.Since(p.a.start).Truncate(100 * time.Millisecond), via.Name, string(data) == string(alone)})
	return nil
}

func (p *pipe) Join(n lan.Network) error {
	p.a.mu.Lock()
	defer p.a.mu.Unlock()
	p.a.joined = append(p.a.joined, n.Name)
	return nil
}
func (p *pipe) Leave(lan.Network) {}
func (p *pipe) Close() error      { p.once.Do(func() { close(p.closed) }); return nil }

func (a *air) open() (socket, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := &pipe{a: a, in: make(chan packet), closed: make(chan struct{})}
	a.sockets = append(a.sockets, p)
	return p, nil
}

func (a *air) take() []sent {
	synctest.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.out
	a.out = nil
	if a.strange != nil {
		panic(fmt.Sprint("sent ", a.strange))
	}
	return out
}

func (a *air) set(networks ...lan.Network) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.networks = networks
}

func (a *air) heard() []Instance {
	synctest.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	found := a.found
	a.found = nil
	return found
}

func ethernet(index int, addr string) lan.Network {
	return lan.Network{Index: index, Name: fmt.Sprint("eth", index), Addr: netip.MustParsePrefix(addr)}
}

// browse runs a browser in a synctest bubble until the test ends.
func browse(t *testing.T, a *air) {
	a.start = time.Now()
	b := &Browser{
		Service: service, Log: slog.New(slog.DiscardHandler),
		Networks: func() ([]lan.Network, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			return slices.Clone(a.networks), nil
		},
		Found: func(i Instance) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.found = append(a.found, i)
		},
		listen: a.open,
		listenShared: func() (socket, error) {
			if a.noSharing {
				return nil, errors.New("in use")
			}
			return a.open()
		},
		wall: func() time.Time {
			a.mu.Lock()
			defer a.mu.Unlock()
			return time.Now().Add(a.slept)
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestBrowsing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &air{networks: []lan.Network{ethernet(1, "192.168.1.5/24")}}
		browse(t, a)
		time.Sleep(time.Minute)
		out := a.take()
		if len(out) != 2 || !out[0].unicast || out[1].unicast || out[1].at-out[0].at < repeatAfter-100*time.Millisecond || out[0].via != "eth1" {
			t.Errorf("first asked %+v", out)
		}
		time.Sleep(time.Hour)
		if out = a.take(); len(out) != 60 {
			t.Errorf("asked %d times in an hour", len(out))
		}

		from := netip.AddrPortFrom(tv, port)
		want := []Instance{{Name: "Chromecast-0011", Port: 8009, Text: map[string]string{"id": "0011", "fn": "Living room", "md": "Chromecast"}, From: tv}}
		for _, tt := range []struct {
			what string
			p    packet
			want []Instance
		}{
			{"an answer", packet{data: answer(120), from: from, index: 1}, want},
			{"without an interface", packet{data: answer(120), from: from}, want},
			{"goodbye", packet{data: answer(0), from: from, index: 1}, []Instance{{Name: "Chromecast-0011", From: tv, Gone: true}}},
			{"another port", packet{data: answer(120), from: netip.AddrPortFrom(tv, 5354), index: 1}, nil},
			{"another interface", packet{data: answer(120), from: from, index: 2}, nil},
			{"an address on the internet", packet{data: answer(120), from: netip.MustParseAddrPort("203.0.113.5:5353"), index: 1}, nil},
			{"another network, without an interface", packet{data: answer(120), from: netip.MustParseAddrPort("192.168.2.5:5353")}, nil},
			{"rubbish", packet{data: []byte("rubbish"), from: from, index: 1}, nil},
		} {
			for i, s := range a.sockets {
				s.in <- tt.p
				if got := a.heard(); !reflect.DeepEqual(got, tt.want) {
					t.Errorf("%s, on socket %d: %+v", tt.what, i, got)
				}
			}
		}
	})
}

func TestChangingNetworks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &air{}
		browse(t, a)
		time.Sleep(time.Hour)
		if out := a.take(); len(out) != 0 {
			t.Errorf("asked %+v without a network", out)
		}
		via := func(what string, want ...string) {
			t.Helper()
			time.Sleep(10 * time.Second)
			var got []string
			for _, s := range a.take() {
				got = append(got, s.via)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s: asked on %v", what, got)
			}
		}
		one, two := ethernet(1, "192.168.1.5/24"), ethernet(2, "10.0.0.5/8")
		a.set(one)
		via("one", "eth1", "eth1")
		a.set(one, two)
		via("two", "eth2", "eth2")
		a.set(two)
		via("one gone", []string{}...)
		a.mu.Lock()
		a.slept = time.Hour
		a.mu.Unlock()
		via("after sleeping", "eth2", "eth2")
		a.sockets[0].Close()
		via("after a socket broke", "eth2", "eth2")
		if len(a.sockets) != 4 {
			t.Errorf("opened %d sockets", len(a.sockets))
		}
		if !slices.Equal(a.joined, []string{"eth1", "eth2", "eth2", "eth2"}) {
			t.Errorf("listened on %v", a.joined)
		}
	})
}

// TestWithoutSharing checks that it works where the shared port can't be had.
func TestWithoutSharing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &air{networks: []lan.Network{ethernet(1, "192.168.1.5/24")}, noSharing: true}
		browse(t, a)
		time.Sleep(time.Minute)
		if out := a.take(); len(out) != 2 || len(a.sockets) != 1 {
			t.Errorf("asked %+v", out)
		}
		a.sockets[0].in <- packet{data: answer(120), from: netip.AddrPortFrom(tv, port), index: 1}
		if got := a.heard(); len(got) != 1 {
			t.Errorf("found %+v", got)
		}
	})
}

// TestRealSockets finds a pretend device over the loopback interface, which
// nothing leaves.
func TestRealSockets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the pretend device only works on Linux")
	}
	loopback, err := fakeannouncer.Loopback()
	if err != nil {
		t.Skip(err)
	}
	log := slog.New(slog.DiscardHandler)
	id := fmt.Sprintf("%016x", time.Now().UnixNano()) // other tests may run at the same time
	device := &fakeannouncer.Announcer{Service: service, Instance: "Pretend-" + id, Text: []string{"id=" + id, "fn=Living room", "md=Chromecast"}, Port: 8010, Network: loopback, Log: log}
	found := make(chan Instance, 100)
	b := &Browser{Service: service, Log: log, Networks: func() ([]lan.Network, error) { return []lan.Network{loopback}, nil }, Found: func(i Instance) {
		if strings.HasSuffix(i.Name, id) {
			found <- i
		}
	}}
	start := func(run func(context.Context) error) (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- run(ctx) }()
		return sync.OnceFunc(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
	// The device is there first, so it's found by asking.
	goodbye := start(device.Run)
	defer goodbye()
	defer start(b.Run)()
	next := func(what string, gone bool) {
		t.Helper()
		limit := time.After(20 * time.Second)
		for {
			select {
			case i := <-found:
				if i.Gone != gone {
					continue
				}
				if i.From != loopback.Addr.Addr() || (!gone && (i.Port != 8010 || i.Text["fn"] != "Living room")) {
					t.Errorf("%s: %+v", what, i)
				}
				return
			case <-limit:
				t.Fatalf("no news: %s", what)
			}
		}
	}
	next("it's there", false)
	goodbye()
	next("it has gone", true)
}

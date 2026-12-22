package ssdp

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const renderers = "urn:schemas-upnp-org:device:MediaRenderer:1"

// runWatching starts a server that looks for renderers. heard returns what it
// was told since the last call.
func runWatching(t *testing.T, networks ...lan.Network) (group, answers *air, heard func() []Announcement, stop func()) {
	t.Helper()
	fake := func() *air { return &air{start: time.Now(), in: make(chan packet), closed: make(chan struct{})} }
	group, answers = fake(), fake()
	var all []Announcement
	reopen := func(a *air) func() (socket, error) {
		return func() (socket, error) {
			a.closed = make(chan struct{})
			a.opened++
			return a, nil
		}
	}
	s := &Server{
		UUID: uuid, Types: types, Log: slog.New(slog.DiscardHandler), Location: func(netip.Addr) string { return "http://x/" },
		Networks: func() ([]lan.Network, error) { return networks, nil },
		Watch:    []string{renderers}, Heard: func(a Announcement) { all = append(all, a) },
		listen: reopen(group), listenForAnswers: reopen(answers),
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	return group, answers, func() []Announcement {
			synctest.Wait()
			out := all
			all = nil
			return out
		}, func() {
			t.Helper()
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
}

func TestSearchingForDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, answers, _, stop := runWatching(t, ethernet(2, "192.168.1.5/24"), ethernet(3, "10.0.0.5/8"))
		time.Sleep(time.Second)
		want := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " + renderers + "\r\n\r\n"
		out := answers.take()
		if len(out) != 2*2 { // networks, times
			t.Errorf("searched %d times", len(out))
		}
		for _, s := range out {
			if s.text != want || s.to != group {
				t.Errorf("sent %q to %s", s.text, s.to)
			}
		}
		time.Sleep(searchInterval)
		if n := len(answers.take()); n != 2*2 {
			t.Errorf("then searched %d times", n)
		}

		// If either socket breaks, both are opened again.
		answers.once()
		time.Sleep(checkInterval + time.Second)
		if n := len(answers.take()); n != 2*2 || answers.opened != 2 {
			t.Errorf("searched %d times after opening %d sockets", n, answers.opened)
		}
		stop()
	})
}

func TestHearingDevices(t *testing.T) {
	notify := func(headers ...string) []byte { return message("NOTIFY * HTTP/1.1", headers...) }
	answer := func(headers ...string) []byte { return message("HTTP/1.1 200 OK", headers...) }
	const usn = "uuid:tv::" + renderers
	here := Announcement{Type: renderers, ID: "tv", Location: "http://192.168.1.20/d.xml", From: netip.MustParseAddr("192.168.1.20")}
	gone := Announcement{Type: renderers, ID: "tv", Gone: true, From: here.From}
	later := here
	later.Type = "urn:schemas-upnp-org:device:MediaRenderer:3"

	synctest.Test(t, func(t *testing.T) {
		group, answers, heard, stop := runWatching(t, ethernet(2, "192.168.1.5/24"))
		defer stop()
		time.Sleep(time.Second)
		for _, tt := range []struct {
			name  string
			to    *air
			data  []byte
			from  string
			index int
			want  []Announcement
		}{
			{"alive", group, notify("NT", renderers, "NTS", "ssdp:alive", "USN", usn, "LOCATION", here.Location), "", 2, []Announcement{here}},
			{"goodbye", group, notify("NT", renderers, "NTS", "ssdp:byebye", "USN", usn), "", 2, []Announcement{gone}},
			{"answer", answers, answer("ST", renderers, "USN", usn, "LOCATION", here.Location, "EXT", ""), "", 2, []Announcement{here}},
			{"lower case", answers, answer("st", renderers, "usn", usn, "location", here.Location), "", 0, []Announcement{here}},
			{"later version", group, notify("NT", later.Type, "NTS", "ssdp:alive", "USN", usn, "LOCATION", here.Location), "", 2, []Announcement{later}},
			{"no blank line", answers, []byte(strings.TrimSuffix(string(answer("ST", renderers, "USN", usn, "LOCATION", here.Location)), "\r\n\r\n")), "", 2, []Announcement{here}},
			{"another type", group, notify("NT", types[0], "NTS", "ssdp:alive", "USN", usn, "LOCATION", here.Location), "", 2, nil},
			{"update", group, notify("NT", renderers, "NTS", "ssdp:update", "USN", usn, "LOCATION", here.Location), "", 2, nil},
			{"no location", answers, answer("ST", renderers, "USN", usn), "", 2, nil},
			{"no USN", answers, answer("ST", renderers, "LOCATION", here.Location), "", 2, nil},
			{"no UUID", answers, answer("ST", renderers, "USN", "uuid:::"+renderers, "LOCATION", here.Location), "", 2, nil},
			{"long UUID", answers, answer("ST", renderers, "USN", "uuid:"+strings.Repeat("x", maxID+1), "LOCATION", here.Location), "", 2, nil},
			{"an error", answers, message("HTTP/1.1 500 Oops", "ST", renderers, "USN", usn, "LOCATION", here.Location), "", 2, nil},
			{"from outside", answers, answer("ST", renderers, "USN", usn, "LOCATION", here.Location), "8.8.8.8:1900", 2, nil},
			{"interface not in use", group, notify("NT", renderers, "NTS", "ssdp:alive", "USN", usn, "LOCATION", here.Location), "", 7, nil},
			{"a search", answers, searchFor(renderers), "", 2, nil},
			{"rubbish", answers, []byte("HTTP/1.1 200"), "", 2, nil},
			{"too long", answers, answer("ST", renderers, "USN", usn, "LOCATION", here.Location+strings.Repeat("x", maxMessage)), "", 2, nil},
		} {
			from := netip.MustParseAddrPort("192.168.1.20:1900")
			if tt.from != "" {
				from = netip.MustParseAddrPort(tt.from)
			}
			tt.to.in <- packet{data: tt.data, from: from, index: tt.index}
			if got := heard(); !slices.Equal(got, tt.want) {
				t.Errorf("%s: heard %+v", tt.name, got)
			}
		}
	})
}

// TestSearchOnThisMachine searches and answers through real sockets, without
// leaving this machine.
func TestSearchOnThisMachine(t *testing.T) {
	networks, err := lan.Announceable(nil, netip.MustParseAddr("127.0.0.1"))
	if err != nil || len(networks) != 1 {
		t.Skipf("no loopback interface: %v", err)
	}
	lo := func() ([]lan.Network, error) { return networks, nil }
	probe, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	err = probe.Join(networks[0])
	if err = errors.Join(err, probe.Close()); err != nil {
		t.Skipf("no multicast on loopback here: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	log := slog.New(slog.DiscardHandler)
	id := t.Name() + time.Now().Format(".150405.000000000")
	const location = "http://127.0.0.1:9/d.xml"
	device := &Server{UUID: id, Types: []string{renderers}, Location: func(netip.Addr) string { return location }, Networks: lo, Log: log}
	heard := make(chan Announcement, 100)
	watcher := &Server{
		UUID: "watcher", Types: types, Location: device.Location, Networks: lo, Log: log, Watch: []string{renderers},
		Heard: func(a Announcement) {
			select {
			case heard <- a:
			default:
			}
		},
	}
	done := make(chan error)
	deviceCtx, unplug := context.WithCancel(ctx)
	defer unplug()
	go func() { done <- device.Run(deviceCtx) }()
	go func() { done <- watcher.Run(ctx) }()
	for arrived := false; ; {
		select {
		case a := <-heard:
			if a.ID != id { // something else on this machine
				continue
			}
			if !a.Gone && (a.Location != location || a.From != netip.MustParseAddr("127.0.0.1")) {
				t.Errorf("heard %+v", a)
			}
			if !a.Gone && !arrived {
				arrived = true
				unplug()
			}
			if !a.Gone {
				continue
			}
		case <-ctx.Done():
			t.Error("not everything was heard")
		}
		break
	}
	cancel()
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func FuzzParseAnnouncement(f *testing.F) {
	f.Add(message("NOTIFY * HTTP/1.1", "NT", renderers, "NTS", "ssdp:alive", "USN", "uuid:x::"+renderers, "LOCATION", "http://192.168.1.2/"))
	f.Add(message("HTTP/1.1 200 OK", "ST", renderers, "USN", "uuid:x", "LOCATION", "http://192.168.1.2/"))
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := parseAnnouncement(data)
		if err == nil && (a.ID == "" || len(a.ID) > maxID || a.Gone != (a.Location == "")) {
			t.Errorf("%q gave %+v", data, a)
		}
	})
}

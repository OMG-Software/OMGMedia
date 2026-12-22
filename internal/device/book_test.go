package device

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// shelf is a Store that counts.
type shelf struct {
	mu     sync.Mutex
	all    map[string]store.Device
	writes int
	fail   error
}

func (s *shelf) Devices(context.Context) (all []store.Device, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.all {
		all = append(all, d)
	}
	return all, nil
}

func (s *shelf) SaveDevice(_ context.Context, d store.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.writes++
	s.all[d.ID] = d
	return nil
}

func (s *shelf) ForgetDevice(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	delete(s.all, id)
	return nil
}

func (s *shelf) count() (devices, writes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.all), s.writes
}

func open(t *testing.T, s Store, own map[string]string) *Book {
	t.Helper()
	b, err := OpenBook(t.Context(), s, LoadProfiles(folder(t, own), quiet), quiet)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func agent(name string) http.Header { return http.Header{"User-Agent": {name}} }

var (
	here = netip.MustParseAddr("192.168.1.20")
	info = renderer.Info{ID: "dlna:tv", Name: "TV", Maker: "Acme", Model: "Acme One", Kind: renderer.DLNA, Addr: here}
	acme = map[string]string{"acme.toml": "name = 'Acme'\n[[match]]\nmaker = 'acme'\nmodel = 'one'\n", "mine.toml": "name = 'Mine'"}
)

func TestWhichProfile(t *testing.T) {
	b := open(t, &shelf{all: map[string]store.Device{}}, acme)
	visit := func(name string, h http.Header, why Purpose, want string) {
		t.Helper()
		if got := b.Visit(here, h, why); got.Profile.ID != want {
			t.Errorf("%s: got %s, want %s", name, got.Profile.ID, want)
		}
	}
	const lg = "LGE_DLNA_SDK/1.5"
	visit("only looking", agent(lg), Looking, "lg")
	if len(b.List()) != 0 {
		t.Error("it's remembered for looking")
	}
	visit("asking", agent(lg), Asking, "lg")
	visit("its player", agent("Lavf/63"), Fetching, "lg")
	visit("its other player", agent("stagefright"), Fetching, "lg")
	visit("saying nothing", http.Header{}, Asking, "lg")
	visit("another program at that address", agent("VLC"), Asking, "default")
	visit("a program that only fetches", agent("Lavf/63"), Fetching, "ffmpeg")

	b.Found([]renderer.Info{info})
	if all := b.List(); len(all) != 1 || all[0].ID != info.ID || !all[0].Here || !all[0].Renderer || all[0].Model != "One" || all[0].Using.ID != "acme" {
		t.Errorf("it isn't one device: %+v", all)
	}
	visit("a renderer", agent("anything"), Asking, "acme")
	visit("a renderer that says more here", agent(lg), Asking, "lg")
	visit("a renderer fetching", agent("Lavf/63"), Fetching, "acme")
	if _, err := b.Change(t.Context(), info.ID, func(d *store.Device) { d.Profile = "mine" }); err != nil {
		t.Fatal(err)
	}
	for _, why := range []Purpose{Looking, Asking, Fetching} {
		visit("chosen", agent(lg), why, "mine")
	}
	if got := b.Renderer(info); got.Profile.ID != "mine" || got.Name != "TV" || got.Blocked {
		t.Errorf("as a renderer: %+v", got)
	}
	if _, err := b.Change(t.Context(), info.ID, func(d *store.Device) { d.Profile = "gone" }); err != nil {
		t.Fatal(err)
	}
	visit("one that's gone", agent("x"), Asking, "acme")
	if got := b.Renderer(renderer.Info{ID: "dlna:new", Name: "New", Maker: "Acme", Model: "Acme One", Addr: netip.MustParseAddr("192.168.1.9")}); got.Profile.ID != "acme" || got.Name != "New" {
		t.Errorf("a new renderer: %+v", got)
	}
}

func TestBlocking(t *testing.T) {
	s := &shelf{all: map[string]store.Device{}}
	b := open(t, s, nil)
	b.Visit(here, agent("x"), Asking)
	block := func(id string, blocked bool) {
		t.Helper()
		if _, err := b.Change(t.Context(), id, func(d *store.Device) { d.Blocked = blocked }); err != nil {
			t.Fatal(err)
		}
	}
	blocked := func(want bool) {
		t.Helper()
		for _, a := range []netip.Addr{here, netip.MustParseAddr("::ffff:192.168.1.20")} {
			if got := b.Visit(a, agent("y"), Fetching).Blocked; got != want {
				t.Errorf("%s: blocked is %t", a, got)
			}
		}
		if got := b.Renderer(info).Blocked; got != want {
			t.Errorf("as a renderer: blocked is %t", got)
		}
	}
	blocked(false)
	block("addr:192.168.1.20", true)
	blocked(true)
	// Finding out that it's a renderer doesn't let it in.
	b.Found([]renderer.Info{info})
	blocked(true)
	if len(b.List()) != 1 {
		t.Errorf("devices are %+v", b.List())
	}
	if b.Visit(netip.MustParseAddr("192.168.1.21"), agent("x"), Asking).Blocked {
		t.Error("another is blocked as well")
	}
	// It's still so after a restart, before the device has been found.
	b.write(t.Context())
	b = open(t, s, nil)
	blocked(true)
	// A renderer takes it along to its next address.
	moved := info
	moved.Addr = netip.MustParseAddr("192.168.1.77")
	b.Found([]renderer.Info{moved})
	if !b.Visit(moved.Addr, agent("x"), Asking).Blocked || b.Visit(here, agent("x"), Asking).Blocked {
		t.Error("it isn't blocked where it is now, or still is where it was")
	}
	// But one that comes to the address of another doesn't take over its choices.
	b.Found([]renderer.Info{info})
	block(info.ID, false)
	blocked(false)
}

func TestChanges(t *testing.T) {
	s := &shelf{all: map[string]store.Device{}}
	b := open(t, s, nil)
	b.Visit(here, agent("x"), Asking)
	const id = "addr:192.168.1.20"
	d, err := b.Change(t.Context(), id, func(d *store.Device) { d.Label = "Den" })
	if err != nil || d.Title != "Den" || s.all[id].Label != "Den" {
		t.Errorf("got %+v, %v, saved %+v", d, err, s.all[id])
	}
	if v := b.Visit(here, agent("x"), Asking); v.Name != "Den" {
		t.Errorf("it's called %s", v.Name)
	}
	s.fail = errors.New("full")
	if _, err := b.Change(t.Context(), id, func(d *store.Device) { d.Label = "Attic" }); err == nil {
		t.Error("no error")
	}
	if d, _ := b.Get(id); d.Title != "Den" {
		t.Errorf("it's called %s, though that wasn't saved", d.Title)
	}
	s.fail = nil
	if err := b.Forget(t.Context(), id); err != nil {
		t.Error(err)
	}
	for _, err := range []error{b.Forget(t.Context(), id), func() error { _, err := b.Get(id); return err }(), func() error { _, err := b.Change(t.Context(), id, func(*store.Device) {}); return err }()} {
		if !errors.Is(err, ErrUnknown) {
			t.Errorf("error %v", err)
		}
	}
	if d := b.Visit(here, agent("\x00evil\n"+strings.Repeat("é", 300)), Asking); d.Name != "A device at 192.168.1.20" {
		t.Errorf("it's called %s", d.Name)
	}
	if d, _ := b.Get(id); len(d.Agent) > maxText || len(d.Agent) < maxText-4 || !strings.HasPrefix(d.Agent, "evil") || strings.Contains(d.Agent, "\n") {
		t.Errorf("its agent is %q", d.Agent)
	}
}

// Anyone on the network can seem to be a great many devices.
func TestManyDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &shelf{all: map[string]store.Device{}}
		b := open(t, s, nil)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- b.Run(ctx) }()
		b.Visit(here, agent("mine"), Asking)
		if _, err := b.Change(t.Context(), "addr:192.168.1.20", func(d *store.Device) { d.Label = "Mine" }); err != nil {
			t.Fatal(err)
		}
		crowd := func(from int) {
			for i := range 1000 {
				n := from + i
				b.Visit(netip.AddrFrom4([4]byte{10, 0, byte(n >> 8), byte(n)}), agent(fmt.Sprint("x", n)), Asking)
			}
		}
		crowd(0)
		if n := len(b.List()); n != maxDevices {
			t.Errorf("%d devices", n)
		}
		time.Sleep(writeEvery + time.Second)
		if devices, writes := s.count(); devices != maxDevices || writes > maxDevices+5 {
			t.Errorf("%d devices and %d writes", devices, writes)
		}
		// Old ones make room, but not one that someone chose something for.
		time.Sleep(time.Hour)
		crowd(1000)
		time.Sleep(writeEvery + time.Second)
		if devices, _ := s.count(); devices != maxDevices || len(b.List()) != maxDevices {
			t.Errorf("%d devices are saved, and %d listed", devices, len(b.List()))
		}
		if _, err := b.Get("addr:192.168.1.20"); err != nil {
			t.Error("the one with a name is gone")
		}
		if b.Visit(netip.MustParseAddr("10.9.9.9"), agent("SEC_HHP_[TV]"), Asking).Profile.ID != "samsung" {
			t.Error("without room for it, a device has the wrong profile")
		}
		// Being here often isn't worth writing down each time.
		_, before := s.count()
		for range 600 {
			b.Visit(here, agent("mine"), Asking)
			time.Sleep(time.Second)
		}
		if _, after := s.count(); after-before > 3 {
			t.Errorf("%d writes in ten minutes", after-before)
		}
		b.Visit(here, agent("changed"), Asking)
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if s.all["addr:192.168.1.20"].Agent != "changed" {
			t.Error("the last change wasn't saved")
		}
	})
}

func TestWithTheRealStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := open(t, db, nil)
	b.Visit(here, agent("LGE_DLNA_SDK/1.5"), Asking)
	b.write(t.Context())
	b.Found([]renderer.Info{info})
	b.Found(nil)
	b.write(t.Context())
	b = open(t, db, nil)
	all := b.List()
	if len(all) != 1 || all[0].ID != info.ID || all[0].Here || all[0].Using.ID != "lg" || time.Since(all[0].Seen) > time.Minute {
		t.Errorf("got %+v", all)
	}
}

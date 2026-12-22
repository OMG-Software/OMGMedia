package device

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	// Anyone on the network can seem to be many devices, so there's a limit to
	// what's remembered, and to how often it's written.
	maxDevices = 200
	writeEvery = time.Minute
	seenEvery  = 10 * time.Minute // that a device was here is news again
	maxText    = 200              // bytes

	// staleAfter is how long an address says which renderer it is that's
	// fetching something, if that hasn't been found since we started.
	staleAfter = 24 * time.Hour

	addressID = "addr:" // and then the address, for a device that isn't a renderer
)

// ErrUnknown means that there's no such device.
var ErrUnknown = errors.New("that device isn't known")

// Store is where devices are remembered.
type Store interface {
	Devices(context.Context) ([]store.Device, error)
	SaveDevice(context.Context, store.Device) error
	ForgetDevice(ctx context.Context, id string) error
}

// Book knows every device that has been here, and what admins chose for it. It
// recognises one that fetches something by its address, as there's nothing
// better: the MAC address isn't always known, and phones change theirs. So a
// device that gets another address seems to be a new one, unless it's also a
// renderer, which has an ID.
type Book struct {
	Profiles *Profiles
	store    Store
	log      *slog.Logger

	saving sync.Mutex // held while writing, so that the newest is written last

	mu      sync.Mutex
	devices map[string]*entry
	removed map[string]bool // those that still have to be deleted from the store
}

type entry struct {
	store.Device
	here  bool // it's a renderer that has been found since we started
	dirty bool
	saved time.Time // the Seen that was last written
}

// OpenBook reads what's known about devices.
func OpenBook(ctx context.Context, s Store, p *Profiles, log *slog.Logger) (*Book, error) {
	all, err := s.Devices(ctx)
	if err != nil {
		return nil, err
	}
	b := &Book{Profiles: p, store: s, log: log, devices: map[string]*entry{}, removed: map[string]bool{}}
	for _, d := range all {
		b.devices[d.ID] = &entry{Device: d, saved: d.Seen}
	}
	return b, nil
}

// Run writes down which devices were here, now and then, until ctx is
// cancelled.
func (b *Book) Run(ctx context.Context) error {
	ticker := time.NewTicker(writeEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			b.write(last)
			return nil
		case <-ticker.C:
			b.write(ctx)
		}
	}
}

func (b *Book) write(ctx context.Context) {
	b.saving.Lock()
	defer b.saving.Unlock()
	b.mu.Lock()
	now := time.Now()
	var changed []store.Device
	for _, e := range b.devices {
		if e.here {
			b.seen(e, now)
		}
		if e.dirty {
			changed = append(changed, e.Device)
			e.dirty, e.saved = false, e.Seen
		}
	}
	removed := b.removed
	b.removed = map[string]bool{}
	b.mu.Unlock()
	for id := range removed {
		if err := b.store.ForgetDevice(ctx, id); err != nil {
			b.log.Error("can't forget a device", "error", err)
			return
		}
	}
	for _, d := range changed {
		if err := b.store.SaveDevice(ctx, d); err != nil {
			b.log.Error("can't remember a device", "error", err)
			return
		}
	}
}

// Visitor is a device that's asking for something.
type Visitor struct {
	Profile *Profile
	Blocked bool
	Name    string // for people
}

// Purpose is why a device sends a request.
type Purpose int

const (
	Looking  Purpose = iota // at who we are, as everything on a network may do
	Asking                  // what there is
	Fetching                // a file
)

// Visit returns how to treat a device that sent a request with these headers,
// and remembers that it was here, unless it's only looking.
func (b *Book) Visit(from netip.Addr, h http.Header, why Purpose) Visitor {
	from = plain(from)
	agent, byHeaders := clean(h.Get("User-Agent")), b.Profiles.ForHeaders(h)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blocked(from) {
		return Visitor{Profile: b.Profiles.Default(), Blocked: true}
	}
	now := time.Now()
	e := b.at(from, now)
	if e == nil && why != Looking {
		e = b.add(store.Device{ID: addressID + from.String(), Address: from.String()}, now)
	}
	if e == nil {
		return Visitor{Profile: or(byHeaders, b.Profiles.Default()), Name: "A device at " + from.String()}
	}
	v := Visitor{Name: e.name(), Profile: b.Profiles.chosen(e.Profile)}
	// What fetches a film is often another part of a device than what asked
	// for it, and says less about it, or something else. It has to get what
	// the other was told. But another program on the same computer may ask, so
	// what one said doesn't count for the next, unless that says nothing.
	switch {
	case v.Profile != nil:
	case why == Fetching:
		v.Profile = or(b.described(e), or(b.Profiles.ForHeaders(agentHeader(e.Agent)), byHeaders))
	case agent == "":
		v.Profile = or(byHeaders, or(b.described(e), b.Profiles.ForHeaders(agentHeader(e.Agent))))
	default:
		v.Profile = or(byHeaders, b.described(e))
	}
	v.Profile = or(v.Profile, b.Profiles.Default())
	if why != Looking {
		if agent != "" && agent != e.Agent && (why == Asking || e.Agent == "") {
			e.Agent, e.dirty = agent, true
		}
		b.seen(e, now)
	}
	return v
}

func or(a, b *Profile) *Profile {
	if a != nil {
		return a
	}
	return b
}

func plain(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

func agentHeader(agent string) http.Header { return http.Header{"User-Agent": {agent}} }

// chosen returns the profile that an admin chose, or nil if there isn't one, or
// not any more.
func (p *Profiles) chosen(id string) *Profile {
	if id == "" {
		return nil
	}
	return p.Get(id)
}

// found returns the profile that suits what we know of a device.
func (b *Book) found(e *entry) *Profile {
	if p := b.Profiles.chosen(e.Profile); p != nil {
		return p
	}
	return or(b.described(e), or(b.Profiles.ForHeaders(agentHeader(e.Agent)), b.Profiles.Default()))
}

// described returns the profile for what a renderer says about itself, or nil.
func (b *Book) described(e *entry) *Profile {
	if !e.renderer() {
		return nil
	}
	return b.Profiles.ForDescription(Description{Name: e.Name, Maker: e.Maker, Model: e.Model})
}

func (e *entry) renderer() bool { return !strings.HasPrefix(e.ID, addressID) }

func (e *entry) name() string {
	switch {
	case e.Label != "":
		return e.Label
	case e.Name != "":
		return e.Name
	}
	if e.Address == "" {
		return "Unknown device" // from before we kept more than its ID
	}
	return "A device at " + e.Address
}

// at returns the device with an address, or nil. Call it with mu held.
func (b *Book) at(a netip.Addr, now time.Time) *entry {
	address := a.String()
	var best *entry
	for _, e := range b.devices {
		if e.Address != address || (e.renderer() && !e.here && now.Sub(e.Seen) > staleAfter) {
			continue
		}
		better := best == nil || (e.here && !best.here) || (e.here == best.here && (e.renderer() && !best.renderer() ||
			(e.renderer() == best.renderer() && (e.Seen.After(best.Seen) || (e.Seen.Equal(best.Seen) && e.ID < best.ID)))))
		if better {
			best = e
		}
	}
	return best
}

// blocked reports whether a device with this address is blocked. Call it with
// mu held.
func (b *Book) blocked(a netip.Addr) bool {
	address := a.String()
	for _, e := range b.devices {
		if e.Blocked && e.Address == address {
			return true
		}
	}
	return false
}

// add remembers a device, in place of the one that hasn't been here for the
// longest if there are too many. It returns nil if there's no room. Call it with
// mu held.
func (b *Book) add(d store.Device, now time.Time) *entry {
	if len(b.devices) >= maxDevices {
		var oldest *entry
		for _, e := range b.devices {
			if !e.here && !chosen(e.Device) && !e.Seen.After(now.Add(-writeEvery)) && (oldest == nil || e.Seen.Before(oldest.Seen)) {
				oldest = e
			}
		}
		if oldest == nil {
			return nil
		}
		b.remove(oldest.ID)
	}
	delete(b.removed, d.ID)
	e := &entry{Device: d, dirty: true}
	e.Seen = now
	b.devices[d.ID] = e
	return e
}

// remove forgets a device. Call it with mu held.
func (b *Book) remove(id string) {
	delete(b.devices, id)
	b.removed[id] = true
}

// chosen reports whether anyone has made a choice about a device.
func chosen(d store.Device) bool {
	return d.Label != "" || d.Profile != "" || d.Blocked || d.Quality != "" || d.DrawSubtitles
}

func (b *Book) seen(e *entry, now time.Time) {
	e.Seen = now
	if now.Sub(e.saved) >= seenEvery {
		e.dirty = true
	}
}

// Found takes note of the renderers that are there now.
func (b *Book) Found(all []renderer.Info) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for id, e := range b.devices {
		if e.here && !slices.ContainsFunc(all, func(i renderer.Info) bool { return i.ID == id }) {
			b.seen(e, now)
			e.here = false
		}
	}
	for _, i := range all {
		b.met(i, now)
	}
}

func (b *Book) met(i renderer.Info, now time.Time) {
	address := plain(i.Addr).String()
	e := b.devices[i.ID]
	moved := e != nil && e.Address != "" && e.Address != address
	if e == nil {
		if e = b.add(store.Device{ID: i.ID}, now); e == nil {
			return
		}
	}
	e.here = true
	b.seen(e, now)
	was := e.Device
	e.Name, e.Maker, e.Address = clean(i.Name), clean(i.Maker), address
	e.Model = clean(strings.TrimSpace(strings.TrimPrefix(i.Model, i.Maker)))
	// If it was only known by its address until now, it's this one after all.
	// But one that has moved may have got an address that was another's.
	if other := b.devices[addressID+address]; other != nil && !moved {
		if e.Agent == "" {
			e.Agent = other.Agent
		}
		if e.Label == "" {
			e.Label = other.Label
		}
		if e.Profile == "" {
			e.Profile = other.Profile
		}
		e.Blocked = e.Blocked || other.Blocked
		b.remove(other.ID)
	}
	if e.Device != was {
		e.dirty = true
	}
}

// Renderer is what we know of a renderer.
type Renderer struct {
	store.Device
	Profile *Profile
	// Blocked is also set if it's at the address of another device that's
	// blocked.
	Blocked bool
	Name    string // for people
}

// Renderer returns how to treat a renderer.
func (b *Book) Renderer(i renderer.Info) Renderer {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.devices[i.ID]
	if e == nil { // there was no room, or it's very new
		e = &entry{Device: store.Device{ID: i.ID, Name: i.Name, Maker: i.Maker, Model: i.Model}}
	}
	name := e.Label
	if name == "" {
		name = cmp.Or(e.Name, i.Name)
	}
	return Renderer{Device: e.Device, Profile: b.found(e), Blocked: e.Blocked || b.blocked(plain(i.Addr)), Name: name}
}

// Known is a device as an admin sees it.
type Known struct {
	store.Device
	Renderer bool     // it can be told to play things
	Here     bool     // and it's there now
	Using    *Profile // the profile that it gets
	Title    string   // what to call it
}

func (b *Book) known(e *entry) Known {
	k := Known{Device: e.Device, Renderer: e.renderer(), Here: e.here, Using: b.found(e), Title: e.name()}
	if e.here {
		k.Seen = time.Now()
	}
	return k
}

// List returns every device by name, but renderers first.
func (b *Book) List() []Known {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := []Known{}
	for _, e := range b.devices {
		all = append(all, b.known(e))
	}
	slices.SortFunc(all, func(x, y Known) int {
		if x.Renderer != y.Renderer {
			if x.Renderer {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(x.Title)+"\x00"+x.ID, strings.ToLower(y.Title)+"\x00"+y.ID)
	})
	return all
}

// Get returns one device.
func (b *Book) Get(id string) (Known, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.devices[id]
	if e == nil {
		return Known{}, ErrUnknown
	}
	return b.known(e), nil
}

// Change changes what's chosen for a device, and saves it at once.
func (b *Book) Change(ctx context.Context, id string, change func(*store.Device)) (Known, error) {
	b.saving.Lock()
	defer b.saving.Unlock()
	b.mu.Lock()
	e := b.devices[id]
	if e == nil {
		b.mu.Unlock()
		return Known{}, ErrUnknown
	}
	d := e.Device
	b.mu.Unlock()
	change(&d)
	if err := b.store.SaveDevice(ctx, d); err != nil {
		return Known{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if e = b.devices[id]; e == nil {
		return Known{}, ErrUnknown
	}
	// Only the choices, as it may have been here in the meantime.
	e.Label, e.Profile, e.Blocked, e.Quality, e.DrawSubtitles = d.Label, d.Profile, d.Blocked, d.Quality, d.DrawSubtitles
	return b.known(e), nil
}

// Forget removes a device, with all that was chosen for it. It comes back when
// it's here again.
func (b *Book) Forget(ctx context.Context, id string) error {
	b.saving.Lock()
	defer b.saving.Unlock()
	if err := b.store.ForgetDevice(ctx, id); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.devices[id] == nil {
		return ErrUnknown
	}
	delete(b.devices, id)
	return nil
}

// clean makes something that a device says fit to be kept and shown.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	s = strings.TrimSpace(s)
	for len(s) > maxText {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

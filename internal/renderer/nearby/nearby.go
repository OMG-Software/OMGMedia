// Package nearby keeps a list up to date with the devices that announce
// themselves by multicast DNS, whatever they speak.
//
// Anyone on the network can announce anything. So a device is only listed once
// it has answered at the address that the announcement came from, and nobody
// takes the place of one that still answers.
package nearby

import (
	"context"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

const (
	// UnheardFor is how long a device can be silent before it's asked directly.
	// As for package dlna, one that's there answers whenever it's looked for.
	UnheardFor    = 3 * time.Minute
	CheckInterval = 15 * time.Second
	CheckTimeout  = 10 * time.Second
	AgainAfter    = 10 * time.Second // at the soonest, for one device
	ForgetAfter   = 10 * time.Minute // if it was never of any use

	maxDevices = 64
	// maxEach is how many can be at one address. A Chromecast announces the
	// groups that it leads as well.
	maxEach   = 16
	MaxChecks = 4 // at once
	maxName   = 100
)

// Device is what one says about itself, and where. It can be compared.
type Device struct {
	Info renderer.Info
	At   netip.AddrPort
	// Key is what it can be recognised by when it's connected to, or "".
	Key string
}

// samePlace reports whether two are at one address, with the same key.
func (d Device) samePlace(other Device) bool { return d.At == other.At && d.Key == other.Key }

// Finder finds one kind of device.
type Finder struct {
	Registry *renderer.Registry
	Log      *slog.Logger
	// Describe reads an announcement. It returns false if that's of no use.
	Describe func(mdns.Instance) (Device, bool)
	// Check finds out whether a device is where it says.
	Check func(context.Context, Device) error
	// New returns what controls a device.
	New func(Device) renderer.Renderer

	news chan mdns.Instance
}

// New returns a finder that lists devices in a registry. The caller fills in
// the rest.
func New(registry *renderer.Registry, log *slog.Logger) *Finder {
	return &Finder{Registry: registry, Log: log, news: make(chan mdns.Instance, maxDevices)}
}

// Heard takes news of a device. It returns at once.
func (f *Finder) Heard(i mdns.Instance) {
	select {
	case f.news <- i:
	default: // too much at once; it'll be heard of again
	}
}

type candidate struct {
	Device
	instance string // what it's called when it says goodbye
	heard    time.Time
	tried    time.Time // when it was last checked
	checking bool
	renderer renderer.Renderer // nil if it can't be used
}

type checked struct {
	Device
	err error
}

// Plain makes a name that a device gives fit to show.
func Plain(text string) string {
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, "")))
	if r := []rune(text); len(r) > maxName {
		return string(r[:maxName])
	}
	return text
}

// Run finds devices until ctx is cancelled.
func (f *Finder) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	known := map[string]*candidate{}
	results := make(chan checked)
	checks := 0

	// look tries each place that a device may be, and settles for the first.
	look := func(d *candidate, places ...Device) {
		if d.checking || checks >= MaxChecks || time.Since(d.tried) < AgainAfter {
			return
		}
		d.checking, d.tried = true, time.Now()
		checks++
		wg.Go(func() {
			var result checked
			for _, place := range places {
				limited, cancel := context.WithTimeout(ctx, CheckTimeout)
				result = checked{place, f.Check(limited, place)}
				cancel()
				if result.err == nil {
					break
				}
			}
			select {
			case results <- result:
			case <-ctx.Done():
			}
		})
	}
	ticker := time.NewTicker(CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case i := <-f.news:
			if i.Gone {
				for id, d := range known {
					if d.instance == i.Name && d.At.Addr() == i.From {
						f.drop(d, "it said goodbye")
						delete(known, id)
					}
				}
				continue
			}
			here, ok := f.Describe(i)
			if !ok {
				continue
			}
			d := known[here.Info.ID]
			if d == nil {
				if !makeRoom(known, here.At.Addr()) {
					continue
				}
				d = &candidate{Device: here}
				known[here.Info.ID] = d
			}
			d.heard = time.Now()
			switch {
			case d.renderer == nil:
				d.instance = i.Name
				look(d, here)
			case d.samePlace(here):
				if d.instance = i.Name; d.Device != here {
					look(d, here) // it has another name now, if it's really there
				}
			default:
				// It has moved or started again, or it's on two networks, or
				// it's an impostor. Only the first is a reason to change.
				look(d, d.Device, here)
			}
		case r := <-results:
			checks--
			if d := known[r.Info.ID]; d != nil {
				d.checking = false
				f.found(d, r)
			}
		case <-ticker.C:
			for id, d := range known {
				switch silent := time.Since(d.heard); {
				case d.renderer != nil && silent > UnheardFor:
					look(d, d.Device, d.Device) // twice, in case it's busy
				case d.renderer == nil && silent > ForgetAfter:
					delete(known, id)
				}
			}
		}
	}
}

// makeRoom reports whether there's room for a device at an address. If there
// are too many, it forgets the one that has gone longest without an answer, as
// made-up devices would otherwise keep real ones out.
func makeRoom(known map[string]*candidate, at netip.Addr) bool {
	there := 0
	oldest := ""
	for id, d := range known {
		if d.At.Addr() == at {
			there++
		}
		if d.renderer == nil && !d.checking && (oldest == "" || d.heard.Before(known[oldest].heard)) {
			oldest = id
		}
	}
	switch {
	case there >= maxEach:
		return false
	case len(known) < maxDevices:
		return true
	case oldest == "":
		return false
	}
	delete(known, oldest)
	return true
}

// found deals with the result of checking a device.
func (f *Finder) found(d *candidate, r checked) {
	if r.err != nil {
		f.Log.Debug("can't reach a device", "address", r.At, "error", r.err)
		f.drop(d, "it can't be reached")
		return
	}
	d.heard = time.Now()
	if d.renderer != nil && d.Device == r.Device {
		return // it's as it was
	}
	if d.renderer == nil {
		f.Log.Info("found a device to play on", "device", r.Info.Name, "model", r.Info.Model, "address", r.Info.Addr)
	}
	d.Device = r.Device
	d.renderer = f.New(r.Device)
	f.Registry.Add(d.renderer)
}

func (f *Finder) drop(d *candidate, why string) {
	if d.renderer == nil {
		return
	}
	f.Log.Info("a device to play on has gone", "device", d.Info.Name, "reason", why)
	f.Registry.Remove(d.renderer)
	d.renderer = nil
}

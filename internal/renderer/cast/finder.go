package cast

import (
	"context"
	"net/netip"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
)

// Service is what to look for.
const Service = "_googlecast._tcp"

const (
	// These are as for package dlna: a device that's there answers whenever
	// it's looked for, so silence for longer means asking it directly.
	unheardFor    = 3 * time.Minute
	checkInterval = 15 * time.Second
	checkTimeout  = 10 * time.Second
	againAfter    = 10 * time.Second // at the soonest, for one device
	forgetAfter   = 10 * time.Minute // if it was never of any use

	// Anyone on the network can make up devices.
	maxDevices = 64
	maxChecks  = 4 // at once
	maxName    = 100
)

// The bits of what a device says that it can do.
const (
	hasScreen = 1 << 0
	isGroup   = 1 << 5
)

var idPattern = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)

// Finder keeps a registry up to date with the devices on the network.
type Finder struct {
	Config
	registry *renderer.Registry
	news     chan mdns.Instance
}

// NewFinder returns a finder that lists devices in a registry.
func NewFinder(c Config, registry *renderer.Registry) *Finder {
	return &Finder{Config: c, registry: registry, news: make(chan mdns.Instance, maxDevices)}
}

// Heard takes news of a device. It returns at once.
func (f *Finder) Heard(i mdns.Instance) {
	select {
	case f.news <- i:
	default: // too much at once; it'll be heard of again
	}
}

type candidate struct {
	id       string
	instance string // what it's called when it says goodbye
	at       netip.AddrPort
	info     renderer.Info
	heard    time.Time
	tried    time.Time // when it was last checked
	checking bool
	renderer *Renderer // nil if it can't be used
}

type checked struct {
	id   string
	at   netip.AddrPort // where it was found
	info renderer.Info
	err  error
}

// describe reads what a device says about itself.
func describe(i mdns.Instance) (id string, info renderer.Info, ok bool) {
	id = i.Text["id"]
	if !idPattern.MatchString(id) {
		return "", renderer.Info{}, false
	}
	info = renderer.Info{
		ID: string(renderer.Cast) + ":" + id, Kind: renderer.Cast, Addr: i.From,
		Name: cut(i.Text["fn"]), Model: cut(i.Text["md"]),
	}
	if info.Name == "" {
		info.Name = "Unnamed device"
	}
	if can, err := strconv.ParseUint(i.Text["ca"], 10, 64); err == nil {
		info.SoundOnly = can&hasScreen == 0 || can&isGroup != 0
	}
	return id, info, true
}

func cut(text string) string {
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
	look := func(d *candidate, places ...checked) {
		if d.checking || checks >= maxChecks || time.Since(d.tried) < againAfter {
			return
		}
		d.checking, d.tried = true, time.Now()
		checks++
		wg.Go(func() {
			var result checked
			for _, result = range places {
				limited, cancel := context.WithTimeout(ctx, checkTimeout)
				result.err = check(limited, f.Dial, result.at)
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
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case i := <-f.news:
			if i.Gone {
				for id, d := range known {
					if d.instance == i.Name && d.at.Addr() == i.From {
						f.drop(d, "it said goodbye")
						delete(known, id)
					}
				}
				continue
			}
			id, info, ok := describe(i)
			if !ok {
				continue
			}
			here := checked{id: id, at: netip.AddrPortFrom(i.From, i.Port), info: info}
			d := known[id]
			if d == nil {
				if len(known) >= maxDevices {
					continue
				}
				d = &candidate{id: id, at: here.at, info: info}
				known[id] = d
			}
			d.heard = time.Now()
			switch {
			case d.renderer == nil:
				d.instance = i.Name
				look(d, here)
			case d.at == here.at:
				if d.instance = i.Name; d.info != info {
					f.found(d, here) // it has another name now
				}
			default:
				// It has moved, or it's on two networks, or it's an
				// impostor. Only the first is a reason to change.
				look(d, checked{id: id, at: d.at, info: d.info}, here)
			}
		case r := <-results:
			checks--
			if d := known[r.id]; d != nil {
				d.checking = false
				f.found(d, r)
			}
		case <-ticker.C:
			for id, d := range known {
				switch silent := time.Since(d.heard); {
				case d.renderer != nil && silent > unheardFor:
					here := checked{id: id, at: d.at, info: d.info}
					look(d, here, here) // twice, in case it's busy
				case d.renderer == nil && silent > forgetAfter:
					delete(known, id)
				}
			}
		}
	}
}

// found deals with the result of checking a device.
func (f *Finder) found(d *candidate, r checked) {
	if r.err != nil {
		f.Log.Debug("can't reach a device", "address", r.at, "error", r.err)
		f.drop(d, "it can't be reached")
		return
	}
	d.heard = time.Now()
	if d.renderer != nil && d.at == r.at && d.renderer.info == r.info {
		return // it's as it was
	}
	if d.renderer == nil {
		f.Log.Info("found a device to play on", "device", r.info.Name, "model", r.info.Model, "address", r.info.Addr)
	}
	d.at, d.info = r.at, r.info
	d.renderer = newRenderer(f.Config, r.info, r.at)
	f.registry.Add(d.renderer)
}

func (f *Finder) drop(d *candidate, why string) {
	if d.renderer == nil {
		return
	}
	f.Log.Info("a device to play on has gone", "device", d.renderer.info.Name, "reason", why)
	f.registry.Remove(d.renderer)
	d.renderer = nil
}

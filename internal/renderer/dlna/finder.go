package dlna

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// Type is what to search for.
const Type = "urn:schemas-upnp-org:device:MediaRenderer:1"

const (
	// A device that's there answers every search, so silence for longer than
	// one means asking it directly. One that's switched off at the wall never
	// says goodbye.
	unheardFor    = 3 * time.Minute
	checkInterval = 15 * time.Second
	checkTimeout  = 10 * time.Second
	againAfter    = 10 * time.Second // at the soonest, for one device
	forgetAfter   = 10 * time.Minute // if it was never of any use

	// Anyone on the network can make up devices.
	maxDevices = 64
	maxEach    = 16 // at one address
	maxChecks  = 4  // at once
)

// Finder keeps a registry up to date with the renderers on the network.
type Finder struct {
	Config
	registry *renderer.Registry
	news     chan ssdp.Announcement
}

// NewFinder returns a finder that lists devices in a registry.
func NewFinder(c Config, registry *renderer.Registry) *Finder {
	return &Finder{Config: c, registry: registry, news: make(chan ssdp.Announcement, maxDevices)}
}

// Heard takes news of a device. It returns at once.
func (f *Finder) Heard(a ssdp.Announcement) {
	select {
	case f.news <- a:
	default: // too much at once; it'll be announced again
	}
}

// place is where a device's description is.
type place struct {
	location string
	from     netip.Addr
}

type candidate struct {
	id       string
	place    place
	heard    time.Time
	tried    time.Time // when it was last checked
	checking bool
	renderer *Renderer // nil if it can't be used
}

type checked struct {
	id          string
	place       place // where it was found
	description upnp.Description
	err         error
}

// Run finds devices until ctx is cancelled.
func (f *Finder) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	known := map[string]*candidate{}
	results := make(chan checked)
	checks := 0

	// check looks for a device in each place, and settles for the first.
	check := func(d *candidate, places ...place) {
		if d.checking || checks >= maxChecks || time.Since(d.tried) < againAfter {
			return
		}
		d.checking, d.tried = true, time.Now()
		checks++
		wg.Go(func() {
			result := checked{id: d.id}
			for _, p := range places {
				limited, cancel := context.WithTimeout(ctx, checkTimeout)
				result.place = p
				result.description, result.err = f.Client.Describe(limited, p.location, d.id, p.from)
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
		case a := <-f.news:
			d := known[a.ID]
			if a.Gone {
				if d != nil && d.place.from == a.From {
					f.drop(d, "it said goodbye")
					delete(known, a.ID)
				}
				continue
			}
			p := place{a.Location, a.From}
			if d == nil {
				if !makeRoom(known, a.From) {
					continue
				}
				d = &candidate{id: a.ID, place: p}
				known[a.ID] = d
			}
			d.heard = time.Now()
			switch {
			case d.renderer == nil:
				check(d, p)
			case d.place != p:
				// It has moved, or it's on two networks, or it's an
				// impostor. Only the first is a reason to change.
				check(d, d.place, p)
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
					check(d, d.place, d.place) // twice, in case it's busy
				case d.renderer == nil && silent > forgetAfter:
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
		if d.place.from == at {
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
		f.Log.Debug("can't read a device's description", "address", r.place.from, "error", r.err)
		f.drop(d, "it can't be reached")
		return
	}
	d.heard = time.Now()
	info := renderer.Info{
		ID: string(renderer.DLNA) + ":" + r.id, Kind: renderer.DLNA, Addr: r.place.from,
		Name: r.description.Name, Maker: r.description.Manufacturer, Model: strings.TrimSpace(r.description.Manufacturer + " " + r.description.Model),
	}
	if info.Name == "" {
		info.Name = "Unnamed device"
	}
	if d.renderer != nil && d.place == r.place && d.renderer.info == info {
		return // it's as it was
	}
	d.place = r.place
	if r.description.Service(transportType) == nil {
		f.Log.Debug("a device can't be told to play anything", "device", info.Name)
		f.drop(d, "it no longer can")
		return
	}
	if d.renderer == nil {
		f.Log.Info("found a device to play on", "device", info.Name, "model", info.Model, "address", info.Addr)
	}
	d.renderer = newRenderer(f.Config, info, r.description)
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

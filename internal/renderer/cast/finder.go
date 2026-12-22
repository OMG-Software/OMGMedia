package cast

import (
	"context"
	"net/netip"
	"regexp"
	"strconv"

	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/nearby"
)

// Service is what to look for.
const Service = "_googlecast._tcp"

// The bits of what a device says that it can do.
const (
	hasScreen = 1 << 0
	isGroup   = 1 << 5
)

var idPattern = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)

// NewFinder returns a finder that lists devices in a registry.
func NewFinder(c Config, registry *renderer.Registry) *nearby.Finder {
	f := nearby.New(registry, c.Log)
	f.Describe = describe
	f.Check = func(ctx context.Context, d nearby.Device) error { return check(ctx, c.Dial, d.At) }
	f.New = func(d nearby.Device) renderer.Renderer { return newRenderer(c, d.Info, d.At) }
	return f
}

// describe reads what a device says about itself.
func describe(i mdns.Instance) (nearby.Device, bool) {
	id := i.Text["id"]
	if !idPattern.MatchString(id) {
		return nearby.Device{}, false
	}
	info := renderer.Info{
		ID: string(renderer.Cast) + ":" + id, Kind: renderer.Cast, Addr: i.From,
		Name: nearby.Plain(i.Text["fn"]), Model: nearby.Plain(i.Text["md"]),
	}
	if info.Name == "" {
		info.Name = "Unnamed device"
	}
	if can, err := strconv.ParseUint(i.Text["ca"], 10, 64); err == nil {
		info.SoundOnly = can&hasScreen == 0 || can&isGroup != 0
	}
	return nearby.Device{Info: info, At: netip.AddrPortFrom(i.From, i.Port)}, true
}

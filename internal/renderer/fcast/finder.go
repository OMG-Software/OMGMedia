package fcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/fcast"
	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/nearby"
)

// Service is what to look for.
const Service = "_fcast._tcp"

// NewFinder returns a finder that lists devices in a registry.
func NewFinder(c Config, registry *renderer.Registry) *nearby.Finder {
	f := nearby.New(registry, c.Log)
	f.Describe = about
	f.Check = func(ctx context.Context, d nearby.Device) error {
		conn, err := fcast.Dial(ctx, c.Dial, d.At, fcast.Key(d.Key), func(any) {})
		if err == nil {
			conn.Close()
		}
		return err
	}
	f.New = func(d nearby.Device) renderer.Renderer { return newRenderer(c, d) }
	return f
}

// about reads what a receiver says about itself.
//
// Nothing in that stays the same for good but its name, not even its key, which
// it makes anew each time it starts. So that's what its ID is made from, and a
// receiver with another name is another device.
func about(i mdns.Instance) (nearby.Device, bool) {
	sum := sha256.Sum256([]byte(i.Name))
	info := renderer.Info{ID: string(renderer.FCast) + ":" + hex.EncodeToString(sum[:16]), Kind: renderer.FCast, Addr: i.From, Model: "FCast receiver"}
	if info.Name = nearby.Plain(strings.TrimPrefix(i.Name, "FCast-")); info.Name == "" {
		info.Name = "Unnamed device"
	}
	if app := nearby.Plain(i.Text["appname"]); strings.ContainsFunc(app, isLetter) {
		info.Model = app
	}
	d := nearby.Device{Info: info, At: netip.AddrPortFrom(i.From, i.Port)}
	// Those of version 4 announce it, and their key with it. Without that they
	// can't be used, as it's not for us to choose a weaker way.
	if v, err := strconv.Atoi(i.Text["v"]); err == nil && v >= 4 {
		key, ok := fcast.ReadKey(i.Text["fp"])
		if !ok {
			return nearby.Device{}, false
		}
		d.Key = string(key)
	}
	return d, true
}

func isLetter(r rune) bool { return r|0x20 >= 'a' && r|0x20 <= 'z' }

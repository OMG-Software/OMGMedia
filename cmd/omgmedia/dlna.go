package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"

	"golang.org/x/net/netutil"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/config"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// maxConnections is far more than a home full of devices needs. Anyone on the
// network can connect, so there has to be a limit.
const maxConnections = 256

// dlna is the part of the server that devices use. It's nil if that's turned
// off.
type dlna struct {
	listener net.Listener
	server   *mediaserver.Server
	finder   *ssdp.Server
	log      *slog.Logger
}

func listenDLNA(ctx context.Context, cfg config.Config, db *store.Store, pictures *artwork.Cache, log *slog.Logger) (*dlna, error) {
	if !cfg.DLNA.Enabled {
		return nil, nil
	}
	uuid, err := db.DeviceUUID(ctx)
	if err != nil {
		return nil, err
	}
	// Devices only use IPv4.
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", cfg.DLNA.Listen)
	if err != nil {
		return nil, fmt.Errorf("dlna.listen: %w (another media server may be using it; choose another port, or set dlna.enabled to false)", err)
	}
	d := &dlna{listener: netutil.LimitListener(listener, maxConnections), log: log}
	d.server = mediaserver.New(mediaserver.Config{Library: db.Shared(), Artwork: pictures, UUID: uuid, Name: deviceName(cfg.DLNA.Name), Log: log})
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	d.finder = &ssdp.Server{
		UUID: uuid, Types: d.server.Types(), Product: upnp.Product, Log: log,
		Location: func(a netip.Addr) string {
			return "http://" + netip.AddrPortFrom(a, address.Port()).String() + upnp.DescriptionPath
		},
		// If it only listens on one address, that's the only one to announce.
		Networks: func() ([]lan.Network, error) { return lan.Announceable(cfg.DLNA.Interfaces, address.Addr().Unmap()) },
	}
	return d, nil
}

// deviceName returns the name to show on devices, which includes the host's
// unless another was chosen, so that two servers can be told apart.
func deviceName(chosen string) string {
	if chosen != "" {
		return chosen
	}
	host, err := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	if err != nil || host == "" || host == "localhost" {
		return "OMGMedia"
	}
	name := []rune("OMGMedia (" + host)
	return string(name[:min(len(name), 62)]) + ")" // devices may cut off or refuse longer ones
}

func (d *dlna) String() string {
	if d == nil {
		return "off"
	}
	return d.listener.Addr().String()
}

func (d *dlna) close() {
	if d != nil {
		d.listener.Close()
	}
}

func (d *dlna) tasks() []lifecycle.Task {
	if d == nil {
		return nil
	}
	return []lifecycle.Task{
		{Name: "dlna", Run: func(ctx context.Context) error {
			return httpserver.Run(ctx, httpserver.Config{Listener: d.listener, Handler: d.server.Handler(), Log: d.log})
		}},
		{Name: "dlna events", Run: d.server.Run},
		{Name: "discovery", Run: d.finder.Run},
	}
}

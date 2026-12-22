package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/netutil"

	"github.com/OMG-Software/OMGMedia/internal/api"
	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/config"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	controller "github.com/OMG-Software/OMGMedia/internal/renderer/dlna"
	"github.com/OMG-Software/OMGMedia/internal/session"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// maxConnections is far more than a home full of devices needs. Anyone on the
// network can connect, so there has to be a limit.
const maxConnections = 256

// dlna is the part of the server that deals with devices. It's nil if that's
// turned off. Then nothing can be played on them either: they fetch what they
// play from the same listener, and are found by the same means.
type dlna struct {
	listener  net.Listener
	server    *mediaserver.Server
	discovery *ssdp.Server

	renderers renderer.Registry
	finder    *controller.Finder
	casts     *session.Manager
	log       *slog.Logger
}

func listenDLNA(ctx context.Context, cfg config.Config, db *store.Store, pictures *artwork.Cache, converter *transcode.Manager, texts *subtitle.Cache, uses *stream.Uses, log *slog.Logger) (*dlna, error) {
	if !cfg.DLNA.Enabled {
		return nil, nil
	}
	uuid, err := db.DeviceUUID(ctx)
	if err != nil {
		return nil, err
	}
	key, err := db.SigningKey(ctx)
	if err != nil {
		return nil, err
	}
	// Devices only use IPv4.
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", cfg.DLNA.Listen)
	if err != nil {
		return nil, fmt.Errorf("dlna.listen: %w (another media server may be using it; choose another port, or set dlna.enabled to false)", err)
	}
	d := &dlna{listener: netutil.LimitListener(listener, maxConnections), log: log}
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	here := func(device netip.Addr) (netip.AddrPort, error) {
		if a := address.Addr().Unmap(); !a.IsUnspecified() {
			return netip.AddrPortFrom(a, address.Port()), nil
		}
		a, err := lan.AddrFor(device)
		return netip.AddrPortFrom(a, address.Port()), err
	}
	client := upnp.NewHTTPClient(nil)
	events := &gena.Subscriber{HTTP: client, Log: log}
	d.finder = controller.NewFinder(controller.Config{Client: &upnp.Client{HTTP: client}, Events: events, Here: here, Log: log}, &d.renderers)
	d.casts = &session.Manager{
		Store: db, Renderers: &d.renderers, Signer: auth.NewSigner(key), Log: log,
		Outputs: converter.Outputs(false), Release: converter.Release,
		Convert: func(ctx context.Context, q transcode.Request) (time.Duration, error) {
			job, err := converter.Open(ctx, q)
			if err != nil {
				return 0, err
			}
			return job.Start, nil
		},
		CantDraw: converter.CantDraw,
		ReadSubtitles: func(ctx context.Context, f subtitle.Film, track media.Subtitle) error {
			_, err := texts.All(ctx, f, track)
			return err
		},
		Address: func(device netip.Addr, token string) (string, error) {
			at, err := here(device)
			return "http://" + at.String() + mediaserver.CastPath + token + "/", err
		},
	}
	d.server = mediaserver.New(mediaserver.Config{
		Library: db.Shared(), Artwork: pictures, ChosenPicture: db.Picture, Uses: uses, UUID: uuid, Name: deviceName(cfg.DLNA.Name), Log: log,
		Convert: converter, Subtitles: texts, Cast: d.casts.File, Notify: events,
	})
	d.discovery = &ssdp.Server{
		UUID: uuid, Types: d.server.Types(), Product: upnp.Product, Log: log,
		Watch: []string{controller.Type}, Heard: d.finder.Heard,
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

// connect lets browsers play things on devices, and see what happens.
func (d *dlna) connect(s *api.Server) {
	if d == nil {
		return
	}
	s.Renderers, s.Casts = &d.renderers, d.casts
	d.renderers.Changed = s.PublishRenderers
	d.casts.Changed, d.casts.Ended, d.casts.Progress = s.PublishCasts, s.PublishCastEnded, s.PublishProgress
}

// using returns the devices that are playing a file because someone sent it
// there.
func (d *dlna) using(file string) []string {
	if d == nil {
		return nil
	}
	return d.casts.Using(file)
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
		{Name: "discovery", Run: d.discovery.Run},
		{Name: "renderers", Run: d.finder.Run},
		{Name: "casting", Run: d.casts.Run},
	}
}

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/api"
	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/backup"
	"github.com/OMG-Software/OMGMedia/internal/config"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/diagnostics"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/mdns"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/mediaserver"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/cast"
	controller "github.com/OMG-Software/OMGMedia/internal/renderer/dlna"
	"github.com/OMG-Software/OMGMedia/internal/renderer/fcast"
	"github.com/OMG-Software/OMGMedia/internal/renderer/nearby"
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
const (
	maxConnections = 256
	maxFromOne     = 32
)

// dlna is the part of the server that deals with devices. It's nil if that's
// turned off. Then nothing can be played on them either, Chromecasts and
// FCast receivers included: they fetch what they play from the same listener.
type dlna struct {
	listener  net.Listener
	server    *mediaserver.Server
	discovery *ssdp.Server

	renderers renderer.Registry
	finder    *controller.Finder
	// Chromecasts and FCast receivers are found in another way.
	castFinder, fcastFinder   *nearby.Finder
	castBrowser, fcastBrowser *mdns.Browser
	casts                     *session.Manager
	devices                   *device.Book
	recorder                  *diagnostics.Recorder
	log                       *slog.Logger
}

func listenDLNA(ctx context.Context, cfg config.Config, db *store.Store, pictures *artwork.Cache, converter *transcode.Manager, copies *prepared.Manager, texts *subtitle.Cache, uses *stream.Uses, log *slog.Logger) (*dlna, error) {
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
	d := &dlna{listener: httpserver.Limit(listener, maxConnections, maxFromOne), log: log}
	address := listener.Addr().(*net.TCPAddr).AddrPort()
	here := func(device netip.Addr) (netip.AddrPort, error) {
		if a := address.Addr().Unmap(); !a.IsUnspecified() {
			return netip.AddrPortFrom(a, address.Port()), nil
		}
		a, err := lan.AddrFor(device)
		return netip.AddrPortFrom(a, address.Port()), err
	}
	profiles := device.LoadProfiles(filepath.Join(cfg.DataDir, backup.Profiles), log)
	if d.devices, err = device.OpenBook(ctx, db, profiles, log); err != nil {
		listener.Close()
		return nil, err
	}
	d.recorder = &diagnostics.Recorder{}
	client := upnp.NewHTTPClient(nil)
	client.Transport = d.recorder.Transport(client.Transport)
	events := &gena.Subscriber{HTTP: client, Log: log}
	profile := func(i renderer.Info) *device.Profile { return d.devices.Renderer(i).Profile }
	d.finder = controller.NewFinder(controller.Config{Client: &upnp.Client{HTTP: client}, Events: events, Here: here, Log: log, Profile: profile}, &d.renderers)
	d.castFinder = cast.NewFinder(cast.Config{Log: log, Profile: profile}, &d.renderers)
	d.fcastFinder = fcast.NewFinder(fcast.Config{Log: log, Profile: profile}, &d.renderers)
	d.casts = &session.Manager{
		Store: db, Renderers: &d.renderers, Devices: d.devices, Signer: auth.NewSigner(key), Log: log,
		// Chromecasts play things in a kind of browser, and so do many FCast
		// receivers. The others know the same formats.
		Outputs: func(i renderer.Info) []string { return converter.Outputs(i.Kind != renderer.DLNA) },
		Release: converter.Release,
		Ready:   copies.Ready, Missed: copies.Missed,
		Convert: func(ctx context.Context, q transcode.Request) (string, time.Duration, error) {
			job, err := converter.Open(ctx, q)
			if err != nil {
				return "", 0, err
			}
			return job.ID, job.Start, nil
		},
		CantDraw: converter.CantDraw,
		ReadSubtitles: func(ctx context.Context, f subtitle.Film, track media.Subtitle) error {
			_, err := texts.All(ctx, f, track)
			return err
		},
		Address: func(device netip.Addr, token string) (string, error) {
			at, err := here(device)
			return "http://" + at.String() + mediaserver.CastPath + token + "/", err // NOSONAR: DLNA has no HTTPS
		},
	}
	d.server = mediaserver.New(mediaserver.Config{
		Library: db.Shared(), Artwork: pictures, ChosenPicture: db.Picture, Uses: uses, UUID: uuid, Name: deviceName(cfg.DLNA.Name), Log: log,
		Convert: converter, Copies: copies, Subtitles: texts, Cast: d.casts.File, Notify: events, Events: client,
		Visit: d.devices.Visit, Record: d.recorder.Handler,
	})
	// If it only listens on one address, that's the only one to announce, and
	// to look for devices from.
	networks := func() ([]lan.Network, error) { return lan.Announceable(cfg.DLNA.Interfaces, address.Addr().Unmap()) }
	d.castBrowser = &mdns.Browser{Service: cast.Service, Networks: networks, Found: d.castFinder.Heard, Log: log}
	d.fcastBrowser = &mdns.Browser{Service: fcast.Service, Networks: networks, Found: d.fcastFinder.Heard, Log: log}
	d.discovery = &ssdp.Server{
		UUID: uuid, Types: d.server.Types(), Product: upnp.Product, Log: log,
		Watch: []string{controller.Type}, Heard: d.finder.Heard,
		AnswerPort: address.Port(), // as firewalls let devices in there already, though for TCP
		Location: func(a netip.Addr) string {
			return "http://" + netip.AddrPortFrom(a, address.Port()).String() + upnp.DescriptionPath // NOSONAR: DLNA has no HTTPS
		},
		Networks: networks,
	}
	return d, nil
}

// deviceName returns the name to show on devices, which includes the host's
// unless another was chosen, so that two servers can be told apart.
func deviceName(chosen string) string {
	if chosen != "" {
		return chosen
	}
	host := hostName()
	if host == "" || host == "localhost" {
		return "OMGMedia"
	}
	name := []rune("OMGMedia (" + host)
	return string(name[:min(len(name), 62)]) + ")" // devices may cut off or refuse longer ones
}

// hostName returns the first part of the host's name, or "".
func hostName() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	host, _, _ = strings.Cut(host, ".")
	return host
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
	s.Devices, s.Recorder, s.TurnAway, s.Names = d.devices, d.recorder, d.server.TurnAway, []string{d.server.Name, hostName()}
	d.renderers.Changed = func() {
		d.devices.Found(d.renderers.List())
		s.PublishRenderers()
	}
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
		{Name: "chromecast discovery", Run: d.castBrowser.Run},
		{Name: "chromecasts", Run: d.castFinder.Run},
		{Name: "fcast discovery", Run: d.fcastBrowser.Run},
		{Name: "fcast receivers", Run: d.fcastFinder.Run},
		{Name: "casting", Run: d.casts.Run},
		{Name: "devices", Run: d.devices.Run},
	}
}

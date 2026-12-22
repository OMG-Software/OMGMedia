// Package mediaserver lets devices on the local network browse and play the
// shared libraries, over DLNA.
//
// Devices have no logins, so this package is only ever given store.Shared,
// which can't see libraries that aren't shared.
package mediaserver

import (
	"context"
	"embed"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	// checkInterval is how often to look for changes that subscribers should
	// hear about. UPnP allows no more than one event in this time.
	checkInterval = 2 * time.Second

	// maxQueries limits how many lists are being put together at once, and
	// queryTimeout how long one may take. Each device gets one at a time.
	maxQueries   = 4
	queryTimeout = 15 * time.Second
	// maxCalls limits how many answers one device can be sent at once.
	maxCalls = 4
)

// The icons are the web interface's, in the sizes and formats DLNA asks for.
//
//go:embed icons
var iconFiles embed.FS

func icons() []upnp.Icon {
	var all []upnp.Icon
	for _, size := range []int{120, 48} {
		for _, format := range []struct{ ext, mimeType string }{{".png", "image/png"}, {".jpg", "image/jpeg"}} {
			name := "icons/" + strconv.Itoa(size) + format.ext
			data, err := iconFiles.ReadFile(name)
			if err != nil {
				panic(err) // it's part of the program
			}
			all = append(all, upnp.Icon{Path: "/" + name, MIMEType: format.mimeType, Size: size, Data: data})
		}
	}
	return all
}

// Config is what a Server needs.
type Config struct {
	Library store.Shared
	Artwork *artwork.Cache
	UUID    string // must never change
	Name    string // shown on devices
	Log     *slog.Logger

	// Convert makes files that a device can play from those that it can't. Nil
	// means that's not done.
	Convert *transcode.Manager

	// Copies has films that were converted beforehand. Nil means that there are
	// none.
	Copies Copies

	// Subtitles reads the files beside films, and the tracks inside those that
	// users play. Nil means that there are no subtitles.
	Subtitles *subtitle.Cache

	// Cast finds what a signed token is for, and fails with
	// store.ErrNotFound if it isn't valid. A user can cast from a library that
	// isn't shared, so this is the only way that devices get at one. Nil means
	// there's no casting.
	Cast func(ctx context.Context, token string) (Cast, error)
	// ChosenPicture finds a picture that a user chose for what's cast. It's
	// only ever asked for the one that belongs to a valid token.
	ChosenPicture stream.Pictures
	// Uses is told which files are being sent. It may be nil.
	Uses *stream.Uses
	// Notify takes the events that devices send us. It may be nil.
	Notify http.Handler
	// Events sends events to devices. It has to come from upnp.NewHTTPClient,
	// which nil makes one with.
	Events *http.Client

	// Visit says how to treat a device that sent a request with these headers.
	// Nil means that all devices are the same.
	Visit func(netip.Addr, http.Header, device.Purpose) device.Visitor
	// Record may wrap every request, to write down what's said. It may be nil.
	Record func(http.Handler) http.Handler
}

// Server is a media server that devices can control.
type Server struct {
	Config
	device  *upnp.Device
	queries chan struct{}
	turns   shares // to ask for a list
	calls   shares

	directory, connections *gena.Publisher
	visits                 visits
	published              uint32        // the last update ID that was sent; only Run uses it
	watchedFor             time.Duration // only tests set this
}

// New makes a server. Subscriptions only work while Run does.
func New(c Config) *Server {
	s := &Server{Config: c, queries: make(chan struct{}, maxQueries), turns: shares{each: 1}, calls: shares{each: maxCalls}}
	s.directory = &gena.Publisher{Log: c.Log, HTTP: c.Events, State: func(ctx context.Context) ([]gena.Variable, error) {
		id, err := s.Library.UpdateID(ctx)
		return updateID(id), err
	}}
	s.connections = &gena.Publisher{Log: c.Log, HTTP: c.Events, State: func(context.Context) ([]gena.Variable, error) {
		return []gena.Variable{{Name: "SourceProtocolInfo", Value: formats(device.Unknown())}, {Name: "SinkProtocolInfo"}, {Name: "CurrentConnectionIDs", Value: "0"}}, nil
	}}
	const home = "https://github.com/OMG-Software/OMGMedia"
	s.device = &upnp.Device{
		Type: "urn:schemas-upnp-org:device:MediaServer:1", UUID: c.UUID, Name: c.Name,
		Manufacturer: "OMG Software", ManufacturerURL: "https://github.com/OMG-Software",
		Description: "Media server", Model: "OMGMedia", ModelURL: home, DLNA: "DMS-1.50",
		Icons:    icons(),
		Services: []*upnp.Service{s.contentDirectory(), s.connectionManager(), registrar()},
		Log:      c.Log,
	}
	return s
}

// Types returns the types of the device and its services, for announcing.
func (s *Server) Types() []string { return s.device.Types() }

// Run tells subscribers about changes until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, p := range []*gena.Publisher{s.directory, s.connections} {
		wg.Go(func() { _ = p.Run(ctx) }) // it never fails
	}
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.publish(ctx); err != nil && ctx.Err() == nil {
				s.Log.Error("can't check for changes to tell devices about", "error", err)
			}
		}
	}
}

// publish sends an event if anything has changed since the last one.
func (s *Server) publish(ctx context.Context) error {
	if !s.directory.Subscribed() {
		return nil // whoever subscribes next will be told how things are then
	}
	id, err := s.Library.UpdateID(ctx)
	if err != nil || id == s.published {
		return err
	}
	s.directory.Publish(updateID(id)...)
	s.published = id
	return nil
}

// Handler serves everything that devices need, and nothing else.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.device.Register(mux)
	mux.HandleFunc("GET /media/{name}", s.media)
	mux.HandleFunc("GET "+preparedPath+"{name}", s.prepared)
	mux.HandleFunc("GET /converted/{name}", s.converted)
	mux.HandleFunc("GET /art/{size}/{name}", s.art)
	if s.Subtitles != nil {
		mux.HandleFunc("GET "+subtitlePath+"{item}/{name}", s.subtitles)
	}
	if s.Cast != nil {
		mux.HandleFunc("GET "+CastPath+"{token}/{name}", s.cast)
		mux.HandleFunc("OPTIONS "+CastPath+"{token}/{name}", s.castOptions)
	}
	if s.Notify != nil {
		mux.Handle("NOTIFY "+gena.NotifyPath, s.Notify)
	}
	h := s.welcome(s.fairly(mux))
	if s.Record != nil {
		h = s.Record(h) // what a blocked device tries is worth knowing too
	}
	return s.protect(h)
}

// loggable returns a request's path without the secrets that are in some.
func loggable(r *http.Request) string {
	parts := strings.Split(r.URL.Path, "/")
	for i := 1; i < len(parts); i++ {
		if parts[i-1]+"/" == CastPath[1:] || parts[i-1]+"/" == gena.NotifyPath[1:] {
			parts[i] = "..."
		}
	}
	return strings.Join(parts, "/")
}

// protect turns away requests from outside the local network, and those made
// by websites through someone's browser.
func (s *Server) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Log.Debug("request from a device", "method", r.Method, "path", loggable(r), "from", r.RemoteAddr)
		h := w.Header()
		h.Set("Server", upnp.Product)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin") // only browsers look at this
		from, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !lan.IsLocal(from.Addr()) {
			http.Error(w, "only for the local network", http.StatusForbidden)
			return
		}
		// Old devices may leave Host out, but browsers never do.
		if r.Host != "" && !httpserver.Hosts(nil).Allow(r.Host) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		// A page couldn't read the answer, but it could keep us busy. Browsers
		// don't always say where a request comes from, so this isn't certain.
		if !strings.HasPrefix(r.URL.Path, CastPath) && fromPage(r) {
			http.Error(w, "not for web pages", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// fromPage reports whether a browser says that a web page from elsewhere made
// it send a request.
func fromPage(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" { // which other ports are
		return true
	}
	origin := r.Header.Get("Origin")
	return origin != "" && origin != "http://"+r.Host // NOSONAR: DLNA has no HTTPS, and this only compares
}

// limited runs something that uses the database heavily for a device, once it's
// that device's turn and there's room. It has to stop when its context ends.
func (s *Server) limited(ctx context.Context, device netip.Addr, do func(context.Context) error) error {
	done, err := s.turns.take(ctx, device)
	if err != nil {
		return err
	}
	defer done()
	select {
	case s.queries <- struct{}{}:
		defer func() { <-s.queries }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return do(ctx)
}

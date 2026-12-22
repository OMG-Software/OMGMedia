// Command faketv is a pretend TV for trying out casting and for the browser
// tests. It isn't part of the product. It only listens and announces itself on
// this machine, so nothing else on the network ever sees it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "faketv:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	name := flag.String("name", "Pretend TV", "what the TV is called")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	device, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	remote, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	id := uuid.NewV4().String()
	tv := fakerenderer.New(fakerenderer.Config{Name: *name, UUID: id, HTTP: upnp.NewHTTPClient(nil), Log: log})
	finder := &ssdp.Server{
		UUID: id, Types: tv.Types(), Product: upnp.Product, Log: log,
		Location: func(netip.Addr) string { return "http://" + device.Addr().String() + upnp.DescriptionPath },
		Networks: func() ([]lan.Network, error) { return lan.Announceable(nil, netip.MustParseAddr("127.0.0.1")) },
	}
	// The address of the remote control, for whoever started this.
	fmt.Printf("http://%s\n", remote.Addr())
	web := func(l net.Listener, h http.Handler) func(context.Context) error {
		return func(ctx context.Context) error {
			return httpserver.Run(ctx, httpserver.Config{Listener: l, Handler: h, Log: log})
		}
	}
	return lifecycle.Run(ctx, log, lifecycle.ShutdownTimeout,
		lifecycle.Task{Name: "device", Run: web(device, tv.Handler())},
		lifecycle.Task{Name: "remote control", Run: web(remote, control(tv))},
		lifecycle.Task{Name: "playing", Run: tv.Run},
		lifecycle.Task{Name: "discovery", Run: finder.Run},
	)
}

// control is the TV's own remote control, and a way to see what it's doing.
func control(tv *fakerenderer.Device) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tv.Status())
	})
	for name, press := range map[string]func(){
		"play": tv.PressPlay, "pause": tv.PressPause, "stop": tv.PressStop, "takeover": tv.TakeOver,
	} {
		mux.HandleFunc("POST /"+name, func(http.ResponseWriter, *http.Request) { press() })
	}
	mux.HandleFunc("POST /skip/{to}", func(w http.ResponseWriter, r *http.Request) {
		to, err := time.ParseDuration(r.PathValue("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tv.Skip(to)
	})
	mux.HandleFunc("PUT /behaviour", func(w http.ResponseWriter, r *http.Request) {
		var b fakerenderer.Behaviour
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tv.Behave(b)
	})
	return mux
}

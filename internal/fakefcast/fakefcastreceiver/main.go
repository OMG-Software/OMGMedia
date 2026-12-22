// Command fakefcastreceiver is a pretend FCast receiver for trying out casting and for
// the browser tests. It isn't part of the product. It only listens and
// announces itself on this machine, so nothing else on the network ever sees
// it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakefcast"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/mdns/fakeannouncer"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "fakefcastreceiver:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	name := flag.String("name", "Pretend receiver", "what the device is called")
	version := flag.Int("version", 4, "the newest version of the protocol that it speaks: 2, 3 or 4")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	remote, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	loopback, err := fakeannouncer.Loopback()
	if err != nil {
		return err
	}
	device, err := fakefcast.New(fakefcast.Config{Version: *version, HTTP: upnp.NewHTTPClient(nil), Log: log})
	if err != nil {
		return err
	}
	announcer := &fakeannouncer.Announcer{
		Service: "_fcast._tcp", Instance: "FCast-" + *name, Text: device.Text(), Port: uint16(l.Addr().(*net.TCPAddr).Port), Network: loopback, Log: log,
	}
	// The address of the remote control, for whoever started this.
	fmt.Printf("http://%s\n", remote.Addr())
	return lifecycle.Run(ctx, log, lifecycle.ShutdownTimeout,
		lifecycle.Task{Name: "device", Run: func(ctx context.Context) error { return device.Serve(ctx, l) }},
		lifecycle.Task{Name: "remote control", Run: func(ctx context.Context) error {
			return httpserver.Run(ctx, httpserver.Config{Listener: remote, Handler: control(device), Log: log})
		}},
		lifecycle.Task{Name: "discovery", Run: announcer.Run},
	)
}

// control is the TV's own remote control, and a way to see what the device is
// doing. It's the same as that of faketv.
func control(d *fakefcast.Receiver) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(d.Status())
	})
	for name, press := range map[string]func(){
		"play": d.PressPlay, "pause": d.PressPause, "stop": d.PressStop, "takeover": d.TakeOver, "hangup": d.HangUp,
	} {
		mux.HandleFunc("POST /"+name, func(http.ResponseWriter, *http.Request) { press() })
	}
	mux.HandleFunc("POST /skip/{to}", func(w http.ResponseWriter, r *http.Request) {
		to, err := time.ParseDuration(r.PathValue("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.Skip(to)
	})
	mux.HandleFunc("PUT /behaviour", func(w http.ResponseWriter, r *http.Request) {
		var b fakefcast.Behaviour
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.Behave(b)
	})
	return mux
}

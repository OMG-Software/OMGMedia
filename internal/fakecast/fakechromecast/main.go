// Command fakechromecast is a pretend Chromecast for trying out casting and for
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
	"strings"
	"syscall"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/fakecast"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/mdns/fakeannouncer"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "fakechromecast:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	name := flag.String("name", "Pretend Chromecast", "what the device is called")
	model := flag.String("model", "Chromecast", "what kind it says it is")
	screen := flag.Bool("screen", true, "whether it has a screen")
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
	device := fakecast.New(fakecast.Config{HTTP: upnp.NewHTTPClient(nil), Log: log})
	instance, text := fakecast.Announcement(strings.ReplaceAll(uuid.NewV4().String(), "-", ""), *name, *model, *screen)
	announcer := &fakeannouncer.Announcer{
		Service: "_googlecast._tcp", Instance: instance, Text: text, Port: uint16(l.Addr().(*net.TCPAddr).Port), Network: loopback, Log: log,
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
func control(d *fakecast.Device) http.Handler {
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
		var b fakecast.Behaviour
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.Behave(b)
	})
	return mux
}

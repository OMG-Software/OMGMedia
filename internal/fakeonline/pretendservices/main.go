// Command pretendservices is a pretend internet for the browser tests, and for
// trying things out. It isn't part of the product, and only listens on this
// machine. It takes a server that was built with the tag "pretendonline" to use
// it: see internal/online/pretend.go.
//
// It writes one line with its address and then one for each request, as JSON.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/OMG-Software/OMGMedia/internal/fakeonline"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "pretendservices:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	ca := flag.String("ca", "", "where to write the certificate to trust")
	key := flag.String("key", "0123456789abcdef0123456789abcdef", "the key that the pretend TMDB accepts")
	catalogue := flag.String("catalogue", "", `what there is, as JSON: {"Albums": [{"Artist": "", "Title": "", "Year": 0}], "Series": [], "Films": []}`)
	flag.Parse()
	s := &fakeonline.Services{}
	if err := json.Unmarshal([]byte(*catalogue), s); err != nil {
		return fmt.Errorf("-catalogue: %w", err)
	}
	s.Key = *key
	var mu sync.Mutex
	out := json.NewEncoder(os.Stdout)
	s.Heard = func(r fakeonline.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = out.Encode(r) // a reader that has gone doesn't matter
	}
	config, authority, err := fakeonline.Authority()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*ca, authority, 0o600); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { l.Close() })
	fmt.Println(`{"address":"` + l.Addr().String() + `"}`)
	return s.Serve(l, config)
}

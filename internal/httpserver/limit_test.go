package httpserver

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/testnet"
)

const here = "192.168.1.5:8200"

// serve runs a server in memory until the test ends.
func serve(t *testing.T, n *testnet.Network, total, each int, h http.Handler) {
	ctx, cancel := context.WithCancel(t.Context())
	listener := Limit(n.Listen(here), total, each)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Run(ctx, Config{Listener: listener, Handler: h, Log: slog.New(slog.DiscardHandler)})
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func dial(t *testing.T, n *testnet.Network, from string) net.Conn {
	t.Helper()
	c, err := n.Dialer(from)(t.Context(), "tcp", here)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// ask sends a request, and returns the status, or 0 if the connection was
// closed.
func ask(c net.Conn, request string) int {
	go io.WriteString(c, request)
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return 0
	}
	_, _ = io.Copy(io.Discard, r.Body)
	return r.StatusCode
}

const plain = "GET / HTTP/1.1\r\nHost: x\r\n\r\n"

// One computer that opens every connection it can must not keep others out.
func TestLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		serve(t, n, 5, 3, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		var greedy []net.Conn
		for i := range 5 {
			c := dial(t, n, "192.168.1.66")
			greedy = append(greedy, c)
			if got, want := ask(c, plain), 200; (i < 3) != (got == want) {
				t.Errorf("connection %d got %d", i, got)
			}
		}
		if got := ask(dial(t, n, "192.168.1.20"), plain); got != 200 {
			t.Errorf("someone else got %d", got)
		}
		if got := ask(dial(t, n, "127.0.0.1"), plain); got != 200 {
			t.Errorf("this computer got %d", got)
		}
		if got := ask(dial(t, n, "192.168.1.21"), plain); got != 0 {
			t.Errorf("there were more than the total, and that got %d", got)
		}
		greedy[0].Close()
		synctest.Wait()
		if got := ask(dial(t, n, "192.168.1.66"), plain); got != 200 {
			t.Errorf("once there's room, it got %d", got)
		}
	})
}

// A request whose body never ends must not hold its connection for ever.
func TestBodiesHaveToArrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		serve(t, n, 100, 100, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/read" {
				_, _ = io.Copy(io.Discard, r.Body)
			}
			_, _ = io.WriteString(w, strings.Repeat("x", 5000))
		}))
		for _, request := range []string{"GET / HTTP/1.1", "POST /ignore HTTP/1.1", "POST /read HTTP/1.1"} {
			start := time.Now()
			c := dial(t, n, "192.168.1.66")
			go io.WriteString(c, request+"\r\nHost: x\r\nContent-Length: 1000\r\n\r\nx")
			_, _ = io.Copy(io.Discard, c) // until the server closes it
			if took := time.Since(start); took > bodyTimeout+time.Second {
				t.Errorf("%s: held for %s", request, took)
			}
		}
	})
}

// The deadline must not end what's being sent afterwards.
func TestFilmsOutliveTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		serve(t, n, 100, 100, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-time.After(10 * bodyTimeout):
			case <-r.Context().Done():
				w.WriteHeader(http.StatusTeapot)
			}
		}))
		for _, request := range []string{"GET / HTTP/1.1", "POST / HTTP/1.1"} {
			c := dial(t, n, "192.168.1.20")
			for range 2 { // the second is on the same connection
				if got := ask(c, request+"\r\nHost: x\r\nContent-Length: 3\r\n\r\nabc"); got != 200 {
					t.Errorf("%s: got %d", request, got)
				}
			}
		}
	})
}

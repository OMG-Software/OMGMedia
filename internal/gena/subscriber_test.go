package gena

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/testnet"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	us     = "192.168.1.5"
	device = "192.168.1.20"
)

// listening is a subscriber on a network with a device that sends events.
type listening struct {
	network *testnet.Network
	*Subscriber
	heard atomic.Int32
	stop  func() // ends the subscription
	mu    sync.Mutex
	asked []string // the requests that the device got
}

func (l *listening) take() int {
	synctest.Wait()
	return int(l.heard.Swap(0))
}

func (l *listening) requests() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.asked)
}

func listen(t *testing.T, network *testnet.Network, events http.Handler) *listening {
	l := &listening{network: network}
	l.Subscriber = &Subscriber{HTTP: upnp.NewHTTPClient(l.network.Dialer(us)), Log: slog.New(slog.DiscardHandler)}
	mux := http.NewServeMux()
	mux.Handle("NOTIFY "+NotifyPath, l.Subscriber)
	network.Serve(t, us+":8200", mux)
	network.Serve(t, device+":80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		what := r.Method
		if r.Header.Get("SID") != "" {
			what += " again"
		}
		l.asked = append(l.asked, what)
		l.mu.Unlock()
		events.ServeHTTP(w, r)
	}))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	to, _ := url.Parse("http://" + device + "/events")
	go func() {
		defer close(done)
		l.Listen(ctx, to, netip.MustParseAddrPort(us+":8200"), func() { l.heard.Add(1) })
	}()
	l.stop = func() { cancel(); <-done }
	return l
}

func TestSubscriber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		network := testnet.New(t)
		var current atomic.Pointer[Publisher]
		turnOn := func() func() {
			p := publisher(nil)
			p.HTTP = upnp.NewHTTPClient(network.Dialer(device))
			current.Store(p)
			return start(t, p)
		}
		turnOff := turnOn()
		defer func() { turnOff() }()
		l := listen(t, network, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { current.Load().ServeHTTP(w, r) }))
		if n := l.take(); n != 1 {
			t.Errorf("heard %d events at first", n)
		}
		current.Load().Publish(Variable{"Count", "11"})
		if n := l.take(); n != 1 {
			t.Errorf("heard %d events after a change", n)
		}
		time.Sleep(5*length + time.Second) // it has to be renewed
		current.Load().Publish(Variable{"Count", "12"})
		if n := l.take(); n != 1 {
			t.Errorf("heard %d events after hours", n)
		}
		if asked := strings.Join(l.requests(), ", "); !strings.HasPrefix(asked, "SUBSCRIBE, SUBSCRIBE again, SUBSCRIBE again") {
			t.Errorf("asked %s", asked)
		}

		// The device starts again, and has forgotten us.
		turnOff()
		turnOff = turnOn()
		time.Sleep(length)
		if n := l.take(); n != 1 {
			t.Errorf("heard %d events after a restart", n)
		}
		l.stop()
		if current.Load().Subscribed() {
			t.Error("still subscribed after stopping")
		}
		if len(l.listeners) != 0 {
			t.Errorf("%d listeners are left", len(l.listeners))
		}
	})
}

func TestDeviceWithoutEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := listen(t, testnet.New(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusNotImplemented) }))
		time.Sleep(10 * time.Minute)
		if n := len(l.requests()); n < 5 || n > 15 || l.take() != 0 {
			t.Errorf("asked %d times", n)
		}
		l.stop()
	})
}

func TestForgedEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := listen(t, testnet.New(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header()["SID"] = []string{"uuid:real"}
			w.Header()["TIMEOUT"] = []string{"Second-infinite"}
		}))
		defer l.stop()
		synctest.Wait()
		var secret string
		for secret = range l.listeners {
		}
		for _, tt := range []struct {
			path, from, sid string
			status          int
		}{
			{secret, device, "uuid:real", 200},
			{secret, device, "uuid:other", 412},
			{secret, device, "", 412},
			{secret, "192.168.1.66", "uuid:real", 412},
			{"guess", device, "uuid:real", 412},
			{"", device, "uuid:real", 412},
		} {
			r := httptest.NewRequest("NOTIFY", NotifyPath+tt.path, strings.NewReader("anything"))
			r.RemoteAddr = tt.from + ":40000"
			r.Header.Set("SID", tt.sid)
			w := httptest.NewRecorder()
			l.ServeHTTP(w, r)
			if heard := l.take(); w.Code != tt.status || (heard == 1) != (tt.status == 200) {
				t.Errorf("%+v: status %d, heard %d", tt, w.Code, heard)
			}
		}
	})
}

func TestSubscribingOnTheWire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		in := n.Listen(device + ":80")
		s := &Subscriber{HTTP: upnp.NewHTTPClient(n.Dialer(us)), Log: slog.New(slog.DiscardHandler)}
		to, _ := url.Parse("http://" + device + "/events?x=1")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); s.Listen(ctx, to, netip.MustParseAddrPort(us+":8200"), func() {}) }()
		c, err := in.Accept()
		if err != nil {
			t.Fatal(err)
		}
		var request strings.Builder
		for lines := bufio.NewReader(c); !strings.HasSuffix(request.String(), "\r\n\r\n"); {
			line, err := lines.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			request.WriteString(line)
		}
		for _, want := range []string{
			"SUBSCRIBE /events?x=1 HTTP/1.1\r\n", "\r\nHost: " + device + "\r\n", "\r\nCALLBACK: <http://" + us + ":8200/notify/", ">\r\n",
			"\r\nNT: upnp:event\r\n", "\r\nTIMEOUT: Second-1800\r\n",
		} {
			if !strings.Contains(request.String(), want) {
				t.Errorf("%q isn't in the request:\n%s", want, request.String())
			}
		}
		c.Close()
		cancel()
		<-done
	})
}

func TestParseTimeout(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"Second-1800": length, "second-300": 5 * time.Minute, "Second-infinite": length, "infinite": length, "": length,
		"Second-1": shortest, "Second-999999999": length, "Second--5": length, "rubbish": length,
	} {
		if got := parseTimeout(text); got != want {
			t.Errorf("%q: got %s", text, got)
		}
	}
}

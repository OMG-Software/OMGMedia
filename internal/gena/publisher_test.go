package gena

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// inbox stands in for the devices that events are sent to.
type inbox struct {
	mu     sync.Mutex
	events []string // "SEQ address value"
	status int
	err    error
	delay  time.Duration
}

func (i *inbox) send(ctx context.Context, to *url.URL, h http.Header, body []byte) (int, error) {
	select {
	case <-time.After(i.delay):
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	_, value, _ := strings.Cut(string(body), "<Count>")
	value, _, _ = strings.Cut(value, "<")
	i.events = append(i.events, fmt.Sprintf("%s %s %s", exact(h, "SEQ"), to, value))
	return i.status, i.err
}

func (i *inbox) take() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	all := strings.Join(i.events, ", ")
	i.events = nil
	return all
}

// exact reads a header without changing the case of its name first.
func exact(h http.Header, name string) string { return strings.Join(h[name], ",") }

func publisher(send func(context.Context, *url.URL, http.Header, []byte) (int, error)) *Publisher {
	return &Publisher{
		Log: slog.New(slog.DiscardHandler), send: send,
		State: func(context.Context) ([]Variable, error) { return []Variable{{"Count", "10"}}, nil },
	}
}

// start runs a publisher until the returned function is called.
func start(t *testing.T, p *Publisher) (stop func()) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- p.Run(ctx) }()
	for { // until it's ready
		p.mu.Lock()
		ready := p.ctx != nil
		p.mu.Unlock()
		if ready {
			break
		}
	}
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func ask(p *Publisher, method, from string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/events", nil)
	r.RemoteAddr = from + ":40000"
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func subscribe(t *testing.T, p *Publisher, addr string) (sid string) {
	t.Helper()
	w := ask(p, "SUBSCRIBE", addr, "CALLBACK", "<http://"+addr+"/e>", "NT", "upnp:event", "TIMEOUT", "Second-infinite")
	if w.Code != 200 || exact(w.Header(), "SID") == "" || exact(w.Header(), "TIMEOUT") != "Second-1800" {
		t.Fatalf("subscribing gave %d %v", w.Code, w.Header())
	}
	return exact(w.Header(), "SID")
}

func TestSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := &inbox{status: 200}
		p := publisher(in.send)
		stop := start(t, p)
		expect := func(what, want string) {
			t.Helper()
			synctest.Wait()
			if got := in.take(); got != want {
				t.Errorf("%s: got %q, want %q", what, got, want)
			}
		}
		sid := subscribe(t, p, "192.168.1.20")
		expect("the first event", "0 http://192.168.1.20/e 10")
		p.Publish(Variable{"Count", "11"})
		expect("a change", "1 http://192.168.1.20/e 11")
		p.Publish(Variable{"Count", "11"})
		expect("no change", "")

		// A slow device gets the latest value, not a backlog.
		in.delay = 3 * time.Second
		for i := range 5 {
			p.Publish(Variable{"Count", fmt.Sprint(20 + i)})
			synctest.Wait()
		}
		time.Sleep(10 * time.Second)
		expect("many changes", "2 http://192.168.1.20/e 20, 3 http://192.168.1.20/e 24")
		in.delay = 0

		time.Sleep(20 * time.Minute)
		if w := ask(p, "SUBSCRIBE", "192.168.1.20", "SID", sid); w.Code != 200 || exact(w.Header(), "SID") != sid {
			t.Errorf("renewing gave %d", w.Code)
		}
		time.Sleep(20 * time.Minute)
		p.Publish(Variable{"Count", "30"})
		expect("after renewing", "4 http://192.168.1.20/e 30")
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		p.Publish(Variable{"Count", "31"})
		expect("after it ran out", "")
		if w := ask(p, "SUBSCRIBE", "192.168.1.20", "SID", sid); w.Code != 412 || p.Subscribed() {
			t.Errorf("renewing too late gave %d", w.Code)
		}

		sid = subscribe(t, p, "192.168.1.20")
		expect("subscribing again", "0 http://192.168.1.20/e 10")
		if w := ask(p, "UNSUBSCRIBE", "192.168.1.20", "SID", sid); w.Code != 200 {
			t.Errorf("unsubscribing gave %d", w.Code)
		}
		p.Publish(Variable{"Count", "32"})
		expect("after unsubscribing", "")
		if w := ask(p, "UNSUBSCRIBE", "192.168.1.20", "SID", sid); w.Code != 412 {
			t.Errorf("unsubscribing twice gave %d", w.Code)
		}

		subscribe(t, p, "192.168.1.20")
		stop()
		if w := ask(p, "SUBSCRIBE", "192.168.1.20", "CALLBACK", "<http://192.168.1.20/>", "NT", "upnp:event"); w.Code != 503 {
			t.Errorf("subscribing after the end gave %d", w.Code)
		}
	})
}

func TestUnreachableSubscribers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := &inbox{err: errors.New("no route")}
		p := publisher(in.send)
		defer start(t, p)()
		subscribe(t, p, "192.168.1.20")
		synctest.Wait()
		in.take()
		in.mu.Lock()
		in.err, in.status = nil, 200
		in.mu.Unlock()
		p.Publish(Variable{"Count", "11"})
		synctest.Wait()
		if got := in.take(); got != "1 http://192.168.1.20/e 11" {
			t.Errorf("a device that came back got %q", got)
		}
		in.mu.Lock()
		in.status = 412 // it has forgotten the subscription
		in.mu.Unlock()
		p.Publish(Variable{"Count", "12"})
		synctest.Wait()
		if p.Subscribed() {
			t.Error("a device that doesn't want events is still subscribed")
		}
	})
}

func TestBadSubscriptions(t *testing.T) {
	p := publisher((&inbox{status: 200}).send)
	defer start(t, p)()
	const cb, nt, event = "CALLBACK", "NT", "upnp:event"
	for _, tt := range []struct {
		name   string
		from   string
		header []string
		want   int
	}{
		{"no callback", "192.168.1.20", []string{nt, event}, 412},
		{"wrong NT", "192.168.1.20", []string{cb, "<http://192.168.1.20/>", nt, "other"}, 412},
		{"no NT", "192.168.1.20", []string{cb, "<http://192.168.1.20/>"}, 412},
		{"unknown SID", "192.168.1.20", []string{"SID", "uuid:x"}, 412},
		{"SID and callback", "192.168.1.20", []string{"SID", "uuid:x", cb, "<http://192.168.1.20/>"}, 400},
		{"SID and NT", "192.168.1.20", []string{"SID", "uuid:x", nt, event}, 400},
		{"another machine", "192.168.1.20", []string{cb, "<http://192.168.1.1/>", nt, event}, 412},
		{"the internet", "192.168.1.20", []string{cb, "<http://8.8.8.8/>", nt, event}, 412},
		{"a name", "192.168.1.20", []string{cb, "<http://router.lan/>", nt, event}, 412},
		{"this machine", "192.168.1.20", []string{cb, "<http://127.0.0.1:8080/>", nt, event}, 412},
		{"login", "192.168.1.20", []string{cb, "<http://192.168.1.20@8.8.8.8/>", nt, event}, 412},
		{"not HTTP", "192.168.1.20", []string{cb, "<https://192.168.1.20/>", nt, event}, 412},
		{"no brackets", "192.168.1.20", []string{cb, "http://192.168.1.20/", nt, event}, 412},
		{"not closed", "192.168.1.20", []string{cb, "<http://192.168.1.20/", nt, event}, 412},
		{"too long", "192.168.1.20", []string{cb, "<http://192.168.1.20/" + strings.Repeat("x", maxCallback) + ">", nt, event}, 412},
		{"from outside", "8.8.8.8", []string{cb, "<http://8.8.8.8/>", nt, event}, 412},
		{"one good of two", "192.168.1.20", []string{cb, "<http://8.8.8.8/> <http://192.168.1.20:5000/x>", nt, event}, 200},
	} {
		if w := ask(p, "SUBSCRIBE", tt.from, tt.header...); w.Code != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, w.Code, tt.want)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.subs) != 1 || len(p.subs[0].callbacks) != 1 || p.subs[0].callbacks[0].String() != "http://192.168.1.20:5000/x" {
		t.Errorf("subscriptions are %+v", p.subs)
	}
}

func TestSubscriptionLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := publisher((&inbox{status: 200}).send)
		defer start(t, p)()
		first := subscribe(t, p, "192.168.1.1")
		for range maxEach {
			subscribe(t, p, "192.168.1.1")
		}
		if w := ask(p, "SUBSCRIBE", "192.168.1.1", "SID", first); w.Code != 412 {
			t.Errorf("the oldest should have gone, but renewing it gave %d", w.Code)
		}
		for i := range maxSubscriptions - maxEach {
			subscribe(t, p, fmt.Sprintf("192.168.2.%d", i+1))
		}
		if w := ask(p, "SUBSCRIBE", "192.168.3.1", "CALLBACK", "<http://192.168.3.1/>", "NT", "upnp:event"); w.Code != 503 {
			t.Errorf("one too many gave %d", w.Code)
		}
	})
}

func TestKeysWrapToOne(t *testing.T) {
	if next(0) != 1 || next(1<<32-1) != 1 {
		t.Errorf("got %d and %d", next(0), next(1<<32-1))
	}
}

// TestNotifyOnTheWire reads the raw request, as the case of names matters.
func TestNotifyOnTheWire(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			got <- err.Error()
			return
		}
		defer c.Close()
		var text strings.Builder
		in := bufio.NewReader(c)
		for !strings.HasSuffix(text.String(), "propertyset>") {
			b, err := in.ReadByte()
			if err != nil {
				break
			}
			text.WriteByte(b)
			if strings.HasSuffix(text.String(), "\r\n\r\n") { // only then the body, which mentions it twice
				rest, _ := in.ReadString('?')
				text.WriteString(rest)
				rest, _ = in.ReadString('\n')
				text.WriteString(rest)
				rest, _ = in.ReadString('/')
				text.WriteString(rest)
			}
		}
		fmt.Fprint(c, "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:1/\r\nContent-Length: 0\r\n\r\n")
		got <- text.String()
	}()
	p := publisher(nil)
	defer start(t, p)()
	callback := "http://" + l.Addr().String() + "/path?x=1"
	w := ask(p, "SUBSCRIBE", "127.0.0.1", "CALLBACK", "<"+callback+">", "NT", "upnp:event")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	request := <-got
	for _, want := range []string{
		"NOTIFY /path?x=1 HTTP/1.1\r\n", "Host: " + l.Addr().String() + "\r\n", "\r\nNT: upnp:event\r\n", "\r\nNTS: upnp:propchange\r\n",
		"\r\nSID: " + exact(w.Header(), "SID") + "\r\n", "\r\nSEQ: 0\r\n", "\r\nCONTENT-TYPE: text/xml",
		"\r\nContent-Length: ", `<e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0"><e:property><Count>10</Count></e:property></e:propertyset>`,
	} {
		if !strings.Contains(request, want) {
			t.Errorf("%q isn't in the request:\n%s", want, request)
		}
	}
}

func TestValuesAreEscaped(t *testing.T) {
	if got := string(propertySet([]Variable{{"A", "<b>&"}})); !strings.Contains(got, "<A>&lt;b&gt;&amp;</A>") {
		t.Error(got)
	}
}

func FuzzParseCallbacks(f *testing.F) {
	f.Add("<http://192.168.1.20/><http://8.8.8.8/>")
	f.Add("<http://[::ffff:192.168.1.20]:80/a b>")
	from := netip.MustParseAddr("192.168.1.20")
	f.Fuzz(func(t *testing.T, header string) {
		for _, u := range parseCallbacks(header, from) {
			if a, err := netip.ParseAddr(u.Hostname()); err != nil || a.Unmap() != from || u.Scheme != "http" {
				t.Errorf("%q allowed %s", header, u)
			}
		}
	})
}

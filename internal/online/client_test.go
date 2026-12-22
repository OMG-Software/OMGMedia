package online

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fakeonline"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// serve runs a pretend internet on this machine, and returns a client that knows
// no other.
func serve(t *testing.T, s *fakeonline.Services) *client {
	t.Helper()
	config, authority, err := fakeonline.Authority()
	if err != nil {
		t.Fatal(err)
	}
	return newClient(pretend{dial: listen(t, s, config), roots: trust(authority)})
}

func trust(authority []byte) *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(authority)
	return roots
}

type dialer = func(ctx context.Context, network, address string) (net.Conn, error)

func listen(t *testing.T, s *fakeonline.Services, config *tls.Config) dialer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() { _ = s.Serve(l, config) }()
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
	}
}

func at(t *testing.T, address string) url.URL {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return *u
}

func TestPublic(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "138.201.227.205": true, "2606:4700::6810:1": true, "::ffff:1.1.1.1": true, "64:ff9b::1.1.1.1": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.64.0.1": false,
		"0.0.0.0": false, "0.1.2.3": false, "224.0.0.251": false, "239.255.255.250": false, "255.255.255.255": false, "240.0.0.1": false,
		"192.0.2.1": false, "198.18.0.1": false, "192.0.0.170": false,
		"::": false, "::1": false, "fe80::1": false, "fe80::1%eth0": false, "fd00::1": false, "ff02::fb": false, "2001:db8::1": false,
		"::ffff:192.168.1.1": false, "::ffff:127.0.0.1": false, "::192.168.1.1": false, "64:ff9b::192.168.1.1": false, "64:ff9b:1::1": false,
		"2002:c0a8:101::1": false, "2001:0:c0a8:101::1": false, "fec0::1": false, "2606:4700::1%eth0": false,
	} {
		if got := public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
	if public(netip.Addr{}) {
		t.Error("no address is public")
	}
}

// A name in the DNS can lead anywhere, so what counts is where a connection
// really goes.
func TestNeverContactsTheLocalNetwork(t *testing.T) {
	var connections atomic.Int32
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			c.Close()
		}
	}()
	real := newClient(pretend{}).http.Transport.(only).next.(*http.Transport)
	if real.Proxy != nil {
		t.Error("it would use a proxy, which finds addresses by itself")
	}
	if real.TLSClientConfig.InsecureSkipVerify || real.TLSClientConfig.RootCAs != nil {
		t.Error("it wouldn't check certificates as usual")
	}
	_, err = real.DialContext(t.Context(), "tcp", l.Addr().String())
	if !errors.Is(err, errAddress) || connections.Load() > 0 {
		t.Errorf("got %v, and %d connections", err, connections.Load())
	}
	if err := onlyPublic(t.Context(), "tcp", "1.1.1.1:80", nil); err == nil {
		t.Error("another port is fine")
	}
	if err := onlyPublic(t.Context(), "tcp", "1.1.1.1:443", nil); err != nil {
		t.Error(err)
	}
}

func TestOnlyTheServicesOwnHosts(t *testing.T) {
	for _, tt := range []struct {
		s    *service
		at   string
		want bool
	}{
		{musicBrainz, "https://musicbrainz.org/ws/2/release-group", true},
		{musicBrainz, "http://musicbrainz.org/", false},
		{musicBrainz, "https://musicbrainz.org:8443/", false},
		{musicBrainz, "https://someone@musicbrainz.org/", false},
		{musicBrainz, "https://beta.musicbrainz.org/", false},
		{musicBrainz, "https://musicbrainz.org.example.com/", false},
		{musicBrainz, "https://archive.org/", false},
		{coverArt, "https://archive.org/download/x", true},
		{coverArt, "https://dn721702.ca.archive.org/0/x", true},
		{coverArt, "https://notarchive.org/", false},
		{coverArt, "https://.archive.org/", false},
		{coverArt, "https://archive.org.example.com/", false},
		{coverArt, "https://192.168.1.1/", false},
		{tmdb, "https://image.tmdb.org/t/p/w780/x.jpg", true},
		{tmdb, "https://www.themoviedb.org/", false},
		{tvMaze, "https://static.tvmaze.com/x.jpg", true},
		{tvMaze, "file:///etc/passwd", false},
	} {
		if got := tt.s.serves(new(at(t, tt.at))); got != tt.want {
			t.Errorf("%s at %s: %v", tt.s.name, tt.at, got)
		}
	}
}

func TestRedirects(t *testing.T) {
	for _, tt := range []struct {
		name string
		s    *service
		from string
		to   func(times int) string
		most int // requests
	}{
		{"to another website", coverArt, "https://coverartarchive.org/x", func(int) string { return "https://example.com/" }, 1},
		{"to the network at home", coverArt, "https://coverartarchive.org/x", func(int) string { return "https://192.168.1.1/" }, 1},
		{"without encryption", coverArt, "https://coverartarchive.org/x", func(int) string { return "http://archive.org/x" }, 1},
		{"for ever", coverArt, "https://coverartarchive.org/x", func(n int) string { return fmt.Sprint("https://archive.org/", n) }, 5},
		{"by a service that has no reason to", tmdb, "https://api.themoviedb.org/3/search/movie", func(int) string { return "https://image.tmdb.org/x" }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &fakeonline.Services{}
			var times atomic.Int32
			s.Answer = func(w http.ResponseWriter, r *http.Request) bool {
				w.Header().Set("Location", tt.to(int(times.Add(1))))
				w.WriteHeader(http.StatusFound)
				return true
			}
			_, err := serve(t, s).get(t.Context(), tt.s, at(t, tt.from), "secret", false)
			if p, ok := errors.AsType[*problem](err); !ok || !strings.Contains(p.text, "isn't its own") {
				t.Errorf("got %v", err)
			}
			if n := len(s.Requests("")); n != tt.most {
				t.Errorf("%d requests", n)
			}
		})
	}
}

func TestWhatIsSent(t *testing.T) {
	s := &fakeonline.Services{Albums: []fakeonline.Entry{{Artist: "Someone", Title: "Songs"}}}
	s.Answer = func(w http.ResponseWriter, r *http.Request) bool {
		http.SetCookie(w, &http.Cookie{Name: "track", Value: "you", Domain: "archive.org", Secure: true})
		return false
	}
	c := serve(t, s)
	all, err := readAlbums(must(c.get(t.Context(), musicBrainz, albumSearch(wanted{kind: store.OnlineAlbum, artist: "Someone", title: "Songs"}), "", false))(t))
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	for range 2 {
		if data, err := c.get(t.Context(), coverArt, at(t, all[0].picture), "", true); err != nil || http.DetectContentType(data) != "image/png" {
			t.Fatal(len(data), err)
		}
	}
	for _, r := range s.Requests("") {
		for name := range r.Header {
			switch name {
			case "User-Agent", "Accept", "Accept-Encoding":
			default:
				t.Errorf("%s got a header %s", r.Host, name)
			}
		}
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "OMGMedia/") || !strings.HasSuffix(ua, " ( https://github.com/OMG-Software/OMGMedia )") {
			t.Errorf("User-Agent is %q", ua)
		}
	}
}

func must(data []byte, err error) func(*testing.T) []byte {
	return func(t *testing.T) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

// Whatever goes wrong, nothing about what was asked for may end up in a log or
// on a page.
func TestProblemsSayNothingPrivate(t *testing.T) {
	config, authority, err := fakeonline.Authority()
	if err != nil {
		t.Fatal(err)
	}
	const key = "0123456789abcdef0123456789abcdef"
	film := filmSearch(wanted{kind: store.OnlineFilm, title: "Private Title"}, apiKey{key}, 2001)
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no route for Private Title")
	}
	answers := func(status int, body string) dialer {
		s := &fakeonline.Services{Answer: func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return true
		}}
		return listen(t, s, config)
	}
	for _, tt := range []struct {
		name string
		p    pretend
		want string
	}{
		{"no connection", pretend{dial: refuse}, "The connection to TMDB failed."},
		{"no DNS", pretend{dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "api.themoviedb.org", IsNotFound: true}}
		}}, "There's no connection to the internet."},
		{"an address at home", pretend{dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Err: errAddress}
		}}, "The name of TMDB leads to an address that isn't on the internet."},
		{"a certificate from anyone", pretend{dial: answers(200, "{}")}, "Whoever answers for TMDB can't prove that it's them. Is this computer's clock right?"},
		{"too busy", pretend{dial: answers(429, "Private Title"), roots: trust(authority)}, "TMDB is busy."},
		{"refused", pretend{dial: answers(401, "Private Title"), roots: trust(authority)}, "TMDB refuses to answer."},
		{"an error", pretend{dial: answers(500, "Private Title"), roots: trust(authority)}, "TMDB answered with an error (500)."},
		{"far too much", pretend{dial: answers(200, strings.Repeat("x", answerLimit+1)), roots: trust(authority)}, "TMDB sent far too much."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newClient(tt.p).get(t.Context(), tmdb, film, "", false)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("got %v", err)
			}
			if tt.name == "too busy" {
				if p, _ := errors.AsType[*problem](err); p.wait != 2*time.Minute || !p.passing() {
					t.Errorf("got %+v", p)
				}
			}
		})
	}

	k := apiKey{key}
	if text := fmt.Sprintf("%v %+v %#v %s", k, k, k, k); strings.Contains(text, key) {
		t.Errorf("printed as %s", text)
	}
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("test", "key", k)
	if strings.Contains(log.String(), key) {
		t.Errorf("logged as %s", &log)
	}
}

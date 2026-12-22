package online

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/version"
)

// service is one that we ask.
type service struct {
	name  string        // for people
	hosts []string      // the only ones that it's asked at
	under string        // hosts that end in this are fine too, or ""
	moves int           // how often it may send us elsewhere, among its hosts
	gap   time.Duration // the least time between two requests
}

var (
	musicBrainz = &service{name: "MusicBrainz", hosts: []string{"musicbrainz.org"}, gap: 1100 * time.Millisecond}
	coverArt    = &service{name: "the Cover Art Archive", hosts: []string{"coverartarchive.org", "archive.org"}, under: ".archive.org", moves: 4, gap: 500 * time.Millisecond}
	tvMaze      = &service{name: "TVmaze", hosts: []string{"api.tvmaze.com", "static.tvmaze.com"}, gap: 700 * time.Millisecond}
	tmdb        = &service{name: "TMDB", hosts: []string{"api.themoviedb.org", "image.tmdb.org"}, gap: 300 * time.Millisecond}
)

// serves reports whether an address is one of the service's.
func (s *service) serves(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") &&
		(slices.Contains(s.hosts, host) || s.under != "" && len(host) > len(s.under) && strings.HasSuffix(host, s.under))
}

const (
	answerLimit  = 2 << 20
	pictureLimit = 15 << 20
	answerTime   = 30 * time.Second
	pictureTime  = 90 * time.Second
	dialTime     = 15 * time.Second
)

// client is the only thing in the whole server that contacts the internet. It
// only speaks HTTPS, only with the services above, and only at public addresses,
// so that nothing that one of them says, or that someone puts in the DNS, leads
// it to a machine on the network at home.
//
// It doesn't use a proxy, even if the environment names one: that would find the
// addresses by itself, so that we couldn't check them.
type client struct{ http http.Client }

// pretend is how tests, and only they, lead every connection to services of
// their own. In the program that people get, nothing can set it.
type pretend struct {
	dial  func(ctx context.Context, network, address string) (net.Conn, error)
	roots *x509.CertPool
}

type serviceKey struct{}

func newClient(p pretend) *client {
	dial := p.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: dialTime, ControlContext: onlyPublic}).DialContext
	}
	t := &http.Transport{
		DialContext:         dial,
		TLSClientConfig:     &tls.Config{RootCAs: p.roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: dialTime,
		MaxIdleConnsPerHost: 1, IdleConnTimeout: 30 * time.Second,
		ResponseHeaderTimeout: answerTime, MaxResponseHeaderBytes: 64 << 10,
	}
	return &client{http.Client{
		Transport: only{t},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			s, _ := r.Context().Value(serviceKey{}).(*service)
			r.Header.Del("Referer") // which is the address before, with what was asked for
			if s == nil || len(via) > s.moves {
				return errMoved
			}
			return nil
		},
	}}
}

var (
	errMoved   = errors.New("sent elsewhere")
	errAddress = errors.New("not a public address")
)

// only refuses every request that isn't to the service it's meant for. That goes
// for each place where one leads, too.
type only struct{ next http.RoundTripper }

func (o only) RoundTrip(r *http.Request) (*http.Response, error) {
	if s, _ := r.Context().Value(serviceKey{}).(*service); s == nil || !s.serves(r.URL) {
		return nil, errMoved
	}
	return o.next.RoundTrip(r)
}

func (o only) CloseIdleConnections() { o.next.(*http.Transport).CloseIdleConnections() }

// onlyPublic is asked about each address after its name has been looked up, just
// before connecting to it.
func onlyPublic(_ context.Context, _, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil || to.Port() != 443 || !public(to.Addr()) {
		return errAddress
	}
	return nil
}

// public reports whether an address is one on the internet, as far as anyone can
// tell. Addresses that stand for an IPv4 one are as good as that.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	if nat64.Contains(a) { // on networks with IPv6 only
		b := a.As16()
		return public(netip.AddrFrom4([4]byte(b[12:])))
	}
	if a.Is6() && !internet6.Contains(a) {
		return false
	}
	return !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96") // NOSONAR: only compared with
	internet6 = netip.MustParsePrefix("2000::/3")     // NOSONAR: only compared with. It has all that has been given out so far
	// From IANA's lists of addresses for special purposes. Those that netip knows
	// about aren't here.
	notPublic = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),     // NOSONAR: never connected to
		netip.MustParsePrefix("100.64.0.0/10"), // NOSONAR: never connected to. Shared by an internet provider's customers
		netip.MustParsePrefix("192.0.0.0/24"),  // NOSONAR: never connected to
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"), // NOSONAR: never connected to
		netip.MustParsePrefix("198.18.0.0/15"),  // NOSONAR: never connected to
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"), // NOSONAR: never connected to
		netip.MustParsePrefix("2001::/23"),   // NOSONAR: never connected to. Teredo and others
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"), // NOSONAR: never connected to. 6to4
		netip.MustParsePrefix("3fff::/20"),
	}
)

// problem is why nothing came of a request, in words for people. It never says
// what was asked for, nor with which key, so it can go in the log.
type problem struct {
	from    *service
	text    string
	status  int           // the answer's, or 0
	wait    time.Duration // that the service asked for, or 0
	picture bool          // it was a picture that we asked for
}

func (p *problem) Error() string { return p.text }

// refused reports whether the service wants nothing to do with us.
func (p *problem) refused() bool {
	// A picture that's locked away says nothing about the rest, nor about a key,
	// which isn't sent for pictures.
	return !p.picture && (p.status == http.StatusUnauthorized || p.status == http.StatusForbidden)
}

// passing reports whether it's nothing to do with what was asked, so that other
// questions would fare no better now.
func (p *problem) passing() bool {
	return p.status == 0 || p.status == http.StatusTooManyRequests || p.status == http.StatusServiceUnavailable || p.refused()
}

// get asks for something, and returns the answer if it's 200. The error is a
// *problem, or that of ctx if it has ended.
func (c *client) get(ctx context.Context, s *service, u url.URL, token string, picture bool) ([]byte, error) {
	limit, most := int64(answerLimit), answerTime
	accept := "application/json"
	if picture {
		limit, most, accept = pictureLimit, pictureTime, "image/jpeg, image/png, image/webp"
	}
	limited, cancel := context.WithTimeout(context.WithValue(ctx, serviceKey{}, s), most)
	defer cancel()
	r, err := http.NewRequestWithContext(limited, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &problem{from: s, text: s.name + " gave an address that makes no sense.", status: http.StatusBadGateway}
	}
	r.Header.Set("User-Agent", "OMGMedia/"+version.Version+" ( https://github.com/OMG-Software/OMGMedia )")
	r.Header.Set("Accept", accept)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	a, err := c.http.Do(r)
	if err != nil {
		return nil, explain(ctx, s, err)
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		_, _ = io.CopyN(io.Discard, a.Body, 4<<10) // so that the connection can be used again
		p := &problem{from: s, status: a.StatusCode, wait: retryAfter(a.Header.Get("Retry-After"), time.Now()), picture: picture}
		switch {
		case a.StatusCode == http.StatusTooManyRequests, a.StatusCode == http.StatusServiceUnavailable:
			p.text = s.name + " is busy."
		case p.refused():
			p.text = s.name + " refuses to answer."
		default:
			p.text = fmt.Sprintf("%s answered with an error (%d).", s.name, a.StatusCode)
		}
		return nil, p
	}
	data, err := io.ReadAll(io.LimitReader(a.Body, limit+1))
	if err != nil {
		return nil, explain(ctx, s, err)
	}
	if int64(len(data)) > limit {
		return nil, &problem{from: s, text: s.name + " sent far too much.", status: http.StatusBadGateway}
	}
	return data, nil
}

// explain says why there was no answer. The errors of the libraries often have
// the address in them, so nothing of those is passed on.
func explain(ctx context.Context, s *service, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, errMoved) {
		return &problem{from: s, text: s.name + " sent us to a place that isn't its own.", status: http.StatusBadGateway}
	}
	text := "The connection to " + s.name + " failed."
	_, unknown := errors.AsType[*net.DNSError](err)
	_, untrusted := errors.AsType[*tls.CertificateVerificationError](err)
	switch timeout, ok := errors.AsType[net.Error](err); {
	case untrusted:
		text = "Whoever answers for " + s.name + " can't prove that it's them. Is this computer's clock right?"
	case errors.Is(err, errAddress):
		text = "The name of " + s.name + " leads to an address that isn't on the internet."
	case unknown, errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		text = "There's no connection to the internet."
	case ok && timeout.Timeout():
		text = s.name + " didn't answer in time."
	}
	return &problem{from: s, text: text}
}

// retryAfter reads how long a service wants us to wait, up to a day.
func retryAfter(value string, now time.Time) time.Duration {
	var wait time.Duration
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		wait = at.Sub(now)
	}
	return min(max(wait, 0), 24*time.Hour)
}

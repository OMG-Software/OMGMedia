package httpserver

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// Hosts are more names that a request may use for this server, besides its own.
// Checking them stops DNS rebinding, where a website points its own name at a server on the
// visitor's network to get round the browser's rules. An IP address can't be
// used that way.
type Hosts []string

// Allow checks a request's Host.
func (hosts Hosts) Allow(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return true
	}
	if host == "localhost" || slices.Contains(hosts, host) {
		return true
	}
	own, err := os.Hostname()
	if err != nil {
		return false
	}
	own = strings.ToLower(own)
	short, _, _ := strings.Cut(own, ".")
	return host == own || host == short || host == short+".local"
}

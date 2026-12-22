package api

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// protect wraps a handler with the checks every request goes through.
func (s *Server) protect(next http.Handler) http.Handler {
	hosts := allowedHosts(s.Hosts)
	crossOrigin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Log.Debug("request", "method", r.Method, "path", r.URL.Path, "from", r.RemoteAddr)
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store") // pictures and films override it

		if !hosts.allow(r.Host) {
			s.fail(w, r, &requestError{http.StatusMisdirectedRequest, "unknown_host",
				"This server doesn't go by that name. If it should, add the name to web.allowed_hosts."})
			return
		}
		// Stops other websites from making changes with a visitor's login.
		if err := crossOrigin.Check(r); err != nil {
			s.fail(w, r, &requestError{http.StatusForbidden, "cross_origin", "That request came from another website."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowedHosts are the names a request may use for this server. Checking them
// stops DNS rebinding, where a website points its own name at a server on the
// visitor's network to get round the browser's rules. An IP address can't be
// used that way.
type allowedHosts []string

func (hosts allowedHosts) allow(hostport string) bool {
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

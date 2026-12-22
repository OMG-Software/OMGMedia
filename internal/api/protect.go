package api

import (
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/httpserver"
)

// protect wraps a handler with the checks every request goes through.
func (s *Server) protect(next http.Handler) http.Handler {
	hosts := httpserver.Hosts(s.Hosts)
	crossOrigin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Log.Debug("request", "method", r.Method, "path", r.URL.Path, "from", r.RemoteAddr)
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store") // pictures and films override it

		if !hosts.Allow(r.Host) {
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

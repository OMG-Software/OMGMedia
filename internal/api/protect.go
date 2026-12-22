package api

import (
	"net/http"

	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/subsonic"
)

// protect wraps a handler with the checks every request goes through.
func (s *Server) protect(next http.Handler) http.Handler {
	hosts := httpserver.Hosts(s.Hosts)
	crossOrigin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forApps := s.Music != nil && subsonic.Is(r)
		path := r.URL.Path
		if forApps {
			path = subsonic.Prefix + subsonic.Name(r) // the rest can be a login that went wrong
		}
		s.Log.Debug("request", "method", r.Method, "path", path, "from", r.RemoteAddr)
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if !forApps {
			// Public libraries need no login, so other websites could otherwise
			// show them, or find out what's in them.
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		h.Set("Cache-Control", "no-store") // pictures and films override it

		if !hosts.Allow(r.Host) {
			s.fail(w, r, &requestError{http.StatusMisdirectedRequest, "unknown_host",
				"This server doesn't go by that name. If it should, add the name to web.allowed_hosts."})
			return
		}
		// Music apps may be on other websites, and never use a visitor's login.
		// This is the only way there, so nothing else can be reached like it.
		if forApps {
			s.Music.ServeHTTP(w, r)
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

// Package web holds the web interface, built from the sources beside it.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// "make web" fills dist. Until then it holds only a placeholder.
//
//go:embed all:dist
var embedded embed.FS

// policy allows the page to use only what this server sends. A script that
// feeds the player piece by piece, as for converted films, has to use a blob:
// address. Only the page's own scripts can make one, and here it can only be
// played.
const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; media-src 'self' blob:; " +
	"font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Handler serves the web interface.
func Handler() http.Handler {
	files, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // the name is a constant
	}
	return handler(files)
}

func handler(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		stat, err := fs.Stat(files, name)
		switch {
		case err == nil && stat.Mode().IsRegular() && !strings.HasPrefix(path.Base(name), "."):
			if strings.HasPrefix(name, "assets/") {
				// Vite puts a hash of the contents in these names.
				h.Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				h.Set("Cache-Control", "no-cache")
			}
		case path.Ext(name) != "" || strings.HasPrefix(name, "assets/"):
			http.NotFound(w, r)
			return
		default:
			// The address of a screen. The page works out which.
			name = "index.html"
			h.Set("Cache-Control", "no-cache")
			if _, err := fs.Stat(files, name); err != nil {
				http.Error(w, "The web interface isn't in this build. Run \"make web\" and build again.", http.StatusNotFound)
				return
			}
		}
		// http.ServeFileFS would redirect index.html to the folder.
		data, err := fs.ReadFile(files, name)
		if err != nil {
			http.Error(w, "The page can't be read.", http.StatusInternalServerError)
			return
		}
		h.Set("Content-Type", contentType(name))
		_, _ = w.Write(data) // for HEAD, net/http leaves the body out
	})
}

// contentType doesn't use the system's table, as it differs between machines.
func contentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".woff2":
		return "font/woff2"
	case ".md":
		return "text/markdown; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json"
	}
	return "application/octet-stream"
}

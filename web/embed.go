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

// page is a file that can be sent.
type page struct {
	data        []byte
	kind, cache string
}

// pages reads every file there is, by its address.
func pages(files fs.FS) map[string]page {
	all := map[string]page{}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		data, err := fs.ReadFile(files, name)
		cache := "no-cache"
		if strings.HasPrefix(name, "assets/") {
			// Vite puts a hash of the contents in these names.
			cache = "public, max-age=31536000, immutable"
		}
		all["/"+name] = page{data, contentType(name), cache}
		return err
	})
	if err != nil {
		panic(err) // they're inside this program
	}
	return all
}

// handler reads the files once, at the start. A request can only pick one of
// those, so its address never becomes the name of a file to open.
func handler(files fs.FS) http.Handler {
	all := pages(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		address := path.Clean("/" + r.URL.Path)
		p, ok := all[address]
		if !ok {
			if path.Ext(address) != "" || strings.HasPrefix(address, "/assets/") {
				http.NotFound(w, r)
				return
			}
			// The address of a screen. The page works out which.
			if p, ok = all["/index.html"]; !ok {
				http.Error(w, "The web interface isn't in this build. Run \"make web\" and build again.", http.StatusNotFound)
				return
			}
		}
		h.Set("Cache-Control", p.cache)
		h.Set("Content-Type", p.kind)
		_, _ = w.Write(p.data) // for HEAD, net/http leaves the body out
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

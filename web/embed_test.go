package web

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	built := handler(fstest.MapFS{
		".gitkeep":         {Data: []byte("placeholder")},
		"index.html":       {Data: []byte("<title>page</title>")},
		"favicon.svg":      {Data: []byte("<svg/>")},
		"assets/app-1a.js": {Data: []byte("code")},
	})
	for _, tt := range []struct {
		method, path string
		status       int
		body, kind   string
		cached       bool // for ever
	}{
		{"GET", "/", 200, "<title>page", "text/html; charset=utf-8", false},
		{"GET", "/library/3/albums", 200, "<title>page", "text/html; charset=utf-8", false},
		{"GET", "/assets/app-1a.js", 200, "code", "text/javascript; charset=utf-8", true},
		{"GET", "/favicon.svg", 200, "<svg/>", "image/svg+xml", false},
		// An old page asking for an old script must not be sent HTML.
		{"GET", "/assets/app-0f.js", 404, "", "", false},
		{"GET", "/assets", 200, "<title>page", "text/html; charset=utf-8", false},
		{"GET", "/robots.txt", 404, "", "", false},
		{"GET", "/.gitkeep", 404, "", "", false},
		{"GET", "/../../etc/passwd", 200, "<title>page", "text/html; charset=utf-8", false},
		{"POST", "/", 405, "", "", false},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tt.method, "/", nil)
		r.URL.Path = tt.path
		built.ServeHTTP(w, r)
		if w.Code != tt.status || !strings.HasPrefix(w.Body.String(), tt.body) {
			t.Errorf("%s %s: %d %q", tt.method, tt.path, w.Code, w.Body)
		}
		if tt.kind != "" && w.Header().Get("Content-Type") != tt.kind {
			t.Errorf("%s: type is %q", tt.path, w.Header().Get("Content-Type"))
		}
		if strings.Contains(w.Header().Get("Cache-Control"), "immutable") != tt.cached {
			t.Errorf("%s: caching is %q", tt.path, w.Header().Get("Cache-Control"))
		}
		if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "script-src 'self';") || strings.Count(got, "blob:") != 1 || strings.Contains(got, "unsafe") {
			t.Errorf("%s: the policy is %q", tt.path, got)
		}
	}
}

func TestHandlerSaysWhenNothingIsBuilt(t *testing.T) {
	w := httptest.NewRecorder()
	handler(fstest.MapFS{".gitkeep": {}}).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), "make web") {
		t.Errorf("got %d %q", w.Code, w.Body)
	}
}

// Package fakeonline is a pretend internet for tests: MusicBrainz, the Cover Art
// Archive, TVmaze and TMDB, as far as we ask them anything. It has certificates
// for their names from an authority of its own. Everything in it is made up.
package fakeonline

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hosts are the names that it answers to.
var Hosts = []string{
	"musicbrainz.org", "coverartarchive.org", "archive.org", "pretend.archive.org",
	"api.tvmaze.com", "static.tvmaze.com", "api.themoviedb.org", "image.tmdb.org",
}

// Entry is something that a service knows about.
type Entry struct {
	Artist string // of an album
	Title  string
	Year   int
	Single bool // and not an album
	Bare   bool // there's no picture
	Look   int  // another number is another picture
}

// Request is one that arrived.
type Request struct {
	Host   string      `json:"host"`
	Path   string      `json:"path"`
	Query  url.Values  `json:"query"`
	Header http.Header `json:"header"`
	At     time.Time   `json:"at"`
}

// Services answers for all of them. Change the exported fields only before it's
// used, or through Change.
type Services struct {
	Albums, Series, Films []Entry
	Key                   string // the only one that TMDB accepts
	// Answer comes first if it isn't nil, and reports whether it has answered.
	Answer func(w http.ResponseWriter, r *http.Request) bool `json:"-"`
	// Heard is called with every request. It may be nil.
	Heard func(Request) `json:"-"`

	mu       sync.Mutex
	requests []Request
}

// Change changes something while it's in use.
func (s *Services) Change(change func(*Services)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// Requests returns those that arrived so far, for names that contain host.
func (s *Services) Requests(host string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var some []Request
	for _, r := range s.requests {
		if strings.Contains(r.Host, host) {
			some = append(some, r)
		}
	}
	return some
}

func (s *Services) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	heard := Request{Host: r.Host, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), At: time.Now()}
	s.requests = append(s.requests, heard)
	answer, tell := s.Answer, s.Heard
	s.mu.Unlock()
	if tell != nil {
		tell(heard)
	}
	if answer != nil && answer(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch path := r.URL.Path; {
	case r.Host == "musicbrainz.org" && path == "/ws/2/release-group":
		s.albums(w)
	case r.Host == "coverartarchive.org" && strings.HasPrefix(path, "/release-group/"):
		e, ok := find(s.Albums, strings.Split(path, "/")[2])
		if !ok || e.Bare {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "https://archive.org/download/"+e.id(), http.StatusTemporaryRedirect)
	case r.Host == "archive.org":
		e, ok := find(s.Albums, base(path))
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "https://pretend.archive.org/"+e.id(), http.StatusFound)
	case r.Host == "pretend.archive.org":
		picture(w, r, s.Albums, base(path), 600, 600)
	case r.Host == "api.tvmaze.com" && path == "/search/shows":
		s.series(w)
	case r.Host == "static.tvmaze.com":
		picture(w, r, s.Series, base(path), 680, 1000)
	case r.Host == "api.themoviedb.org":
		s.tmdb(w, r)
	case r.Host == "image.tmdb.org" && strings.HasPrefix(path, "/t/p/w780/"):
		picture(w, r, s.Films, base(path), 780, 1170)
	default:
		http.NotFound(w, r)
	}
}

func base(path string) string {
	return strings.TrimSuffix(path[strings.LastIndex(path, "/")+1:], ".png")
}

// id is made from what something is called, and looks like one of MusicBrainz's.
func (e Entry) id() string {
	h := fnv.New128a()
	fmt.Fprint(h, e.Artist, "|", e.Title, "|", e.Year)
	x := fmt.Sprintf("%x", h.Sum(nil))
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

func find(all []Entry, id string) (Entry, bool) {
	for _, e := range all {
		if e.id() == id {
			return e, true
		}
	}
	return Entry{}, false
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type object = map[string]any

// albums answers any search with all there is, as the real one also sends much
// that isn't what was asked for.
func (s *Services) albums(w http.ResponseWriter) {
	all := []object{}
	for _, e := range s.Albums {
		kind := "Album"
		if e.Single {
			kind = "Single"
		}
		all = append(all, object{
			"id": e.id(), "score": 100, "title": e.Title, "first-release-date": date(e.Year), "primary-type": kind,
			"artist-credit": []object{{"name": e.Artist, "artist": object{"id": e.id(), "name": e.Artist}}},
		})
	}
	send(w, http.StatusOK, object{"count": len(all), "offset": 0, "release-groups": all})
}

func (s *Services) series(w http.ResponseWriter) {
	all := []object{}
	for _, e := range s.Series {
		show := object{"id": 1, "name": e.Title, "premiered": date(e.Year), "image": nil}
		if !e.Bare {
			show["image"] = object{"original": "https://static.tvmaze.com/uploads/images/original_untouched/1/" + e.id() + ".png"}
		}
		all = append(all, object{"score": 1.1, "show": show})
	}
	send(w, http.StatusOK, all)
}

func (s *Services) tmdb(w http.ResponseWriter, r *http.Request) {
	if s.Key == "" || r.URL.Query().Get("api_key") != s.Key && r.Header.Get("Authorization") != "Bearer "+s.Key {
		send(w, http.StatusUnauthorized, object{"success": false, "status_code": 7, "status_message": "Invalid API key: You must be granted a valid key."})
		return
	}
	switch r.URL.Path {
	case "/3/authentication":
		send(w, http.StatusOK, object{"success": true, "status_code": 1, "status_message": "Success."})
	case "/3/search/movie":
		all := []object{}
		for _, e := range s.Films {
			if year := r.URL.Query().Get("primary_release_year"); year != "" && year != strconv.Itoa(e.Year) {
				continue
			}
			film := object{"id": 1, "title": e.Title, "original_title": e.Title, "release_date": date(e.Year), "adult": false, "poster_path": nil}
			if !e.Bare {
				film["poster_path"] = "/" + e.id() + ".png"
			}
			all = append(all, film)
		}
		send(w, http.StatusOK, object{"page": 1, "results": all, "total_pages": 1, "total_results": len(all)})
	default:
		http.NotFound(w, r)
	}
}

func date(year int) string {
	if year == 0 {
		return ""
	}
	return fmt.Sprintf("%d-06-01", year)
}

// picture draws something for an entry, in colours of its own.
func picture(w http.ResponseWriter, r *http.Request, all []Entry, id string, width, height int) {
	e, ok := find(all, id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := fnv.New32a()
	fmt.Fprint(h, id, e.Look)
	sum := h.Sum32()
	shade := func(shift uint) uint8 { return uint8(60 + (sum>>shift)%120) }
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{shade(0), shade(8), shade(16), 255}), image.Point{}, draw.Src)
	light := image.NewUniform(color.RGBA{240, 230, 210, 255})
	border := width / 20
	for _, bar := range []image.Rectangle{ // a frame, so that one can see if anything is cut off
		image.Rect(border, border, width-border, 2*border), image.Rect(border, height-2*border, width-border, height-border),
		image.Rect(border, border, 2*border, height-border), image.Rect(width-2*border, border, width-border, height-border),
		image.Rect(width/3, height/3, 2*width/3, height/3+width/3),
	} {
		draw.Draw(img, bar, light, image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(b.Bytes())
}

// Authority makes a certificate for all the names, and returns that of whoever
// signed it, as PEM.
func Authority() (*tls.Config, []byte, error) {
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Pretend authority for tests"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		return nil, nil, err
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Pretend services"}, NotBefore: root.NotBefore, NotAfter: root.NotAfter,
		DNSNames: Hosts, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, &key.PublicKey, rootKey)
	if err != nil {
		return nil, nil, err
	}
	config := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	return config, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), nil
}

// Serve answers on a listener, which should be on this machine only, until that
// is closed.
func (s *Services) Serve(l net.Listener, c *tls.Config) error {
	server := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	return server.Serve(tls.NewListener(l, c))
}

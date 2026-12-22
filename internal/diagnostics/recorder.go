// Package diagnostics records what one device and the server say to each other,
// so that people without that device can find out what goes wrong. What it
// hands out has nothing private in it, as far as a program can tell.
package diagnostics

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// MaxTime, MaxExchanges and MaxSize limit a recording, which is kept in
	// memory and never written to disk, as it isn't redacted yet.
	MaxTime      = 15 * time.Minute
	MaxExchanges = 500
	MaxSize      = 4 << 20
	maxBody      = 256 << 10
	maxHeaders   = 64 // of one message
)

// ErrNone means that nothing has been recorded.
var ErrNone = errors.New("nothing has been recorded")

// Recorder records one device at a time. The zero value is ready to use, and
// records nothing until it's told to.
type Recorder struct {
	mu  sync.Mutex
	now *recording
}

type recording struct {
	State
	from      netip.Addr
	exchanges []*exchange
}

// State is how a recording is doing.
type State struct {
	Device    string // its ID
	Started   time.Time
	Ends      time.Time // at the latest, while it's running
	Exchanges int
	Size      int  // bytes
	Stopped   bool // by someone, by the time, or because it's Full
	Full      bool
}

// exchange is a request and its answer.
type exchange struct {
	after        time.Duration // since the start
	ours         bool          // we asked the device, rather than the other way round
	method, path string
	proto        string
	host         string
	header       http.Header
	body         *body
	status       int // 0 until there's an answer
	answer       http.Header
	answerBody   *body
}

// body is what was in a message. Only XML is kept.
type body struct {
	kept []byte
	size int64
	xml  bool
	cut  bool
}

// Start records a device from now on, in place of anything recorded before.
func (r *Recorder) Start(device string, address netip.Addr) State {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.now = &recording{State: State{Device: device, Started: now, Ends: now.Add(MaxTime)}, from: plain(address)}
	return r.now.State
}

// Stop ends the recording, which is kept.
func (r *Recorder) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now != nil {
		r.now.check()
		if !r.now.Stopped {
			r.now.Stopped, r.now.Ends = true, time.Now()
		}
	}
}

// Discard throws away the recording.
func (r *Recorder) Discard() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = nil
}

// State returns how the recording is doing, if there is one.
func (r *Recorder) State() (State, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now == nil {
		return State{}, false
	}
	r.now.check()
	return r.now.State, true
}

func plain(a netip.Addr) netip.Addr { return a.Unmap().WithZone("") }

// check ends the recording if it's time. Call it with mu held, as with the
// rest.
func (n *recording) check() {
	if !n.Stopped && !time.Now().Before(n.Ends) {
		n.Stopped = true
	}
}

// begin adds an exchange with a device, or returns nil if that isn't recorded.
func (r *Recorder) begin(with netip.Addr, x exchange) *exchange {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.now
	if n == nil || plain(with) != n.from {
		return nil
	}
	if n.check(); n.Stopped {
		return nil
	}
	x.after = time.Since(n.Started)
	x.header = copied(x.header)
	size := len(x.path) + length(x.header)
	if n.Exchanges >= MaxExchanges || !n.room(size) {
		return nil
	}
	n.Exchanges++
	n.exchanges = append(n.exchanges, &x)
	return &x
}

// room makes note of so many bytes more. If there's no room for them, that's
// the end.
func (n *recording) room(size int) bool {
	if n.Size+size > MaxSize || n.Exchanges >= MaxExchanges {
		n.Full, n.Stopped, n.Ends = true, true, time.Now()
		return false
	}
	n.Size += size
	return true
}

func copied(h http.Header) http.Header {
	if len(h) <= maxHeaders {
		return h.Clone()
	}
	out := http.Header{}
	for name, values := range h {
		if len(out) < maxHeaders {
			out[name] = slices.Clone(values)
		}
	}
	return out
}

func length(h http.Header) (n int) {
	for name, values := range h {
		for _, v := range values {
			n += len(name) + len(v)
		}
	}
	return n
}

// answered adds the start of an answer.
func (r *Recorder) answered(x *exchange, status int, h http.Header) *body {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x.status == 0 {
		x.status, x.answer, x.answerBody = status, copied(h), &body{xml: isXML(h)}
		if r.now != nil && slices.Contains(r.now.exchanges, x) {
			r.now.room(length(h))
		}
	}
	return x.answerBody
}

func isXML(h http.Header) bool {
	t, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return t == "text/xml" || t == "application/xml" || strings.HasSuffix(t, "+xml")
}

func (r *Recorder) add(x *exchange, b *body, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b.size += int64(len(data))
	if !b.xml || b.cut || len(data) == 0 {
		return
	}
	if len(b.kept)+len(data) > maxBody || r.now == nil || !slices.Contains(r.now.exchanges, x) || !r.now.room(len(data)) {
		b.cut = true
		return
	}
	b.kept = append(b.kept, data...)
}

// tee keeps what's read from a body.
type tee struct {
	io.ReadCloser
	r *Recorder
	x *exchange
	b *body
}

func (t *tee) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.r.add(t.x, t.b, p[:n])
	return n, err
}

// Handler records what a device asks of us.
func (r *Recorder) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		from, err := netip.ParseAddrPort(q.RemoteAddr)
		if err != nil {
			next.ServeHTTP(w, q)
			return
		}
		b := &body{xml: true} // whatever a device calls it
		x := r.begin(from.Addr(), exchange{method: q.Method, path: q.URL.RequestURI(), proto: q.Proto, host: q.Host, header: q.Header, body: b})
		if x == nil {
			next.ServeHTTP(w, q)
			return
		}
		if q.Body != nil && q.Body != http.NoBody {
			q = q.WithContext(q.Context()) // a copy, as it belongs to the caller
			q.Body = &tee{q.Body, r, x, b}
		}
		out := &writer{ResponseWriter: w, r: r, x: x}
		next.ServeHTTP(out, q)
		out.WriteHeader(http.StatusOK) // unless there was another
	})
}

// writer keeps what's written.
type writer struct {
	http.ResponseWriter
	r    *Recorder
	x    *exchange
	body *body
}

// Unwrap is for http.ResponseController.
func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *writer) WriteHeader(status int) {
	if w.body == nil {
		if status >= 200 { // others come before the answer
			w.body = w.r.answered(w.x, status, w.Header())
		}
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *writer) Write(p []byte) (int, error) {
	if w.body == nil {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.r.add(w.x, w.body, p[:n])
	return n, err
}

// ReadFrom lets files be sent the quick way.
func (w *writer) ReadFrom(from io.Reader) (int64, error) {
	if w.body == nil {
		w.WriteHeader(http.StatusOK)
	}
	to, ok := w.ResponseWriter.(io.ReaderFrom)
	if !ok || w.body.xml {
		return io.Copy(struct{ io.Writer }{w}, from)
	}
	n, err := to.ReadFrom(from)
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	w.body.size += n
	return n, err
}

// Transport records what we ask of a device.
func (r *Recorder) Transport(next http.RoundTripper) http.RoundTripper { return transport{r, next} }

type transport struct {
	r    *Recorder
	next http.RoundTripper
}

func (t transport) RoundTrip(q *http.Request) (*http.Response, error) {
	at, err := netip.ParseAddr(q.URL.Hostname())
	if err != nil {
		return t.next.RoundTrip(q)
	}
	b := &body{xml: true}
	x := t.r.begin(at, exchange{ours: true, method: q.Method, path: q.URL.RequestURI(), proto: "HTTP/1.1", host: q.URL.Host, header: q.Header, body: b})
	if x == nil {
		return t.next.RoundTrip(q)
	}
	if q.Body != nil && q.Body != http.NoBody {
		q = q.Clone(q.Context())
		q.Body = &tee{q.Body, t.r, x, b}
	}
	resp, err := t.next.RoundTrip(q)
	if err != nil {
		return resp, err
	}
	out := t.r.answered(x, resp.StatusCode, resp.Header)
	resp.Body = &tee{resp.Body, t.r, x, out}
	return resp, nil
}

// snapshot returns what has been recorded until now.
func (r *Recorder) snapshot() (State, []exchange, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now == nil {
		return State{}, nil, ErrNone
	}
	r.now.check()
	var all []exchange
	for _, x := range r.now.exchanges {
		c := *x
		c.body = x.body.copy()
		c.answerBody = x.answerBody.copy()
		all = append(all, c)
	}
	return r.now.State, all, nil
}

func (b *body) copy() *body {
	if b == nil {
		return &body{}
	}
	c := *b
	c.kept = bytes.Clone(b.kept)
	return &c
}

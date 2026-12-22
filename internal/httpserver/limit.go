package httpserver

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// Limit returns a listener that has at most total connections open, and each
// other computer at most each of them. Any more are closed at once. Without the
// second limit, one computer could keep everyone else out.
func Limit(l net.Listener, total, each int) net.Listener {
	return &limited{Listener: l, total: total, each: each, open: map[netip.Addr]int{}}
}

type limited struct {
	net.Listener
	total, each int

	mu    sync.Mutex
	count int
	open  map[netip.Addr]int
}

func (l *limited) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from := address(c)
		if l.take(from) {
			return &limitedConn{Conn: c, release: sync.OnceFunc(func() { l.leave(from) })}, nil
		}
		c.Close()
	}
}

func (l *limited) take(from netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	// A proxy on this computer brings everyone's connections.
	if l.count >= l.total || (l.open[from] >= l.each && !from.IsLoopback()) {
		return false
	}
	l.count++
	l.open[from]++
	return true
}

func (l *limited) leave(from netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.count--
	if l.open[from]--; l.open[from] <= 0 {
		delete(l.open, from)
	}
}

func address(c net.Conn) netip.Addr {
	at, _ := netip.ParseAddrPort(c.RemoteAddr().String())
	return at.Addr().Unmap()
}

type limitedConn struct {
	net.Conn
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.release()
	return err
}

// ReadFrom keeps what the connection itself is good at: on Linux, the system
// sends a file without it passing through here.
func (c *limitedConn) ReadFrom(r io.Reader) (int64, error) {
	if to, ok := c.Conn.(io.ReaderFrom); ok {
		return to.ReadFrom(r)
	}
	return io.Copy(struct{ io.Writer }{c.Conn}, r)
}

const (
	// bodyTimeout is how long a body may take to arrive, unless a handler sets
	// a deadline of its own.
	bodyTimeout = 30 * time.Second
	// strayBody is the most that's read of a body that nobody asked for.
	strayBody = 64 << 10
)

// timely gives a request's body a deadline. The server itself has none for it,
// and waits for the rest of a body even when the handler doesn't want it, so a
// request that never ends would hold its connection for ever.
func timely(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		control := http.NewResponseController(w)
		_ = control.SetReadDeadline(time.Now().Add(bodyTimeout))
		body := &timelyBody{r.Body, control}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			// It means nothing here. Get it out of the way, as the deadline would
			// end a film that's being sent.
			if n, err := io.CopyN(io.Discard, body, strayBody+1); n > strayBody || !errors.Is(err, io.EOF) {
				w.Header().Set("Connection", "close")
				http.Error(w, "There's a body that doesn't belong here.", http.StatusBadRequest)
				return
			}
		}
		r.Body = body
		next.ServeHTTP(w, r)
	})
}

type timelyBody struct {
	io.ReadCloser
	control *http.ResponseController
}

func (b *timelyBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		// Once everything has arrived, a deadline that passes would look as if
		// the client had gone.
		_ = b.control.SetReadDeadline(time.Time{})
	}
	return n, err
}

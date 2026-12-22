// Package subsonic lets music apps use the server, through the OpenSubsonic
// API at /rest/. It's part of the web listener, but nothing here works with the
// login of the web interface, and an app's password doesn't work anywhere else.
//
// See https://opensubsonic.netlify.app/docs/.
package subsonic

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const (
	// Prefix is where the API is.
	Prefix = "/rest/"
	// version is that of the Subsonic API that OpenSubsonic builds on.
	version = "1.16.1"

	maxForm     = 1 << 20 // enough for the IDs of the longest playlist
	formTimeout = 30 * time.Second
)

// Server answers music apps.
type Server struct {
	Store   *store.Store
	Apps    *auth.Apps
	Artwork *artwork.Cache
	// Convert is nil if converting is turned off.
	Convert *transcode.Manager
	// Uses records which files are being played. It may be nil.
	Uses *stream.Uses
	// Scanning reports whether a library is being read. It may be nil.
	Scanning func() bool
	Version  string // of this program
	Log      *slog.Logger

	// These tell browsers about a change, and may be nil.

	// Progress has what a user has played.
	Progress func(userID, itemID int64, p store.Progress)
	// Playlist has one that changed. everyone is set if others than its owner
	// could or can see it.
	Playlist func(p store.Playlist, everyone bool)
	// Stars means that a user gave or took stars, and Used that there's
	// something new to show about their app passwords.
	Stars, Used func(userID int64)

	mu      sync.Mutex
	open    map[*connection]bool
	slots   map[int64]chan int // for converting, for each app password
	playing []nowPlaying
}

// connection is a request that's being answered.
type connection struct {
	passwordID, userID int64
	cancel             context.CancelCauseFunc
}

var errDisconnected = errors.New("the app password was removed")

// Disconnect ends what an app is being sent. Call it once its password is gone.
func (s *Server) Disconnect(passwordID int64) {
	s.disconnect(func(c *connection) bool { return c.passwordID == passwordID })
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.slots, passwordID)
}

// DisconnectUser is Disconnect for all of a user's apps.
func (s *Server) DisconnectUser(userID int64) {
	s.disconnect(func(c *connection) bool { return c.userID == userID })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forgetPlaying(userID)
}

func (s *Server) disconnect(which func(*connection) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.open {
		if which(c) {
			c.cancel(errDisconnected)
		}
	}
}

// request is what an app asks for.
type request struct {
	*http.Request // without what was in its address, where the login is
	auth.App
	client string // what the app calls itself
	params url.Values
}

// method answers one kind of request. If it returns an error, it must not have
// sent anything. If both are nil, it has sent the answer itself.
type method func(s *Server, w http.ResponseWriter, r *request) (*response, error)

// Is reports whether a request is for this package. Some apps put a slash too
// many before the address.
func Is(r *http.Request) bool {
	return strings.HasPrefix("/"+strings.TrimLeft(r.URL.Path, "/"), Prefix)
}

// Name returns what may be logged of the address of a request. What an app puts
// in it can be anything, its password included.
func Name(r *http.Request) string {
	name := nameOf(r)
	if _, ok := methods[name]; !ok && name != extensionsMethod {
		return "(unknown)"
	}
	return name
}

func nameOf(r *http.Request) string {
	name := strings.TrimPrefix("/"+strings.TrimLeft(r.URL.Path, "/"), Prefix)
	return strings.TrimSuffix(name, ".view")
}

const extensionsMethod = "getOpenSubsonicExtensions"

// ServeHTTP answers a request that Is is true for.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	// Many apps are web pages in a frame of their own, so any page may ask.
	// None can do so with someone's login, as that's never in a cookie here.
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range, Retry-After")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Referrer-Policy", "no-referrer") // the login is in the address
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	case http.MethodOptions:
		h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST")
		h.Set("Access-Control-Allow-Headers", "Accept, Content-Type, Range")
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		h.Set("Allow", "GET, HEAD, OPTIONS, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	params, err := s.params(w, r)
	name := nameOf(r)
	encode := encoder(params.Get("f"))
	answer := func(a *response, err error) {
		if r.Context().Err() != nil {
			return // nobody is waiting for it
		}
		status := http.StatusOK
		if err != nil {
			status, a = s.explain(h, Name(r), err)
		}
		encode(w, status, s.finish(a))
	}
	if err != nil {
		answer(nil, err)
		return
	}
	if name == extensionsMethod { // which an app asks for to find out how to log in
		answer(s.extensions(), nil)
		return
	}
	do, ok := methods[name]
	if !ok {
		answer(nil, errNoMethod)
		return
	}
	app, err := s.logIn(r, params)
	if err != nil {
		answer(nil, err)
		return
	}
	if app.New && s.Used != nil {
		s.Used(app.User.ID)
	}

	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	c := &connection{app.PasswordID, app.User.ID, cancel}
	defer s.join(c)()
	// It may have been removed since the login, and before anyone could tell
	// that this is going on.
	if has, err := s.Store.HasAppPassword(ctx, app.PasswordID); err != nil || !has {
		answer(nil, errors.Join(err, auth.ErrAppLogin))
		return
	}
	defer cutOff(ctx, w)()

	// From here on nothing can give away the login by accident.
	client := auth.Printable(params.Get("c"))
	for _, secret := range []string{"p", "t", "s", "apiKey"} {
		params.Del(secret)
	}
	clean := r.WithContext(ctx)
	clean.URL, clean.RequestURI, clean.Form, clean.PostForm = &url.URL{Path: Prefix + name}, "", nil, nil
	a, err := do(s, w, &request{clean, app, client, params})
	if a != nil || err != nil {
		answer(a, err)
	}
}

// join notes that a request is being answered, until leave.
func (s *Server) join(c *connection) (leave func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = map[*connection]bool{}
	}
	s.open[c] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.open, c)
	}
}

// cutOff makes writing fail once ctx is cancelled, as writing to an app that's
// paused can wait for ever.
func cutOff(ctx context.Context, w http.ResponseWriter) (end func()) {
	control := http.NewResponseController(w)
	stop := context.AfterFunc(ctx, func() { _ = control.SetWriteDeadline(time.Now()) })
	return func() {
		if !stop() && context.Cause(ctx) != errDisconnected {
			_ = control.SetWriteDeadline(time.Time{})
		}
	}
}

// params returns everything in a request's address and form. An error never
// says what was in them.
func (s *Server) params(w http.ResponseWriter, r *http.Request) (url.Values, error) {
	// What can't be read is left out, and missed later if it's needed.
	params, _ := url.ParseQuery(r.URL.RawQuery)
	if r.Method != http.MethodPost {
		return params, nil
	}
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/x-www-form-urlencoded" {
		return params, nil
	}
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Now().Add(formTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil {
		return params, problem(codeGeneric, "That's too much, or it took too long.")
	}
	_ = control.SetReadDeadline(time.Time{}) // or it would cancel this request
	form, _ := url.ParseQuery(string(body))
	for name, values := range form {
		params[name] = append(params[name], values...)
	}
	return params, nil
}

// logIn finds out who an app is asking for.
func (s *Server) logIn(r *http.Request, params url.Values) (auth.App, error) {
	for _, name := range []string{"v", "c"} {
		if params.Get(name) == "" {
			return auth.App{}, missing(name)
		}
	}
	major, _, _ := strings.Cut(params.Get("v"), ".")
	if n, err := strconv.Atoi(major); err != nil || n < 1 {
		return auth.App{}, problem(codeClientTooOld, "The app has to use version 1 of the API.")
	} else if n > 1 {
		return auth.App{}, problem(codeServerTooOld, "This server only has version "+version+" of the API.")
	}

	l := auth.AppLogin{
		Name: params.Get("u"), Password: params.Get("p"), Token: params.Get("t"), Salt: params.Get("s"), Key: params.Get("apiKey"), App: params.Get("c"),
	}
	switch {
	case l.Key != "" && (l.Name != "" || l.Password != "" || l.Token != "" || l.Salt != ""),
		l.Password != "" && l.Token != "":
		return auth.App{}, problem(codeConflict, "The app sent more than one kind of login.")
	case l.Key != "":
	case l.Name == "":
		return auth.App{}, missing("u")
	case l.Password == "" && l.Token == "":
		return auth.App{}, missing("p")
	case l.Token != "" && l.Salt == "":
		return auth.App{}, missing("s")
	}
	l.Password = plainPassword(l.Password)
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return auth.App{}, err
	}
	return s.Apps.Login(r.Context(), from.Addr(), l)
}

// call runs f with whatever changed, if anyone wants to know.
func call[T any](f func(T), v T) {
	if f != nil {
		f(v)
	}
}

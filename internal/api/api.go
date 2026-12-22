// Package api is the web interface's JSON API.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/diagnostics"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/manage"
	"github.com/OMG-Software/OMGMedia/internal/online"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/session"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subsonic"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const (
	cookieName  = "omgmedia_session"
	maxBody     = 1 << 20
	maxLogin    = 4 << 10 // for whoever isn't logged in
	defaultPage = 100
	maxPage     = 500
	sendTimeout = time.Minute
)

// Server answers API requests.
type Server struct {
	Store     *store.Store
	Auth      *auth.Service
	Libraries *library.Manager
	Artwork   *artwork.Cache
	Events    *events.Hub
	// Renderers and Casts are for playing on other devices. Both are nil if
	// that's turned off.
	Renderers *renderer.Registry
	// Devices, Recorder and TurnAway are nil as well then. TurnAway ends what a
	// device is being sent.
	Devices  *device.Book
	Recorder *diagnostics.Recorder
	TurnAway func(netip.Addr)
	// Names are the server's own on the network, which are left out of what a
	// Recorder gives.
	Names []string
	Casts *session.Manager
	// Convert is for what a browser can't play as it is. It's nil if that's
	// not done.
	Convert *transcode.Manager
	// Online gets posters and album covers from the internet.
	Online *online.Manager
	// Copies has films that were converted beforehand. It's nil if there are
	// none, and none are made.
	Copies *prepared.Manager
	// Subtitles reads the text in and beside films.
	Subtitles *subtitle.Cache
	// Manage changes files and what's said about them.
	Manage *manage.Manager
	// Uses records which files are being played. It may be nil.
	Uses *stream.Uses
	// Apps manages the passwords of music apps, and Music answers the apps.
	// Without Music, there's nothing for them.
	Apps  *auth.Apps
	Music *subsonic.Server
	// Addresses returns where the server can be reached from elsewhere on the
	// network. It may be nil.
	Addresses func() []string
	Log       *slog.Logger
	// UI serves everything that isn't the API. It may be nil.
	UI http.Handler
	// Hosts are extra names the server may be reached by.
	Hosts []string
	// Stopping is closed when the server is shutting down, to end requests
	// that would otherwise last for ever.
	Stopping <-chan struct{}

	publishing sync.Mutex // so that an older list of sessions can't follow a newer one
}

// handler answers one request. If it returns an error it must not have
// written anything.
type handler func(w http.ResponseWriter, r *http.Request, session auth.Session) error

// Handler returns the API with all its protections in place.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	public := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				s.fail(w, r, err)
			}
		})
	}
	// Everything below needs a login, and most changes need an admin. With
	// guest access on, those for guests don't, but guestMay then has to know
	// what their IDs are of.
	route := func(role store.Role, pattern string, h handler) {
		public(pattern, func(w http.ResponseWriter, r *http.Request) error {
			session, err := s.allowed(w, r, role)
			if err != nil {
				return err
			}
			if isJSON(r) {
				// Someone could hold back the end of a request until they aren't
				// allowed to make it any more.
				if err := buffer(w, r); err != nil {
					return err
				}
				if session, err = s.allowed(w, r, role); err != nil {
					return err
				}
			}
			return h(w, r, session)
		})
	}
	const v1 = apiPath

	public("GET /healthz", s.health)
	public("GET "+v1+"/setup", s.setupState)
	public("POST "+v1+"/setup", s.setup)
	public("POST "+v1+"/login", s.login)
	public("POST "+v1+"/guest", s.beGuest)

	route(store.Viewer, "POST "+v1+"/logout", s.logout)
	route(store.Guest, "GET "+v1+"/me", s.me)
	route(store.Viewer, "PUT "+v1+"/me/password", s.changePassword)
	route(store.Viewer, "PUT "+v1+"/me/subtitles", s.setSubtitles)
	route(store.Viewer, "PUT "+v1+"/me/sound", s.setSound)
	route(store.Viewer, "GET "+v1+"/me/apps", s.apps)
	route(store.Viewer, "POST "+v1+"/me/apps", s.addApp)
	route(store.Viewer, "DELETE "+v1+"/me/apps/{id}", s.removeApp)
	route(store.Admin, "GET "+v1+"/guests", s.guests)
	route(store.Admin, "PUT "+v1+"/guests", s.setGuests)
	route(store.Admin, "GET "+v1+"/users", s.users)
	route(store.Admin, "POST "+v1+"/users", s.addUser)
	route(store.Admin, "PATCH "+v1+"/users/{id}", s.updateUser)
	route(store.Admin, "DELETE "+v1+"/users/{id}", s.deleteUser)

	route(store.Guest, "GET "+v1+"/libraries", s.libraries)
	route(store.Admin, "GET "+v1+"/folders", s.folders)
	route(store.Admin, "POST "+v1+"/libraries", s.addLibrary)
	route(store.Admin, "PATCH "+v1+"/libraries/{id}", s.updateLibrary)
	route(store.Admin, "DELETE "+v1+"/libraries/{id}", s.deleteLibrary)
	route(store.Admin, "POST "+v1+"/libraries/{id}/scan", s.scanLibrary)
	route(store.Admin, "GET "+v1+"/libraries/{id}/folders", s.libraryFolders)
	route(store.Guest, "GET "+v1+"/libraries/{id}/items", s.libraryItems)
	route(store.Guest, "GET "+v1+"/libraries/{id}/containers", s.libraryContainers)

	route(store.Guest, "GET "+v1+"/containers/{id}", s.container)
	route(store.Guest, "GET "+v1+"/containers/{id}/children", s.children)
	route(store.Guest, "GET "+v1+"/containers/{id}/artwork", s.containerArtwork)
	route(store.Viewer, "PUT "+v1+"/containers/{id}/star", s.starContainer)
	route(store.Guest, "GET "+v1+"/search", s.search)
	route(store.Guest, "GET "+v1+"/items/{id}", s.item)
	route(store.Guest, "GET "+v1+"/items/{id}/artwork", s.itemArtwork)
	route(store.Guest, "GET "+v1+"/items/{id}/stream", s.itemStream)
	route(store.Guest, "GET "+v1+"/items/{id}/prepared/{copy}", s.itemCopy)
	route(store.Guest, "GET "+v1+"/items/{id}/subtitles/{track}", s.subtitles)
	route(store.Guest, "POST "+v1+"/items/{id}/playback", s.playback)
	route(store.Viewer, "PUT "+v1+"/items/{id}/progress", s.setProgress)
	route(store.Guest, "PUT "+v1+"/items/{id}/playing", s.setPlaying)
	route(store.Viewer, "PUT "+v1+"/items/{id}/star", s.starItem)

	route(store.Admin, "GET "+v1+"/items/{id}/edits", s.edits)
	route(store.Admin, "PATCH "+v1+"/items/{id}", s.updateItem)
	route(store.Admin, "PUT "+v1+"/items/{id}/artwork", s.setItemArtwork)
	route(store.Admin, "DELETE "+v1+"/items/{id}/artwork", s.removeItemArtwork)
	route(store.Admin, "POST "+v1+"/items/{id}/move", s.moveItem)
	route(store.Admin, "DELETE "+v1+"/items/{id}", s.deleteItem)
	route(store.Admin, "POST "+v1+"/items/bulk", s.changeItems)
	route(store.Admin, "POST "+v1+"/items/{id}/prepared", s.makeCopy)
	route(store.Admin, "DELETE "+v1+"/items/{id}/prepared", s.deleteCopy)
	route(store.Admin, "GET "+v1+"/prepared", s.copies)
	route(store.Admin, "GET "+v1+"/prepared/{state}", s.copyList)
	route(store.Admin, "DELETE "+v1+"/prepared", s.deleteCopies)
	route(store.Admin, "GET "+v1+"/online", s.online)
	route(store.Admin, "PUT "+v1+"/online/key", s.setOnlineKey)
	route(store.Admin, "DELETE "+v1+"/online/key", s.removeOnlineKey)
	route(store.Admin, "POST "+v1+"/libraries/{id}/online", s.lookAgain)
	for what, container := range map[string]bool{"items": false, "containers": true} {
		route(store.Admin, "GET "+v1+"/"+what+"/{id}/online", onlineRoute(s.onlinePicture, container))
		route(store.Admin, "DELETE "+v1+"/"+what+"/{id}/online", onlineRoute(s.refusePicture, container))
		route(store.Admin, "POST "+v1+"/"+what+"/{id}/online", onlineRoute(s.findPicture, container))
	}
	route(store.Admin, "GET "+v1+"/trash", s.trash)
	route(store.Admin, "POST "+v1+"/trash/restore", s.restoreTrash)
	route(store.Admin, "POST "+v1+"/trash/delete", s.eraseTrash)
	route(store.Admin, "GET "+v1+"/uploads", s.uploads)
	route(store.Admin, "POST "+v1+"/uploads", s.startUpload)
	route(store.Admin, "GET "+v1+"/uploads/{id}", s.upload)
	route(store.Admin, "PUT "+v1+"/uploads/{id}", s.receiveUpload)
	route(store.Admin, "POST "+v1+"/uploads/{id}/finish", s.finishUpload)
	route(store.Admin, "DELETE "+v1+"/uploads/{id}", s.discardUpload)

	// A playlist can only be changed by the user it belongs to.
	route(store.Viewer, "GET "+v1+"/playlists", s.playlists)
	route(store.Viewer, "POST "+v1+"/playlists", s.addPlaylist)
	route(store.Viewer, "GET "+v1+"/playlists/{id}", s.playlist)
	route(store.Viewer, "PATCH "+v1+"/playlists/{id}", s.updatePlaylist)
	route(store.Viewer, "DELETE "+v1+"/playlists/{id}", s.deletePlaylist)
	route(store.Viewer, "GET "+v1+"/playlists/{id}/artwork", s.playlistArtwork)
	route(store.Viewer, "GET "+v1+"/playlists/{id}/items", s.playlistItems)
	route(store.Viewer, "POST "+v1+"/playlists/{id}/items", s.addToPlaylist)
	route(store.Viewer, "POST "+v1+"/playlists/{id}/remove", s.removeFromPlaylist)
	route(store.Viewer, "POST "+v1+"/playlists/{id}/move", s.moveInPlaylist)

	route(store.Guest, "GET "+v1+"/streams/{id}/{name}", s.stream)
	route(store.Guest, "DELETE "+v1+"/players/{player}", s.closePlayer)
	route(store.Admin, "GET "+v1+"/transcodes", s.transcodes)
	route(store.Admin, "DELETE "+v1+"/transcodes/{id}", s.stopTranscode)

	route(store.Viewer, "GET "+v1+"/renderers", s.renderers)
	route(store.Viewer, "PATCH "+v1+"/renderers/{id}", s.updateRenderer)
	route(store.Admin, "GET "+v1+"/devices", s.devices)
	route(store.Admin, "PATCH "+v1+"/devices/{id}", s.updateDevice)
	route(store.Admin, "DELETE "+v1+"/devices/{id}", s.forgetDevice)
	route(store.Admin, "POST "+v1+"/devices/{id}/recording", s.startRecording)
	route(store.Admin, "GET "+v1+"/profiles", s.profiles)
	route(store.Admin, "POST "+v1+"/profiles/reload", s.reloadProfiles)
	route(store.Admin, "POST "+v1+"/recording/stop", s.stopRecording)
	route(store.Admin, "GET "+v1+"/recording/bundle", s.bundle)
	route(store.Admin, "DELETE "+v1+"/recording", s.discardRecording)
	route(store.Viewer, "GET "+v1+"/cast/sessions", s.casts)
	route(store.Viewer, "POST "+v1+"/cast/sessions", s.startCast)
	route(store.Viewer, "GET "+v1+"/cast/sessions/{id}", s.cast)
	route(store.Viewer, "POST "+v1+"/cast/sessions/{id}/commands", s.commandCast)

	route(store.Guest, "GET "+v1+"/events", s.events)

	public("/api/", func(http.ResponseWriter, *http.Request) error { return store.ErrNotFound })
	if s.UI != nil {
		mux.Handle("/", s.UI)
	}
	return s.protect(mux)
}

// requestError is a problem with a request, explained to whoever sent it.
type requestError struct {
	status  int
	code    string // for programs, and never changes
	message string // for people
}

func (e *requestError) Error() string { return e.message }

func invalid(format string, args ...any) error {
	return &requestError{http.StatusBadRequest, "invalid", fmt.Sprintf(format, args...)}
}

// fail answers a request with an error.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // nobody is waiting for the answer
	}
	status, code, message := s.explain(w.Header(), r, err)
	type body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	send(w, status, map[string]body{"error": {code, message}})
}

// manageStatus has the HTTP status for each reason not to change something.
var manageStatus = map[manage.Kind]int{
	manage.Invalid: http.StatusBadRequest, manage.Taken: http.StatusConflict, manage.InUse: http.StatusConflict,
	manage.ReadOnly: http.StatusConflict, manage.Unavailable: http.StatusServiceUnavailable, manage.Changed: http.StatusConflict,
	manage.NoSpace: http.StatusInsufficientStorage, manage.TooLarge: http.StatusRequestEntityTooLarge, manage.Offset: http.StatusConflict,
}

// explain puts an error into words, and logs it if it's our fault. Any headers
// that belong with it go in h, which may be nil.
func (s *Server) explain(h http.Header, r *http.Request, err error) (status int, code, message string) {
	if h == nil {
		h = http.Header{}
	}
	status, code, message = http.StatusInternalServerError, "internal", "Something went wrong. The server's log has details."
	reqErr, isRequest := errors.AsType[*requestError](err)
	invalidErr, isInvalid := errors.AsType[auth.InvalidError](err)
	wait, isWait := errors.AsType[auth.WaitError](err)
	unsupported, isUnsupported := errors.AsType[*session.UnsupportedError](err)
	failed, isDevice := errors.AsType[*session.DeviceError](err)
	conversion, isConversion := errors.AsType[*transcode.FailedError](err)
	change, isChange := errors.AsType[*manage.Error](err)
	aboutKey, isKey := errors.AsType[online.KeyError](err)
	aboutCopy, isCopy := errors.AsType[*prepared.Error](err)
	_, isTooLarge := errors.AsType[*http.MaxBytesError](err)
	switch {
	case isRequest:
		status, code, message = reqErr.status, reqErr.code, reqErr.message
	case isChange:
		status, code, message = manageStatus[change.Kind], string(change.Kind), change.Message
		if err != error(change) { // there's more to it, which isn't for everyone's eyes
			s.Log.Info("couldn't change something", "path", r.URL.Path, "error", err)
		}
	case isCopy:
		status, code, message = http.StatusConflict, "prepared", aboutCopy.Message
		if err == prepared.ErrInUse {
			code = "in_use"
		}
	case isKey:
		status, code, message = http.StatusBadRequest, "key", aboutKey.Error()
	case errors.Is(err, store.ErrFull):
		status, code, message = http.StatusConflict, "full", "A playlist can't hold more than 10,000 things."
	case isInvalid:
		status, code, message = http.StatusBadRequest, "invalid", invalidErr.Error()
	case isWait:
		seconds := int(math.Ceil(wait.Wait.Seconds()))
		h.Set("Retry-After", strconv.Itoa(seconds))
		status, code = http.StatusTooManyRequests, "too_many_attempts"
		message = fmt.Sprintf("Too many attempts. Try again in %d seconds.", seconds)
	case isTooLarge:
		status, code, message = http.StatusRequestEntityTooLarge, "too_large", "The request is too large."
	case errors.Is(err, auth.ErrNoSession):
		status, code, message = http.StatusUnauthorized, "not_logged_in", "Please log in."
	case errors.Is(err, auth.ErrLogin):
		status, code, message = http.StatusUnauthorized, "wrong_login", "The name or password is wrong."
	case errors.Is(err, store.ErrSetUp):
		status, code, message = http.StatusConflict, "already_set_up", "The server has already been set up."
	case errors.Is(err, store.ErrExists):
		status, code, message = http.StatusConflict, "exists", "That already exists."
	case errors.Is(err, store.ErrLastAdmin):
		status, code, message = http.StatusConflict, "last_admin", "There must be at least one admin."
	case isUnsupported:
		status, code, message = http.StatusConflict, "unsupported", unsupported.Error()+"."
	case isDevice:
		status, code, message = http.StatusBadGateway, "device", failed.Error()+"."
		s.Log.Info("a device didn't do as it was told", "device", failed.Name, "error", failed.Err)
	case isConversion:
		status, code, message = http.StatusConflict, "not_converted", "This has to be converted to play here, and that failed. The server's log has details."
		s.Log.Info("couldn't convert something for a browser", "path", r.URL.Path, "error", conversion.Err)
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = http.StatusServiceUnavailable, "too_slow", "This has to be converted to play here, and that takes too long."
	case errors.Is(err, transcode.ErrBusy):
		h.Set("Retry-After", "60")
		status, code, message = http.StatusServiceUnavailable, "busy", "This has to be converted to play here, and the server is busy converting other things. Try again later."
	case errors.Is(err, transcode.ErrStopped):
		status, code, message = http.StatusGone, "stopped", "An admin stopped this from being converted. Try again in a minute."
	case errors.Is(err, transcode.ErrNotFound):
		status, code, message = http.StatusNotFound, "ended", "That has already ended."
	case errors.Is(err, session.ErrPhoto):
		status, code, message = http.StatusConflict, "unsupported", "Photos can't be played on another device yet."
	case errors.Is(err, session.ErrNoRenderer):
		status, code, message = http.StatusNotFound, "no_renderer", "That device isn't there any more."
	case errors.Is(err, session.ErrBlocked):
		status, code, message = http.StatusConflict, "blocked", "An admin has blocked that device."
	case errors.Is(err, device.ErrUnknown):
		status, code, message = http.StatusNotFound, "not_found", "That device isn't known any more."
	case errors.Is(err, diagnostics.ErrNone):
		status, code, message = http.StatusNotFound, "not_found", "Nothing has been recorded."
	case errors.Is(err, session.ErrNotFound):
		status, code, message = http.StatusNotFound, "ended", "That has already ended."
	case errors.Is(err, session.ErrNoNeighbour):
		status, code, message = http.StatusConflict, "no_more", "There's nothing more to play."
	case errors.Is(err, session.ErrReplaced):
		status, code, message = http.StatusConflict, "replaced", "Something else was started on that device."
	case errors.Is(err, session.ErrNoSubtitle):
		status, code, message = http.StatusConflict, "no_subtitles", "Those subtitles aren't there any more."
	case errors.Is(err, session.ErrNoSound):
		status, code, message = http.StatusConflict, "no_sound", "That sound track isn't there any more."
	case errors.Is(err, subtitle.ErrNothing):
		status, code, message = http.StatusConflict, "no_subtitles", "Those subtitles can't be read."
	case errors.Is(err, session.ErrStopping), errors.Is(err, transcode.ErrStopping), errors.Is(err, subtitle.ErrStopping):
		status, code, message = http.StatusServiceUnavailable, "starting", "The server is starting or stopping. Try again in a moment."
	case errors.Is(err, session.ErrList):
		status, code, message = http.StatusBadRequest, "invalid", "That isn't a list to play from."
	case errors.Is(err, store.ErrNotFound), errors.Is(err, artwork.ErrNone), errors.Is(err, stream.ErrGone):
		status, code, message = http.StatusNotFound, "not_found", "There's nothing here."
	default:
		s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	}
	return status, code, message
}

// send answers with JSON.
func send(w http.ResponseWriter, status int, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	// Someone who doesn't read the answer would keep it in memory.
	control := http.NewResponseController(w)
	_ = control.SetWriteDeadline(time.Now().Add(sendTimeout))
	defer func() { _ = control.SetWriteDeadline(time.Time{}) }() // or it could cut off a film later
	w.WriteHeader(status)
	_, _ = w.Write(data) // if this fails, there's nobody to tell
	_ = control.Flush()
	return nil
}

func done(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// receive reads a JSON request. Unknown fields are refused, as they're
// usually mistakes.
func receive(w http.ResponseWriter, r *http.Request, into any) error {
	// Requiring this also means that a plain HTML form can't send one.
	if !isJSON(r) {
		return &requestError{http.StatusUnsupportedMediaType, "not_json", "Send JSON, with the Content-Type application/json."}
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	err := d.Decode(into)
	if err == nil && d.Decode(new(any)) != io.EOF {
		return invalid("There's something after the end of the JSON.")
	}
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); err != nil && !tooLarge {
		return invalid("The JSON isn't right: %v", err)
	}
	return err
}

func isJSON(r *http.Request) bool {
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && t == "application/json"
}

// buffer reads the whole body of a request, so that nothing has to wait for it
// any more.
func buffer(w http.ResponseWriter, r *http.Request) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		w.Header().Set("Connection", "close")
		return &requestError{http.StatusRequestTimeout, "too_slow", "The request took too long to arrive."}
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return err
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, store.ErrNotFound
	}
	return id, nil
}

// page reads offset and limit.
func page(r *http.Request) (store.Page, error) {
	p := store.Page{Limit: defaultPage}
	for name, field := range map[string]*int{"offset": &p.Offset, "limit": &p.Limit} {
		text := r.URL.Query().Get(name)
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 || (name == "limit" && (n == 0 || n > maxPage)) {
			return p, invalid("%s isn't a valid %s. The limit can be from 1 to %d.", text, name, maxPage)
		}
		*field = n
	}
	return p, nil
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.Ping(r.Context()); err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string]string{"status": "ok"})
}

// allowed finds who is making a request, and checks that they may.
func (s *Server) allowed(w http.ResponseWriter, r *http.Request, role store.Role) (auth.Session, error) {
	session, err := s.session(w, r)
	switch {
	case err != nil:
	case session.Guest():
		if role != store.Guest {
			err = auth.ErrNoSession
		} else {
			err = s.guestMay(r)
		}
	case role == store.Admin && session.User.Role != store.Admin:
		err = &requestError{http.StatusForbidden, "admin_only", "Only an admin can do that."}
	}
	return session, err
}

// session finds who is making a request. Someone whose login has run out isn't
// made a guest unasked, as they'd wonder where everything went.
func (s *Server) session(w http.ResponseWriter, r *http.Request) (auth.Session, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return s.Auth.Guest(r.Context())
	}
	session, err := s.Auth.Session(r.Context(), cookie.Value)
	if err == nil && session.Extended {
		setCookie(w, r, cookie.Value, auth.SessionLength)
	}
	return session, err
}

func setCookie(w http.ResponseWriter, r *http.Request, token string, age time.Duration) {
	c := &http.Cookie{
		Name: cookieName, Value: token, Path: "/", MaxAge: int(age.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c) // NOSONAR: Secure is set with HTTPS; without it, no browser would send the cookie back
}

func clientAddr(r *http.Request) netip.Addr {
	addr, _ := netip.ParseAddrPort(r.RemoteAddr)
	return addr.Addr().Unmap()
}

// stopping returns a channel that ends handlers that would last for ever.
func (s *Server) stopping(ctx context.Context) <-chan struct{} {
	if s.Stopping == nil {
		return ctx.Done()
	}
	return s.Stopping
}

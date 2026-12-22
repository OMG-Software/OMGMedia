package subsonic

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

// Error codes, as the API has them.
const (
	codeGeneric      = 0
	codeMissing      = 10
	codeClientTooOld = 20
	codeServerTooOld = 30
	codeWrongLogin   = 40
	codeConflict     = 43
	codeWrongKey     = 44
	codeForbidden    = 50
	codeNotFound     = 70
)

// apiError is a problem with a request, explained to whoever uses the app.
type apiError struct {
	Code    int    `xml:"code,attr" json:"code"`
	Message string `xml:"message,attr" json:"message"`
}

func (e *apiError) Error() string { return e.Message }

func problem(code int, message string) error { return &apiError{code, message} }

func missing(name string) error {
	return problem(codeMissing, "The parameter "+name+" is missing, or isn't right.")
}

var (
	errNoMethod  = problem(codeGeneric, "This server doesn't have that part of the API.")
	errForbidden = problem(codeForbidden, "Only its owner can do that.")
)

// explain puts an error into words, and logs it if it's our fault. What's
// logged can't have anything in it that the app sent.
func (s *Server) explain(h http.Header, name string, err error) (int, *response) {
	say := func(code int, message string) *response { return &response{Error: &apiError{code, message}} }
	wait, waiting := errors.AsType[auth.WaitError](err)
	e, ok := errors.AsType[*apiError](err)
	conversion, isConversion := errors.AsType[*transcode.FailedError](err)
	switch {
	case err == errNoMethod:
		return http.StatusNotFound, &response{Error: e}
	case ok:
		return http.StatusOK, &response{Error: e}
	case waiting:
		h.Set("Retry-After", strconv.Itoa(int(wait.Wait.Seconds())+1))
		return http.StatusOK, say(codeGeneric, "There were too many wrong logins from this address. Wait a minute, and try again.")
	case errors.Is(err, auth.ErrAppLogin):
		return http.StatusOK, say(codeWrongLogin, "Wrong name or app password. Make an app password in OMGMedia's settings, as your own password doesn't work here.")
	case errors.Is(err, auth.ErrAppKey):
		return http.StatusOK, say(codeWrongKey, "That API key doesn't work. Make an app password in OMGMedia's settings.")
	case errors.Is(err, store.ErrFull):
		return http.StatusOK, say(codeGeneric, "That's more than a list can hold.")
	case errors.Is(err, store.ErrNotFound), errors.Is(err, artwork.ErrNone), errors.Is(err, stream.ErrGone):
		return http.StatusOK, say(codeNotFound, "There's nothing here.")
	case errors.Is(err, transcode.ErrBusy), errors.Is(err, transcode.ErrStopped), errors.Is(err, transcode.ErrStopping),
		errors.Is(err, transcode.ErrNotFound), errors.Is(err, context.DeadlineExceeded):
		// So that a player doesn't take the answer for music.
		h.Set("Retry-After", "30")
		return http.StatusServiceUnavailable, say(codeGeneric, "The server is busy converting other things. Try again later.")
	case isConversion:
		s.Log.Info("couldn't convert something for a music app", "error", conversion.Err)
		return http.StatusInternalServerError, say(codeGeneric, "This couldn't be converted.")
	}
	s.Log.Error("a request from a music app failed", "request", name, "error", err)
	return http.StatusOK, say(codeGeneric, "Something went wrong. The server's log has details.")
}

// response is an answer in the form that both XML and JSON are made from. Only
// one of the lower fields is set.
type response struct {
	XMLName       xml.Name `xml:"http://subsonic.org/restapi subsonic-response" json:"-"`
	Status        string   `xml:"status,attr" json:"status"`
	Version       string   `xml:"version,attr" json:"version"`
	Type          string   `xml:"type,attr" json:"type"`
	ServerVersion string   `xml:"serverVersion,attr" json:"serverVersion"`
	OpenSubsonic  bool     `xml:"openSubsonic,attr" json:"openSubsonic"`

	Error                  *apiError       `xml:"error" json:"error,omitempty"`
	OpenSubsonicExtensions []extension     `xml:"openSubsonicExtensions" json:"openSubsonicExtensions,omitempty"`
	License                *license        `xml:"license" json:"license,omitempty"`
	TokenInfo              *tokenInfo      `xml:"tokenInfo" json:"tokenInfo,omitempty"`
	User                   *user           `xml:"user" json:"user,omitempty"`
	MusicFolders           *musicFolders   `xml:"musicFolders" json:"musicFolders,omitempty"`
	Indexes                *indexes        `xml:"indexes" json:"indexes,omitempty"`
	Directory              *directory      `xml:"directory" json:"directory,omitempty"`
	Genres                 *genres         `xml:"genres" json:"genres,omitempty"`
	Artists                *artists        `xml:"artists" json:"artists,omitempty"`
	Artist                 *artist         `xml:"artist" json:"artist,omitempty"`
	Album                  *album          `xml:"album" json:"album,omitempty"`
	Song                   *child          `xml:"song" json:"song,omitempty"`
	AlbumList              *albumList      `xml:"albumList" json:"albumList,omitempty"`
	AlbumList2             *albumList2     `xml:"albumList2" json:"albumList2,omitempty"`
	RandomSongs            *songs          `xml:"randomSongs" json:"randomSongs,omitempty"`
	SongsByGenre           *songs          `xml:"songsByGenre" json:"songsByGenre,omitempty"`
	NowPlaying             *nowPlayingList `xml:"nowPlaying" json:"nowPlaying,omitempty"`
	Starred                *found          `xml:"starred" json:"starred,omitempty"`
	Starred2               *found2         `xml:"starred2" json:"starred2,omitempty"`
	SearchResult2          *found          `xml:"searchResult2" json:"searchResult2,omitempty"`
	SearchResult3          *found2         `xml:"searchResult3" json:"searchResult3,omitempty"`
	Playlists              *playlists      `xml:"playlists" json:"playlists,omitempty"`
	Playlist               *playlist       `xml:"playlist" json:"playlist,omitempty"`
	PlayQueue              *playQueue      `xml:"playQueue" json:"playQueue,omitempty"`
	PlayQueueByIndex       *playQueue      `xml:"playQueueByIndex" json:"playQueueByIndex,omitempty"`
	ScanStatus             *scanStatus     `xml:"scanStatus" json:"scanStatus,omitempty"`

	// What we have nothing for. Apps ask anyway, and some show an error if
	// there's no such thing.
	ArtistInfo            *nothing `xml:"artistInfo" json:"artistInfo,omitempty"`
	ArtistInfo2           *nothing `xml:"artistInfo2" json:"artistInfo2,omitempty"`
	AlbumInfo             *nothing `xml:"albumInfo" json:"albumInfo,omitempty"`
	SimilarSongs          *nothing `xml:"similarSongs" json:"similarSongs,omitempty"`
	SimilarSongs2         *nothing `xml:"similarSongs2" json:"similarSongs2,omitempty"`
	TopSongs              *nothing `xml:"topSongs" json:"topSongs,omitempty"`
	Videos                *nothing `xml:"videos" json:"videos,omitempty"`
	Lyrics                *nothing `xml:"lyrics" json:"lyrics,omitempty"`
	Bookmarks             *nothing `xml:"bookmarks" json:"bookmarks,omitempty"`
	Podcasts              *nothing `xml:"podcasts" json:"podcasts,omitempty"`
	NewestPodcasts        *nothing `xml:"newestPodcasts" json:"newestPodcasts,omitempty"`
	InternetRadioStations *nothing `xml:"internetRadioStations" json:"internetRadioStations,omitempty"`
	Shares                *nothing `xml:"shares" json:"shares,omitempty"`
}

type nothing struct{}

// finish adds what every answer has.
func (s *Server) finish(a *response) *response {
	a.Status, a.Version, a.Type, a.ServerVersion, a.OpenSubsonic = "ok", version, "OMGMedia", s.Version, true
	if a.Error != nil {
		a.Status = "failed"
	}
	return a
}

// encoder returns what writes an answer in the format that an app asked for.
// There's no JSONP: running what a server says as a program is a risk that
// nobody has to take, as any page may read the answer.
func encoder(format string) func(w http.ResponseWriter, status int, a *response) {
	encode, contentType := toXML, "text/xml; charset=utf-8"
	if format == "json" {
		encode, contentType = toJSON, "application/json"
	}
	return func(w http.ResponseWriter, status int, a *response) {
		data, err := encode(a)
		if err != nil {
			http.Error(w, "this can't be written down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(status)
		_, _ = w.Write(data) // if this fails, there's nobody to tell
	}
}

func toXML(a *response) ([]byte, error) {
	data, err := xml.Marshal(a)
	return append([]byte(xml.Header), data...), err
}

func toJSON(a *response) ([]byte, error) {
	return json.Marshal(map[string]*response{"subsonic-response": a})
}

// at is a time as the API writes it, or "" for never.
func at(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// plainPassword undoes the encoding that some apps use for passwords. It hides
// nothing.
func plainPassword(p string) string {
	if coded, ok := strings.CutPrefix(p, "enc:"); ok {
		if data, err := hex.DecodeString(coded); err == nil {
			return string(data)
		}
	}
	return p
}

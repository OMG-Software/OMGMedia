package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

type libraryJSON struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	Kind        media.LibraryKind `json:"kind"`
	DLNAVisible bool              `json:"dlna_visible"`
	Items       int               `json:"items"`

	// Only admins are told these.
	Root       string `json:"root,omitempty"`
	Missing    *int   `json:"missing,omitempty"`
	Unreadable *int   `json:"unreadable,omitempty"`
}

func (s *Server) toLibrary(ctx context.Context, l store.Library, admin bool) (libraryJSON, error) {
	counts, err := s.Store.Counts(ctx, l.ID)
	out := libraryJSON{ID: l.ID, Name: l.Name, Kind: l.Kind, DLNAVisible: l.DLNAVisible, Items: counts.Items}
	if admin {
		out.Root, out.Missing, out.Unreadable = strings.ToValidUTF8(l.Root, "\uFFFD"), &counts.Missing, &counts.Unreadable
	}
	return out, err
}

func (s *Server) libraries(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	libs, err := s.Store.Libraries(r.Context())
	if err != nil {
		return err
	}
	out := make([]libraryJSON, len(libs))
	for i, l := range libs {
		if out[i], err = s.toLibrary(r.Context(), l, session.User.Role == store.Admin); err != nil {
			return err
		}
	}
	return send(w, http.StatusOK, map[string][]libraryJSON{"libraries": out})
}

func (s *Server) addLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	var in struct {
		Name        string            `json:"name"`
		Kind        media.LibraryKind `json:"kind"`
		Root        string            `json:"root"`
		DLNAVisible *bool             `json:"dlna_visible"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.DLNAVisible == nil {
		return invalid("Say whether every device on the network may see it, with dlna_visible.")
	}
	lib, err := library.New(in.Name, in.Kind, in.Root, *in.DLNAVisible)
	if err != nil {
		return invalid("%v", err)
	}
	if lib, err = s.Store.AddLibrary(r.Context(), lib); err != nil {
		return err
	}
	s.Libraries.Start(lib)
	out, err := s.toLibrary(r.Context(), lib, true)
	if err != nil {
		return err
	}
	return send(w, http.StatusCreated, out)
}

// folders lists the folders inside one on the server, for choosing a library's.
func (s *Server) folders(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	path, names, err := library.Folders(r.URL.Query().Get("path"))
	if err != nil {
		return invalid("That folder can't be opened: %v", err)
	}
	type folderJSON struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	out := struct {
		Path    string       `json:"path"`
		Parent  string       `json:"parent,omitempty"` // left out at the top
		Folders []folderJSON `json:"folders"`
	}{Path: path, Folders: convert(names, func(n string) folderJSON { return folderJSON{n, filepath.Join(path, n)} })}
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	return send(w, http.StatusOK, out)
}

func (s *Server) library(r *http.Request) (store.Library, error) {
	id, err := pathID(r)
	if err != nil {
		return store.Library{}, err
	}
	return s.Store.Library(r.Context(), id)
}

func (s *Server) updateLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	var in struct {
		Name        *string `json:"name"`
		DLNAVisible *bool   `json:"dlna_visible"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Name != nil {
		if lib.Name = strings.TrimSpace(*in.Name); lib.Name == "" {
			return invalid("The name can't be empty.")
		}
	}
	if in.DLNAVisible != nil {
		lib.DLNAVisible = *in.DLNAVisible
	}
	if err := s.Store.UpdateLibrary(r.Context(), lib); err != nil {
		return err
	}
	out, err := s.toLibrary(r.Context(), lib, true)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, out)
}

// deleteLibrary forgets a library. It never touches the files.
func (s *Server) deleteLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	s.Libraries.Stop(lib.ID)
	// Having stopped it, finish even if the browser goes away.
	if err := s.Store.DeleteLibrary(context.WithoutCancel(r.Context()), lib.ID); err != nil {
		s.Libraries.Start(lib)
		return err
	}
	s.Log.Info("library removed", "library", lib.Name)
	return done(w)
}

func (s *Server) scanLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	if !s.Libraries.Scan(lib.ID) {
		return &requestError{http.StatusServiceUnavailable, "starting", "The server is still starting. Try again in a moment."}
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

type containerJSON struct {
	ID        int64               `json:"id"`
	LibraryID int64               `json:"library_id"`
	ParentID  int64               `json:"parent_id,omitempty"`
	Kind      store.ContainerKind `json:"kind"`
	Title     string              `json:"title"`

	ParentTitle string `json:"parent_title,omitempty"`
}

func toContainer(c store.Container) containerJSON {
	return containerJSON{c.ID, c.LibraryID, c.ParentID, c.Kind, c.Title, c.ParentTitle}
}

type progressJSON struct {
	Position  float64 `json:"position"` // seconds
	Completed bool    `json:"completed"`
}

func toProgress(p store.Progress) progressJSON {
	return progressJSON{p.Position.Seconds(), p.Completed}
}

type itemJSON struct {
	ID          int64         `json:"id"`
	LibraryID   int64         `json:"library_id"`
	Kind        media.Kind    `json:"kind"`
	Title       string        `json:"title"`
	Artist      string        `json:"artist,omitempty"`
	AlbumArtist string        `json:"album_artist,omitempty"`
	Album       string        `json:"album,omitempty"`
	Disc        int           `json:"disc,omitempty"`
	Track       int           `json:"track,omitempty"`
	Series      string        `json:"series,omitempty"`
	Season      *int          `json:"season,omitempty"`
	Episode     *int          `json:"episode,omitempty"`
	Year        int           `json:"year,omitempty"`
	Taken       string        `json:"taken,omitempty"`    // local time at the camera
	Duration    float64       `json:"duration,omitempty"` // seconds
	Progress    *progressJSON `json:"progress,omitempty"`
}

// toItems converts items, adding the user's progress with each.
func (s *Server) toItems(ctx context.Context, userID int64, items []store.Item) ([]itemJSON, error) {
	ids := convert(items, func(i store.Item) int64 { return i.ID })
	progress, err := s.Store.Progress(ctx, userID, ids)
	return convert(items, func(i store.Item) itemJSON {
		out := itemJSON{
			ID: i.ID, LibraryID: i.LibraryID, Kind: i.Kind, Title: i.Title, Artist: i.Artist, AlbumArtist: i.AlbumArtist,
			Album: i.Album, Disc: i.Disc, Track: i.Track, Series: i.Series, Season: i.Season, Episode: i.Episode,
			Year: i.Year, Duration: i.Duration.Seconds(),
		}
		if !i.Taken.IsZero() {
			out.Taken = i.Taken.Format("2006-01-02T15:04:05")
		}
		if p, ok := progress[i.ID]; ok {
			j := toProgress(p)
			out.Progress = &j
		}
		return out
	}), err
}

// listJSON is one page of a list. Containers come before items.
type listJSON struct {
	Containers []containerJSON `json:"containers"`
	Items      []itemJSON      `json:"items"`
	Total      int             `json:"total"` // of both, on every page
}

func (s *Server) sendList(w http.ResponseWriter, r *http.Request, session auth.Session, containers []store.Container, items []store.Item, total int) error {
	converted, err := s.toItems(r.Context(), session.User.ID, items)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, listJSON{convert(containers, toContainer), converted, total})
}

func (s *Server) libraryItems(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	p, err := page(r)
	if err != nil {
		return err
	}
	items, total, err := s.Store.Items(r.Context(), lib.ID, p)
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, nil, items, total)
}

func (s *Server) libraryContainers(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	p, err := page(r)
	if err != nil {
		return err
	}
	kind := store.ContainerKind(r.URL.Query().Get("kind"))
	switch kind {
	case store.Folder, store.Artist, store.Album, store.Series, store.Season, store.Year, store.Month:
	default:
		return invalid("Choose a kind: folder, artist, album, series, season, year or month.")
	}
	containers, err := s.Store.Containers(r.Context(), lib.ID, kind, p)
	if err != nil {
		return err
	}
	total, err := s.Store.CountContainers(r.Context(), lib.ID, kind)
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, containers, nil, total)
}

func (s *Server) container(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	c, err := s.Store.Container(r.Context(), id)
	if err != nil {
		return err
	}
	above, err := s.Store.Ancestors(r.Context(), id)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, struct {
		containerJSON
		Ancestors []containerJSON `json:"ancestors"` // outermost first
	}{toContainer(c), convert(above, toContainer)})
}

func (s *Server) children(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	p, err := page(r)
	if err != nil {
		return err
	}
	l, err := s.Store.Browse(r.Context(), id, p)
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, l.Containers, l.Items, l.Total)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	p, err := page(r)
	if err != nil {
		return err
	}
	text := r.URL.Query().Get("q")
	if len(text) > 200 {
		return invalid("That's too long to search for.")
	}
	items, err := s.Store.Search(r.Context(), text, p)
	if err != nil {
		return err
	}
	total, err := s.Store.CountSearch(r.Context(), text)
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, nil, items, total)
}

// fileJSON describes the file behind an item.
type fileJSON struct {
	Container string         `json:"container"`
	Size      int64          `json:"size"`
	Path      string         `json:"path,omitempty"` // only for admins
	Streams   []media.Stream `json:"streams"`
}

// itemFile finds the file to play for the item in a request.
func (s *Server) itemFile(r *http.Request) (store.Library, store.File, *media.Info, error) {
	id, err := pathID(r)
	if err != nil {
		return store.Library{}, store.File{}, nil, err
	}
	return s.fileOf(r.Context(), id)
}

func (s *Server) fileOf(ctx context.Context, itemID int64) (store.Library, store.File, *media.Info, error) {
	f, info, err := s.Store.ItemFile(ctx, itemID)
	if err != nil {
		return store.Library{}, store.File{}, nil, err
	}
	lib, err := s.Store.Library(ctx, f.LibraryID)
	return lib, f, info, err
}

func (s *Server) item(w http.ResponseWriter, r *http.Request, session auth.Session) error {
	_, f, info, err := s.itemFile(r)
	if err != nil {
		return err
	}
	i, err := s.Store.Item(r.Context(), f.ItemID)
	if err != nil {
		return err
	}
	items, err := s.toItems(r.Context(), session.User.ID, []store.Item{i})
	if err != nil {
		return err
	}
	file := fileJSON{Container: media.Container(f.Path, info), Size: f.Size, Streams: info.Streams}
	if session.User.Role == store.Admin {
		file.Path = strings.ToValidUTF8(f.Path, "\uFFFD")
	}
	return send(w, http.StatusOK, struct {
		itemJSON
		File fileJSON `json:"file"`
	}{items[0], file})
}

func (s *Server) itemArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	return s.sendArtwork(w, r, id)
}

// containerArtwork uses the picture of something inside.
func (s *Server) containerArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	items, err := s.Store.Representatives(r.Context(), id)
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := s.sendArtwork(w, r, item); !errors.Is(err, artwork.ErrNone) {
			return err
		}
	}
	return artwork.ErrNone
}

// sendArtwork answers with an item's picture, in the size asked for.
func (s *Server) sendArtwork(w http.ResponseWriter, r *http.Request, itemID int64) error {
	sizes := map[string]artwork.Size{
		"": artwork.Small, "thumbnail": artwork.Thumbnail, "small": artwork.Small, "medium": artwork.Medium,
	}
	size, ok := sizes[r.URL.Query().Get("size")]
	if !ok {
		return invalid("The size must be thumbnail, small or medium.")
	}
	lib, f, info, err := s.fileOf(r.Context(), itemID)
	if err != nil {
		return err
	}
	full := func(name string) string {
		if name == "" {
			return ""
		}
		return filepath.Join(lib.Root, filepath.FromSlash(name))
	}
	src, err := artwork.Find(media.KindOf(f.Path), full(f.Path), f.Fingerprint, full(f.Sidecar), info)
	if err != nil {
		return err
	}
	path, err := s.Artwork.Get(r.Context(), src, size)
	if err != nil {
		return err
	}
	picture, err := os.Open(path)
	if err != nil {
		return err
	}
	defer picture.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "private, no-cache") // keep it, but check it's still right
	h.Set("ETag", `"`+strings.TrimSuffix(filepath.Base(path), ".jpg")+`"`)
	http.ServeContent(w, r, "", time.Time{}, picture)
	return nil
}

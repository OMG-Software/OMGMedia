package api

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

type libraryJSON struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	Kind        media.LibraryKind `json:"kind"`
	DLNAVisible bool              `json:"dlna_visible"`
	Writable    bool              `json:"writable"` // whether its files can be changed
	Items       int               `json:"items"`
	Prepare     store.PrepareMode `json:"prepare"` // which films get a copy by themselves
	Public      bool              `json:"public"`  // whether guests may see it, while guest access is on

	OnlinePictures bool `json:"online_pictures"` // whether it gets posters or album covers from the internet

	// Only admins are told these.
	Root       string `json:"root,omitempty"`
	Missing    *int   `json:"missing,omitempty"`
	Unreadable *int   `json:"unreadable,omitempty"`
}

func (s *Server) toLibrary(ctx context.Context, l store.Library, admin bool) (libraryJSON, error) {
	counts, err := s.Store.Counts(ctx, l.ID)
	out := libraryJSON{ID: l.ID, Name: l.Name, Kind: l.Kind, DLNAVisible: l.DLNAVisible, Writable: l.Writable, Items: counts.Items, Prepare: l.Prepare, Public: l.Public, OnlinePictures: l.OnlinePictures}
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
	if session.Guest() {
		libs = slices.DeleteFunc(libs, func(l store.Library) bool { return !l.Public })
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
		// Prepare says which films get a copy that common devices can play. Left
		// out, it's those that had to be converted when someone played them.
		Prepare store.PrepareMode `json:"prepare"`
		// Public lets guests see it, while guest access is on.
		Public bool `json:"public"`
		// OnlinePictures gets posters or album covers from the internet, which
		// sends titles there.
		OnlinePictures bool `json:"online_pictures"`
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
	if err := s.clash(lib.Root); err != nil {
		return err
	}
	if in.OnlinePictures && lib.Kind == media.Photos {
		return invalid(noPhotosOnline)
	}
	lib.Public, lib.OnlinePictures = in.Public, in.OnlinePictures
	if lib.Prepare = in.Prepare; lib.Prepare != "" {
		if err := checkPrepare(lib.Prepare); err != nil {
			return err
		}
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

func checkPrepare(m store.PrepareMode) error {
	switch m {
	case store.PrepareOff, store.PreparePlayed, store.PrepareAll:
		return nil
	}
	return invalid("prepare must be off, played or all.")
}

func (s *Server) updateLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	var in struct {
		Name        *string `json:"name"`
		DLNAVisible *bool   `json:"dlna_visible"`
		Writable    *bool   `json:"writable"` // lets admins change the files

		Prepare *store.PrepareMode `json:"prepare"`
		Public  *bool              `json:"public"` // lets guests see it

		OnlinePictures *bool `json:"online_pictures"` // gets posters or album covers from the internet
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Prepare != nil {
		if err := checkPrepare(*in.Prepare); err != nil {
			return err
		}
	}
	if in.OnlinePictures != nil && *in.OnlinePictures && lib.Kind == media.Photos {
		return invalid(noPhotosOnline)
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
	if in.Writable != nil {
		if err := s.Manage.SetWritable(r.Context(), lib.ID, *in.Writable); err != nil {
			return err
		}
	}
	if in.Prepare != nil && *in.Prepare != lib.Prepare {
		if err := s.Store.SetPrepare(r.Context(), lib.ID, *in.Prepare); err != nil {
			return err
		}
		s.Copies.LeaveLibrary(lib.ID)
	}
	if in.Public != nil && *in.Public != lib.Public {
		if err := s.Store.SetPublic(r.Context(), lib.ID, *in.Public); err != nil {
			return err
		}
		s.PublishItems() // so that guests see it come or go
	}
	if in.OnlinePictures != nil && *in.OnlinePictures != lib.OnlinePictures {
		if err := s.Online.SetLibrary(r.Context(), lib.ID, *in.OnlinePictures); err != nil {
			return err
		}
	}
	if lib, err = s.Store.Library(r.Context(), lib.ID); err != nil {
		return err
	}
	out, err := s.toLibrary(r.Context(), lib, true)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, out)
}

// deleteLibrary forgets a library. It never touches the media, not even what's
// in the trash.
func (s *Server) deleteLibrary(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	lib, err := s.library(r)
	if err != nil {
		return err
	}
	s.Libraries.Stop(lib.ID)
	// Having stopped it, finish even if the browser goes away.
	ctx := context.WithoutCancel(r.Context())
	s.Manage.Forget(ctx, lib.ID)
	err = s.Libraries.Exclusive(ctx, lib.ID, func() error { return s.Store.DeleteLibrary(ctx, lib.ID) })
	if err != nil {
		s.Libraries.Start(lib)
		return err
	}
	s.Copies.LeaveLibrary(lib.ID) // and its copies go
	s.Online.Look()               // and its pictures from the internet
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
	Plays     int     `json:"plays,omitempty"` // in music apps
}

func toProgress(p store.Progress) progressJSON {
	return progressJSON{p.Position.Seconds(), p.Completed, p.Plays}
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
	Starred     bool          `json:"starred,omitempty"`
}

// toItem converts an item, leaving out what's different for each user.
func toItem(i store.Item) itemJSON {
	out := itemJSON{
		ID: i.ID, LibraryID: i.LibraryID, Kind: i.Kind, Title: i.Title, Artist: i.Artist, AlbumArtist: i.AlbumArtist,
		Album: i.Album, Disc: i.Disc, Track: i.Track, Series: i.Series, Season: i.Season, Episode: i.Episode,
		Year: i.Year, Duration: i.Duration.Seconds(),
	}
	if !i.Taken.IsZero() {
		out.Taken = i.Taken.Format("2006-01-02T15:04:05")
	}
	return out
}

// toItems converts items, adding the user's progress with each, and stars.
func (s *Server) toItems(ctx context.Context, userID int64, items []store.Item) ([]itemJSON, error) {
	ids := convert(items, func(i store.Item) int64 { return i.ID })
	progress, err := s.Store.Progress(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	starred, err := s.Store.StarredItems(ctx, userID, ids)
	return convert(items, func(i store.Item) itemJSON {
		out := toItem(i)
		if p, ok := progress[i.ID]; ok {
			j := toProgress(p)
			out.Progress = &j
		}
		out.Starred = starred[i.ID]
		return out
	}), err
}

// listJSON is one page of a list. Containers come before items.
type listJSON struct {
	Containers []containerJSON `json:"containers"`
	Items      []itemJSON      `json:"items"`
	Total      int             `json:"total"` // of both, on every page
	// Entries are the IDs of the items' places in a playlist, to change it by.
	Entries []int64 `json:"entries,omitempty"`
}

func (s *Server) sendList(w http.ResponseWriter, r *http.Request, session auth.Session, l store.Listing) error {
	items, err := s.toItems(r.Context(), session.User.ID, l.Items)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, listJSON{convert(l.Containers, toContainer), items, l.Total, l.Entries})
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
	seed, err := shuffled(r)
	if err != nil {
		return err
	}
	var l store.Listing
	if seed != nil {
		l, err = s.Store.ShuffledItems(r.Context(), lib.ID, *seed, p)
	} else {
		l.Items, l.Total, err = s.Store.Items(r.Context(), lib.ID, p)
	}
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, l)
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
	return s.sendList(w, r, session, store.Listing{Containers: containers, Total: total})
}

func (s *Server) container(w http.ResponseWriter, r *http.Request, who auth.Session) error {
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
	starred, err := s.Store.ContainerStarred(r.Context(), who.User.ID, id)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, struct {
		containerJSON
		Ancestors []containerJSON `json:"ancestors"` // outermost first
		Starred   bool            `json:"starred"`
	}{toContainer(c), convert(above, toContainer), starred})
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
	seed, err := shuffled(r)
	if err != nil {
		return err
	}
	var l store.Listing
	if seed != nil { // all that's in it, at any depth
		l, err = s.Store.ShuffledContainer(r.Context(), id, *seed, p)
	} else {
		l, err = s.Store.Browse(r.Context(), id, p)
	}
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, l)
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
	if session.Guest() {
		items, total, err := s.Store.SearchPublic(r.Context(), text, p)
		if err != nil {
			return err
		}
		return s.sendList(w, r, session, store.Listing{Items: items, Total: total})
	}
	items, err := s.Store.Search(r.Context(), text, p)
	if err != nil {
		return err
	}
	total, err := s.Store.CountSearch(r.Context(), text)
	if err != nil {
		return err
	}
	return s.sendList(w, r, session, store.Listing{Items: items, Total: total})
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
	var about *aboutCopyJSON
	if session.User.Role == store.Admin {
		if about, err = s.aboutCopy(r.Context(), i.Kind, f, info); err != nil {
			return err
		}
	}
	return send(w, http.StatusOK, struct {
		itemJSON
		File      fileJSON       `json:"file"`
		Sounds    []soundJSON    `json:"sounds"` // the sound tracks of a film
		Subtitles []subtitleJSON `json:"subtitles"`
		// Prepared is about the copy of a film, for admins only.
		Prepared *aboutCopyJSON `json:"prepared,omitempty"`
	}{Prepared: about, itemJSON: items[0], File: file, Sounds: convert(info.Sounds(), toSound), Subtitles: convert(media.Subtitles(info, f.Subtitles), toSubtitle)})
}

func (s *Server) itemArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	return s.sendArtwork(w, r, id)
}

// containerArtwork uses the picture of something inside, or the poster of a
// series.
func (s *Server) containerArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	size, err := artworkSize(r)
	if err != nil {
		return err
	}
	items, err := s.Store.Representatives(r.Context(), id)
	if err != nil {
		return err
	}
	poster, err := s.Store.Poster(r.Context(), id, items)
	if err != nil {
		return err
	}
	if poster != "" && stream.Online(w, r, s.Artwork, poster, size) == nil {
		return nil
	}
	return s.firstArtwork(w, r, items)
}

func artworkSize(r *http.Request) (artwork.Size, error) {
	switch r.URL.Query().Get("size") {
	case "", "small":
		return artwork.Small, nil
	case "thumbnail":
		return artwork.Thumbnail, nil
	case "medium":
		return artwork.Medium, nil
	}
	return artwork.Size{}, invalid("The size must be thumbnail, small or medium.")
}

// sendArtwork answers with an item's picture, in the size asked for.
func (s *Server) sendArtwork(w http.ResponseWriter, r *http.Request, itemID int64) error {
	size, err := artworkSize(r)
	if err != nil {
		return err
	}
	lib, f, info, err := s.fileOf(r.Context(), itemID)
	if err != nil {
		return err
	}
	return stream.Artwork(w, r, s.Artwork, s.Store.Picture, lib.Root, f, info, size)
}

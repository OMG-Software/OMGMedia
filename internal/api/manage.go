package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/manage"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	maxPicture = 30 << 20
	// maxBulk is how many things one request can change. The web interface
	// sends several requests for more, which shows how far it has got.
	maxBulk = 100
	// partTimeout is how long an upload can go without anything arriving.
	partTimeout = 60 * time.Second
)

// PublishItems tells browsers that items have changed. It's meant for
// manage.Manager's Changed.
func (s *Server) PublishItems() {
	s.Events.Publish(events.Event{Type: itemsChanged, Data: itemsJSON{}})
}

type valueJSON struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Found  string `json:"found"`  // in the file, for undoing the edit
	Edited bool   `json:"edited"` // by a user
}

func (s *Server) sendEdits(w http.ResponseWriter, r *http.Request, id int64) error {
	values, f, err := s.Manage.Values(r.Context(), id)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, struct {
		Fields  []valueJSON `json:"fields"`
		Picture bool        `json:"picture"` // whether a user chose one
	}{convert(values, func(v library.Value) valueJSON { return valueJSON{v.Name, v.Value, v.Found, v.Edited} }), f.Picture != ""})
}

// edits returns what can be changed about an item.
func (s *Server) edits(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	return s.sendEdits(w, r, id)
}

// updateItem changes what's said about an item, but not its file. A field
// that's null goes back to what was found.
func (s *Server) updateItem(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Fields map[string]*string `json:"fields"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if err := s.Manage.Edit(r.Context(), id, in.Fields); err != nil {
		return err
	}
	return s.sendEdits(w, r, id)
}

func (s *Server) setItemArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	// A plain HTML form can't send this either.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "image/") {
		return &requestError{http.StatusUnsupportedMediaType, "not_picture", "Send a picture, with a Content-Type such as image/jpeg."}
	}
	body := s.slowly(w, r)
	defer body.finish()
	data, err := io.ReadAll(http.MaxBytesReader(w, io.NopCloser(body), maxPicture))
	if err != nil {
		return err
	}
	if _, err := s.allowed(w, r, store.Admin); err != nil { // still, as that may have taken a while
		return err
	}
	picture, err := s.Manage.ReadPicture(r.Context(), data)
	if err != nil {
		return err
	}
	if err := s.Manage.SetPicture(r.Context(), id, picture); err != nil {
		return err
	}
	return done(w)
}

func (s *Server) removeItemArtwork(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := s.Manage.SetPicture(r.Context(), id, nil); err != nil {
		return err
	}
	return done(w)
}

func (s *Server) moveItem(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var in struct {
		Folder *string `json:"folder"` // in the same library, where "" is the top
		Name   *string `json:"name"`   // without the extension
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	if in.Folder == nil && in.Name == nil {
		return invalid("Give a folder, a name, or both.")
	}
	if err := s.Manage.Move(r.Context(), who.User.Name, id, manage.Target{Folder: in.Folder, Name: in.Name}); err != nil {
		return err
	}
	return done(w)
}

// deleteItem moves an item to the trash.
func (s *Server) deleteItem(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := s.Manage.Trash(r.Context(), who.User.Name, id); err != nil {
		return err
	}
	return done(w)
}

// failureJSON is something that couldn't be done as part of a bulk action.
type failureJSON[ID any] struct {
	ID      ID     `json:"id"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

// bulk does the same to many things, one after the other. A failure doesn't
// stop the rest.
func bulk[ID any](s *Server, w http.ResponseWriter, r *http.Request, ids []ID, title func(ID) string, do func(ID) error) error {
	if len(ids) == 0 || len(ids) > maxBulk {
		return invalid("Give from 1 to %d IDs.", maxBulk)
	}
	out := struct {
		Done   int               `json:"done"`
		Failed []failureJSON[ID] `json:"failed"`
	}{Failed: []failureJSON[ID]{}}
	for _, id := range ids {
		if r.Context().Err() != nil {
			return r.Context().Err() // they've changed their mind about the rest
		}
		name := title(id) // first, as it may be gone afterwards
		if err := do(id); err != nil {
			_, _, message := s.explain(nil, r, err)
			out.Failed = append(out.Failed, failureJSON[ID]{id, name, message})
			continue
		}
		out.Done++
	}
	return send(w, http.StatusOK, out)
}

func (s *Server) changeItems(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Action string             `json:"action"`
		IDs    []int64            `json:"ids"`
		Folder *string            `json:"folder"` // for move
		Fields map[string]*string `json:"fields"` // for edit
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var do func(int64) error
	switch {
	case in.Action == "delete":
		do = func(id int64) error { return s.Manage.Trash(ctx, who.User.Name, id) }
	case in.Action == "move" && in.Folder != nil:
		do = func(id int64) error {
			return s.Manage.Move(ctx, who.User.Name, id, manage.Target{Folder: in.Folder})
		}
	case in.Action == "edit" && len(in.Fields) > 0:
		do = func(id int64) error { return s.Manage.Edit(ctx, id, in.Fields) }
	default:
		return invalid("The action must be delete, move with a folder, or edit with fields.")
	}
	return bulk(s, w, r, in.IDs, func(id int64) string {
		i, _ := s.Store.Item(ctx, id)
		return i.Title
	}, do)
}

type trashedJSON struct {
	ID        string     `json:"id"`
	LibraryID int64      `json:"library_id"`
	Kind      media.Kind `json:"kind"`
	Title     string     `json:"title"`
	Path      string     `json:"path"` // where it was
	Size      int64      `json:"size"`
	Others    int        `json:"others"` // files that went with it, such as subtitles
	User      string     `json:"user"`   // who deleted it
	DeletedAt string     `json:"deleted_at"`
}

func toTrashed(t store.Trashed) trashedJSON {
	was := t.Moves[len(t.Moves)-1].From
	title := t.Title
	if title == "" {
		title = path.Base(was)
	}
	return trashedJSON{
		t.ID, t.LibraryID, media.KindOf(was), strings.ToValidUTF8(title, "\uFFFD"), strings.ToValidUTF8(was, "\uFFFD"), t.Size, len(t.Moves) - 1, t.User,
		t.Deleted.UTC().Format(time.RFC3339),
	}
}

func (s *Server) trash(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	p, err := page(r)
	if err != nil {
		return err
	}
	all, total, err := s.Store.Trash(r.Context(), p)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string]any{"entries": convert(all, toTrashed), "total": total})
}

func (s *Server) restoreTrash(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	return s.changeTrash(w, r, func(ref string) error { return s.Manage.Restore(r.Context(), who.User.Name, ref) })
}

// eraseTrash deletes things in the trash for good.
func (s *Server) eraseTrash(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	return s.changeTrash(w, r, func(ref string) error { return s.Manage.Erase(r.Context(), who.User.Name, ref) })
}

func (s *Server) changeTrash(w http.ResponseWriter, r *http.Request, do func(string) error) error {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	return bulk(s, w, r, in.IDs, func(ref string) string {
		t, err := s.Store.Trashed(r.Context(), ref)
		if err != nil {
			return ""
		}
		return toTrashed(t).Title
	}, do)
}

// libraryFolders lists the folders in a folder of a library.
func (s *Server) libraryFolders(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	names, err := s.Manage.Folders(r.Context(), id, r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string][]string{"folders": names})
}

type uploadJSON struct {
	ID        string `json:"id"`
	LibraryID int64  `json:"library_id"`
	Folder    string `json:"folder"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Received  int64  `json:"received"` // where to go on from
	Modified  int64  `json:"modified"` // the file's own date, in milliseconds since 1970
	User      string `json:"user"`
}

func toUpload(u store.Upload) uploadJSON {
	folder := u.Folder
	if folder == "." {
		folder = ""
	}
	return uploadJSON{u.ID, u.LibraryID, folder, u.Name, u.Size, u.Received, u.Modified.UnixMilli(), u.User}
}

func (s *Server) uploads(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	all, err := s.Store.Uploads(r.Context())
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string][]uploadJSON{"uploads": convert(all, toUpload)})
}

func (s *Server) startUpload(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		LibraryID int64  `json:"library_id"`
		Folder    string `json:"folder"`
		Name      string `json:"name"`
		Size      int64  `json:"size"`
		Modified  int64  `json:"modified"`
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	// The date is the browser's word for it, so only a sensible one counts.
	modified := time.UnixMilli(in.Modified)
	if now := time.Now(); in.Modified <= 0 || modified.After(now) {
		modified = now
	}
	u, err := s.Manage.Start(r.Context(), store.Upload{
		LibraryID: in.LibraryID, Folder: in.Folder, Name: in.Name, Size: in.Size, Modified: modified, User: who.User.Name,
	})
	if err != nil {
		return err
	}
	return send(w, http.StatusCreated, toUpload(u))
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	u, err := s.Store.Upload(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, toUpload(u))
}

// receiveUpload takes the next part of a file, as it is.
func (s *Server) receiveUpload(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if r.Header.Get("Content-Type") != "application/octet-stream" {
		return &requestError{http.StatusUnsupportedMediaType, "not_part", "Send a part of the file, with the Content-Type application/octet-stream."}
	}
	q := r.URL.Query()
	offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
	sum, err2 := strconv.ParseUint(q.Get("crc32"), 16, 32)
	if err := errors.Join(err, err2); err != nil || r.ContentLength < 0 {
		return invalid("Say where the part goes with offset, its CRC-32 in hexadecimal with crc32, and its Content-Length.")
	}
	body := s.slowly(w, r)
	defer body.finish()
	u, err := s.Manage.Receive(r.Context(), r.PathValue("id"), manage.Part{
		Offset: offset, Size: r.ContentLength, Checksum: uint32(sum), Body: body, Stop: body.stop,
	})
	if err != nil {
		// A browser only looks at the answer once it has sent everything.
		_, _ = io.Copy(io.Discard, io.LimitReader(body, manage.MaxPart))
		return err
	}
	return send(w, http.StatusOK, toUpload(u))
}

func (s *Server) finishUpload(w http.ResponseWriter, r *http.Request, who auth.Session) error {
	var in struct {
		Name string `json:"name"` // to use another, if something else has it by now
	}
	if err := receive(w, r, &in); err != nil {
		return err
	}
	// Reading a large file can take a while. That shouldn't be for nothing if
	// the browser goes away.
	id, err := s.Manage.Finish(context.WithoutCancel(r.Context()), who.User.Name, r.PathValue("id"), in.Name)
	if err != nil {
		return err
	}
	return send(w, http.StatusOK, map[string]int64{"item_id": id}) // 0 for subtitles
}

func (s *Server) discardUpload(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
	if err := s.Manage.Discard(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	return done(w)
}

// slowBody is a request's body that may take as long as it likes, so long as
// something keeps arriving. The server itself has no limit for that, so a
// connection that died could otherwise wait for ever.
type slowBody struct {
	body    io.Reader
	control *http.ResponseController

	mu      sync.Mutex
	stopped bool
}

func (s *Server) slowly(w http.ResponseWriter, r *http.Request) *slowBody {
	return &slowBody{body: r.Body, control: http.NewResponseController(w)}
}

var errCutOff = errors.New("another request took over")

func (b *slowBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return 0, errCutOff
	}
	_ = b.control.SetReadDeadline(time.Now().Add(partTimeout))
	b.mu.Unlock()
	return b.body.Read(p)
}

// stop makes a read that's waiting fail.
func (b *slowBody) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	_ = b.control.SetReadDeadline(time.Now())
}

// finish clears the deadline, which would otherwise cancel this request or
// break the next one on the connection.
func (b *slowBody) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.stopped {
		_ = b.control.SetReadDeadline(time.Time{})
	}
}

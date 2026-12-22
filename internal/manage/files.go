package manage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// change moves files and saves the result. c.Moves has the media file last, and
// every new name must be free.
func (m *Manager) change(ctx context.Context, p *place, c store.Change) error {
	c.LibraryID = p.lib.ID
	c, err := m.Store.Begin(ctx, c)
	if err != nil {
		return err
	}
	if err := m.at("recorded"); err != nil {
		return err
	}
	if err := m.moveAll(p, c.Moves); err != nil {
		if errors.Is(err, errCrash) || errors.Is(err, errStuck) {
			return err // the record is needed to put things right
		}
		return errors.Join(err, m.Store.Cancel(ctx, c))
	}
	if err := m.at("moved"); err != nil {
		return err
	}
	if err := m.complete(ctx, p, c); err != nil {
		return err // the files have moved, so settle will try this again
	}
	return m.at("saved")
}

// errStuck means that files are where they shouldn't be, and couldn't be put
// back for now.
var errStuck = errors.New("files couldn't be put back where they were")

// moveAll moves files, or none of them.
func (m *Manager) moveAll(p *place, moves []store.Move) (err error) {
	var made []string // folders
	for i, move := range moves {
		if err = m.at("moving"); err != nil {
			return err
		}
		var folders []string
		folders, err = p.makeFolder(path.Dir(move.To))
		made = append(made, folders...)
		if err == nil {
			err = p.rename(move.From, move.To)
		}
		if err == nil {
			continue
		}
		stuck := m.moveBack(p, moves[:i])
		p.removeFolders(made)
		if stuck != nil {
			m.Log.Error("can't put files back after a problem; will try again", "library", p.lib.Name, "error", stuck)
			return errors.Join(errStuck, err)
		}
		return explain(err, move)
	}
	p.syncAll(moves)
	return nil
}

// moveBack undoes moves, the last one first.
func (m *Manager) moveBack(p *place, moves []store.Move) error {
	var all error
	for _, move := range slices.Backward(moves) {
		if err := p.rename(move.To, move.From); err != nil {
			all = errors.Join(all, err)
		}
	}
	p.syncAll(moves)
	return all
}

func (p *place) syncAll(moves []store.Move) {
	var folders []string
	for _, move := range moves {
		folders = append(folders, path.Dir(move.From), path.Dir(move.To))
	}
	slices.Sort(folders)
	for _, f := range slices.Compact(folders) {
		p.sync(f)
	}
}

// explain turns an error about a file into one for people, if they can do
// something about it.
func explain(err error, move store.Move) error {
	if _, ok := errors.AsType[*Error](err); ok {
		return err
	}
	switch {
	case errors.Is(err, fs.ErrExist):
		return refuse(Taken, "There's already something called “%s” there.", printable(path.Base(move.To)))
	case errors.Is(err, fs.ErrNotExist):
		return refuse(Changed, "“%s” isn't where it was. Try again once the library has been scanned.", printable(path.Base(move.From)))
	case errors.Is(err, fs.ErrPermission):
		return refuse(Unavailable, "The server isn't allowed to change files there.")
	}
	return refuse(Unavailable, "“%s” can't be moved: %v.", printable(path.Base(move.From)), cause(err))
}

// rename renames a file, but never over another.
func (p *place) rename(from, to string) error {
	err := renameNew(p.root, from, to)
	if !errors.Is(err, fs.ErrExist) || path.Dir(from) != path.Dir(to) || !strings.EqualFold(path.Base(from), path.Base(to)) {
		return err
	}
	// On a drive that ignores case, what's in the way of "film" is "Film"
	// itself. Only then is there nothing with exactly the new name. It has to
	// go by way of another one, as the system sees nothing to do otherwise.
	if there, e := p.exists(to); e != nil || there {
		return err
	}
	between := parked(to)
	if err := renameNew(p.root, from, between); err != nil {
		return err
	}
	if err := renameNew(p.root, between, to); err != nil {
		return errors.Join(err, renameNew(p.root, between, from))
	}
	return nil
}

// parked returns the name that a file has for a moment while only the case of
// its name changes. It's hidden, but settle knows where to look.
func parked(to string) string {
	sum := sha256.Sum256([]byte(to))
	return path.Join(path.Dir(to), ownFolder+"-"+hex.EncodeToString(sum[:8]))
}

// unpark brings back a file that was left with the name from parked.
func (p *place) unpark(move store.Move) error {
	between := parked(move.To)
	if _, err := p.root.Lstat(between); err != nil {
		return nil // nearly always, as it isn't there
	}
	return p.rename(between, move.From)
}

// complete saves the result of a change whose files have moved.
func (m *Manager) complete(ctx context.Context, p *place, c store.Change) error {
	switch c.Action {
	case store.Trash:
		return m.Store.PutInTrash(ctx, c, time.Now())
	case store.Restore:
		return m.Store.TakeFromTrash(ctx, c)
	case store.Relocate:
		f, err := m.Store.File(ctx, c.FileID)
		if err != nil {
			return err
		}
		info, err := m.Store.FileInfo(ctx, f.ID)
		if err != nil {
			return err
		}
		edits, err := m.Store.ItemEdits(ctx, f.ItemID)
		if err != nil {
			return err
		}
		from, to := c.Main().From, c.Main().To
		moved := map[string]string{}
		for _, move := range c.Moves {
			moved[move.From] = move.To
		}
		f.Path = to
		for i, s := range f.Subtitles {
			if now, ok := moved[s.Path]; ok {
				f.Subtitles[i].Path = now
			}
		}
		if now, ok := moved[f.Sidecar]; ok {
			f.Sidecar = now
		} else if path.Dir(from) != path.Dir(to) {
			f.Sidecar = "" // the next scan finds out if there's one here
		}
		scanned := store.ScannedFile{File: f}
		if info != nil {
			scanned = library.NewFile(p.lib, f, info, edits)
		}
		_, err = m.Store.Relocated(ctx, c, scanned, time.Now())
		return err
	}
	return errors.New("no such change: " + string(c.Action))
}

// current returns an item's file, if it's what we think it is and nobody uses
// it. staying means that it's only about to get another name.
func (m *Manager) current(ctx context.Context, p *place, itemID int64, staying bool) (store.File, error) {
	f, _, err := m.Store.ItemFile(ctx, itemID)
	if err != nil {
		return f, err
	}
	if f.LibraryID != p.lib.ID {
		return f, store.ErrNotFound
	}
	stat, err := p.root.Lstat(f.Path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != f.Size || stat.ModTime().UnixNano() != f.ModTime {
		m.Libraries.Scan(p.lib.ID)
		return f, refuse(Changed, "The file has changed since it was last looked at. Try again once the library has been scanned.")
	}
	return f, m.unused(p, f.Path, staying)
}

// libraryOf returns the library that an item is in.
func (m *Manager) libraryOf(ctx context.Context, itemID int64) (int64, error) {
	i, err := m.Store.Item(ctx, itemID)
	return i.LibraryID, err
}

// Target is where to move an item to. What's nil stays as it is.
type Target struct {
	Folder *string // in the same library; it's made if it isn't there
	Name   *string // without the extension, which always stays
}

// Move renames an item's file or moves it to another folder of its library,
// along with the files that go with it.
func (m *Manager) Move(ctx context.Context, user string, itemID int64, t Target) error {
	id, err := m.libraryOf(ctx, itemID)
	if err != nil {
		return err
	}
	folder := ""
	if t.Folder != nil {
		if folder, err = folderPath(*t.Folder); err != nil {
			return err
		}
	}
	err = m.with(ctx, id, func(ctx context.Context, p *place) error {
		f, err := m.current(ctx, p, itemID, true)
		if err != nil {
			return err
		}
		home, name := path.Dir(f.Path), path.Base(f.Path)
		if t.Folder != nil {
			home = folder
		}
		if t.Name != nil && *t.Name != stem(name) {
			// The extension would make an empty name look like a hidden one.
			if *t.Name == "" || strings.HasSuffix(*t.Name, " ") {
				return errBlank
			}
			name = *t.Name + path.Ext(name)
			if err := checkName(name); err != nil {
				return err
			}
		}
		to := path.Join(home, name)
		if to == f.Path {
			return nil
		}
		companions, err := p.companions(f)
		if err != nil {
			return err
		}
		shared, err := m.Store.SharesFiles(ctx, f, companions)
		if err != nil {
			return err
		}
		moves, err := m.moves(p, f, to, shared, companions)
		if err != nil {
			return err
		}
		return m.change(ctx, p, store.Change{FileID: f.ID, Action: store.Relocate, Moves: moves, User: user})
	})
	return m.after(id, err)
}

// after asks for a scan once something has changed. There should be nothing for
// it to find, except where files that stayed behind belong now.
func (m *Manager) after(libraryID int64, err error) error {
	if err == nil {
		m.Libraries.Scan(libraryID)
		m.changed()
	}
	return err
}

// Trash moves an item's file into the trash, along with the files that go with
// it. All that's known about the item is kept.
func (m *Manager) Trash(ctx context.Context, user string, itemID int64) error {
	id, err := m.libraryOf(ctx, itemID)
	if err != nil {
		return err
	}
	err = m.with(ctx, id, func(ctx context.Context, p *place) error {
		f, err := m.current(ctx, p, itemID, false)
		if err != nil {
			return err
		}
		companions, err := p.companions(f)
		if err != nil {
			return err
		}
		shared, err := m.Store.SharesFiles(ctx, f, companions)
		if err != nil {
			return err
		}
		if err := p.ensure(trashFolder); err != nil {
			return err
		}
		// Everything keeps its own path inside, so someone who only has the
		// drive can still tell what's what.
		ref := strings.ToLower(rand.Text())
		var moves []store.Move
		for _, name := range append(companions, f.Path) {
			// The media file has to be the last, even if it has just gone. Then
			// moving it fails, and nothing happens.
			if name == f.Path || (!shared[name] && p.isFile(name)) {
				moves = append(moves, store.Move{From: name, To: path.Join(trashFolder, ref, name)})
			}
		}
		return m.change(ctx, p, store.Change{FileID: f.ID, Action: store.Trash, Moves: moves, Ref: ref, User: user})
	})
	return m.after(id, err)
}

// Restore puts something from the trash back where it was.
func (m *Manager) Restore(ctx context.Context, user, ref string) error {
	t, err := m.Store.Trashed(ctx, ref)
	if err != nil {
		return err
	}
	err = m.with(ctx, t.LibraryID, func(ctx context.Context, p *place) error {
		t, err := m.Store.Trashed(ctx, ref) // someone else may have been first
		if err != nil {
			return err
		}
		var moves []store.Move
		for i, move := range t.Moves {
			// Only the media file has to be there.
			if i == len(t.Moves)-1 || p.isFile(move.To) {
				moves = append(moves, store.Move{From: move.To, To: move.From})
			}
		}
		if err := m.change(ctx, p, store.Change{FileID: t.FileID, Action: store.Restore, Moves: moves, Ref: ref, User: user}); err != nil {
			return err
		}
		p.removeFolders(p.foldersOf(t))
		return nil
	})
	return m.after(t.LibraryID, err)
}

// foldersOf returns the folders that something in the trash made there,
// outermost first.
func (p *place) foldersOf(t store.Trashed) []string {
	top := path.Join(trashFolder, t.ID)
	var all []string
	for _, move := range t.Moves {
		for dir := path.Dir(move.To); strings.HasPrefix(dir, top); dir = path.Dir(dir) {
			all = append(all, dir)
		}
	}
	slices.Sort(all) // a folder comes before what's in it
	return slices.Compact(all)
}

// Erase deletes something in the trash for good, with all that's known about
// it. Only files that we put there are ever deleted.
func (m *Manager) Erase(ctx context.Context, user, ref string) error {
	t, err := m.Store.Trashed(ctx, ref)
	if err != nil {
		return err
	}
	err = m.with(ctx, t.LibraryID, func(ctx context.Context, p *place) error {
		t, err := m.Store.Trashed(ctx, ref)
		if err != nil {
			return err
		}
		c, err := m.Store.Begin(ctx, store.Change{LibraryID: p.lib.ID, FileID: t.FileID, Action: store.Erase, Moves: t.Moves, Ref: ref, User: user})
		if err != nil {
			return err
		}
		if err := m.at("recorded"); err != nil {
			return err
		}
		if err := m.erase(ctx, p, c); err != nil {
			if errors.Is(err, errCrash) {
				return err
			}
			// What's left is still in the trash.
			return errors.Join(refuse(Unavailable, "“%s” can't be deleted: %v.", printable(t.Title), cause(err)), m.Store.Cancel(ctx, c))
		}
		m.Log.Info("deleted for good", "library", p.lib.Name, "path", t.Moves[len(t.Moves)-1].From, "by", user)
		return m.at("saved")
	})
	return m.after(t.LibraryID, err)
}

// erase deletes the files of an Erase, the media file last, so that it can
// still be restored if any of the others won't go.
func (m *Manager) erase(ctx context.Context, p *place, c store.Change) error {
	inside := path.Join(trashFolder, c.Ref) + "/"
	for _, move := range c.Moves {
		if err := m.at("deleting"); err != nil {
			return err
		}
		if c.Ref == "" || !strings.HasPrefix(path.Clean(move.To), inside) {
			return errors.New("it isn't in the trash") // our own records are wrong
		}
		stat, err := p.root.Lstat(move.To)
		if errors.Is(err, fs.ErrNotExist) {
			continue // someone else deleted it
		}
		if err != nil {
			return err
		}
		if !stat.Mode().IsRegular() {
			return errors.New("something else is there now")
		}
		if err := p.root.Remove(move.To); err != nil {
			return err
		}
	}
	if err := m.at("deleted"); err != nil {
		return err
	}
	p.removeFolders(p.foldersOf(store.Trashed{ID: c.Ref, Moves: c.Moves}))
	p.sync(trashFolder)
	return m.Store.Erased(ctx, c)
}

// Prepare puts right whatever a crash left unfinished in a library, if its
// drive is there. It's for library.Manager to call before each scan.
func (m *Manager) Prepare(ctx context.Context, lib store.Library) {
	m.settleIn(context.WithoutCancel(ctx), lib)
}

func (m *Manager) settleIn(ctx context.Context, lib store.Library) {
	if left, err := m.Store.Changes(ctx, lib.ID); err != nil || len(left) == 0 {
		return // nearly always
	}
	p, err := m.open(ctx, lib.ID)
	if err != nil {
		m.Log.Warn("a change to a library was cut off, and can't be put right until its drive is there", "library", lib.Name, "error", err)
		return
	}
	defer p.root.Close()
	m.settle(ctx, p)
}

// settle finishes the changes that were cut off, or undoes them. The media file
// is the last to move, so where that is decides which. When it has moved, all
// the others have, and only the database is behind. When it hasn't, whatever
// has moved goes back.
//
// Nothing is deleted here, apart from what someone wanted to delete. On drives
// that need linkNew, a crash can leave a file with two names. Then both stay.
func (m *Manager) settle(ctx context.Context, p *place) {
	left, err := m.Store.Changes(ctx, p.lib.ID)
	if err != nil {
		m.Log.Error("can't tell if a change was cut off", "library", p.lib.Name, "error", err)
		return
	}
	for _, c := range left {
		outcome, err := m.settleOne(ctx, p, c)
		if err != nil {
			m.Log.Error("a change was cut off, and can't be put right yet", "library", p.lib.Name, "path", c.Main().From, "action", c.Action, "error", err)
			continue
		}
		m.Log.Warn("a change was cut off, so it was "+outcome, "library", p.lib.Name, "path", c.Main().From, "action", c.Action)
		m.changed()
	}
}

func (m *Manager) settleOne(ctx context.Context, p *place, c store.Change) (outcome string, err error) {
	if c.Action == store.Erase {
		if err := m.erase(ctx, p, c); err != nil {
			// What's left is still in the trash, and can be deleted again.
			m.Log.Warn("can't delete something", "library", p.lib.Name, "path", c.Main().From, "error", err)
			return "given up", m.Store.Cancel(ctx, c)
		}
		return "finished", nil
	}
	for _, move := range c.Moves {
		if err := p.unpark(move); err != nil {
			return "", err
		}
	}
	from, err := p.exists(c.Main().From)
	if err != nil {
		return "", err
	}
	to, err := p.exists(c.Main().To)
	if err != nil {
		return "", err
	}
	if to && !from {
		if c.Action == store.Add {
			// The scan that follows reads it like any other new file.
			return "finished", errors.Join(m.Store.DeleteUpload(ctx, c.Ref), m.Store.Cancel(ctx, c))
		}
		if err := m.complete(ctx, p, c); err != nil {
			return "", err
		}
		if c.Action == store.Restore {
			p.removeFolders(p.foldersOf(store.Trashed{ID: c.Ref, Moves: reversed(c.Moves)}))
		}
		return "finished", nil
	}
	var back []store.Move
	for _, move := range c.Moves[:len(c.Moves)-1] {
		from, err := p.exists(move.From)
		if err != nil {
			return "", err
		}
		to, err := p.exists(move.To)
		if err != nil {
			return "", err
		}
		if to && !from {
			back = append(back, move)
		}
	}
	if err := m.moveBack(p, back); err != nil {
		return "", err
	}
	if c.Action == store.Trash {
		p.removeFolders(p.foldersOf(store.Trashed{ID: c.Ref, Moves: c.Moves}))
	}
	return "undone", m.Store.Cancel(ctx, c)
}

func reversed(moves []store.Move) []store.Move {
	all := make([]store.Move, len(moves))
	for i, m := range moves {
		all[i] = store.Move{From: m.To, To: m.From}
	}
	return all
}

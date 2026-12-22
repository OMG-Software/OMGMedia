// Package manage changes what's in the libraries: the files, and what users
// say about them.
//
// It can destroy what can't be replaced, so it follows a few rules.
//
//   - A library's files are only changed if an admin has made it writable, and
//     only through os.Root, so that nothing can lead out of it.
//   - A file is never written over. Renaming fails if the new name is taken,
//     and there's no moment in which that could change.
//   - Every change is recorded before the first file moves. If we're cut off,
//     the record is there to put it right from; see settle.
//   - Nothing is deleted except from the trash, and there only the files that
//     the record says were put there.
package manage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Our own folder in a writable library. It's on the same drive as the media,
// so moving a file into it is quick and can't half succeed. Scans, watchers and
// lists of folders leave it out, as its name starts with a dot.
const (
	ownFolder    = ".omgmedia"
	trashFolder  = ownFolder + "/trash"
	uploadFolder = ownFolder + "/uploads"
	markerPrefix = "library-"
	markerText   = "OMGMedia keeps its trash and unfinished uploads in this folder.\n" +
		"This file shows it that the right drive is connected, so please leave it here.\n"
)

// Kind says what's wrong with something that a user asked for.
type Kind string

const (
	Invalid     Kind = "invalid"
	Taken       Kind = "exists"      // there's something with that name
	InUse       Kind = "in_use"      // it's being played
	ReadOnly    Kind = "read_only"   // the library is
	Unavailable Kind = "unavailable" // the drive isn't there, or can't do it
	Changed     Kind = "changed"     // the file isn't what we thought it was
	NoSpace     Kind = "no_space"
	TooLarge    Kind = "too_large"
	Offset      Kind = "offset" // an upload goes on from somewhere else
)

// Error is a reason not to do something, written for people.
type Error struct {
	Kind    Kind
	Message string
}

func (e *Error) Error() string { return e.Message }

func refuse(k Kind, format string, args ...any) error {
	return &Error{k, fmt.Sprintf(format, args...)}
}

var errCantRename = refuse(Unavailable, "This drive can't move files without the risk of writing over another, so nothing was changed.")

// Manager makes the changes.
type Manager struct {
	Store     *store.Store
	Libraries *library.Manager
	Prober    library.Prober
	Artwork   *artwork.Cache
	Log       *slog.Logger
	// MaxUpload is the size of the largest file to accept, in bytes.
	MaxUpload int64
	// Using says who is playing a file, given its full path, in words that
	// complete "it's being …". It may be nil.
	Using func(file string) []string
	// LetGo makes sure that no copy is being made of a file that's about to be
	// moved, given its full path. staying means that it only gets another name.
	// It may be nil.
	LetGo func(file string, staying bool)
	// Changed is called when items have changed. It must not block, and may be
	// nil.
	Changed func()

	mu        sync.Mutex
	transfers map[string]*transfer // by the upload's ID

	// crash is for tests: it's called at each step of a change, and if it
	// returns true we stop as if the power had gone.
	crash func(step string) bool
}

var errCrash = errors.New("a test pulled the plug")

func (m *Manager) at(step string) error {
	if m.crash != nil && m.crash(step) {
		return errCrash
	}
	return nil
}

func (m *Manager) changed() {
	if m.Changed != nil {
		m.Changed()
	}
}

// place is a library that can be changed, for as long as nothing else changes
// it. Paths in it are relative, with / separators.
type place struct {
	lib  store.Library
	root *os.Root
}

// with runs f on a writable library while nothing else changes it. Once
// started it doesn't stop because a browser has gone.
func (m *Manager) with(ctx context.Context, libraryID int64, f func(context.Context, *place) error) error {
	return m.Libraries.Exclusive(ctx, libraryID, func() error {
		ctx := context.WithoutCancel(ctx)
		p, err := m.open(ctx, libraryID)
		if err != nil {
			return err
		}
		defer p.root.Close()
		if !p.lib.Writable {
			return errReadOnly
		}
		m.settle(ctx, p)
		return f(ctx, p)
	})
}

var (
	errReadOnly = refuse(ReadOnly, "This library is read-only. An admin can allow changes to its files in the settings.")
	errNoDrive  = refuse(Unavailable, "The library's folder isn't as it should be. Is its drive connected?")
)

// open opens a library's folder, if it's really there. A drive that isn't
// connected leaves an empty folder behind, and what we put in that would be
// hidden as soon as the drive is back. So we only go on if we find the marker.
func (m *Manager) open(ctx context.Context, libraryID int64) (*place, error) {
	lib, err := m.Store.Library(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	if lib.Marker == "" {
		return nil, errReadOnly
	}
	root, err := os.OpenRoot(lib.Root)
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", errNoDrive, err)
	}
	p := &place{lib, root}
	if err := m.present(ctx, p); err != nil {
		root.Close()
		return nil, err
	}
	return p, nil
}

func (m *Manager) present(ctx context.Context, p *place) error {
	if !p.isFolder(ownFolder) || !p.isFile(ownFolder+"/"+p.lib.Marker) {
		return errNoDrive
	}
	// The marker may be in the bare folder, if that's all there was when the
	// library was made writable. Then something else should be there.
	bare, err := p.bare()
	if err != nil || !bare {
		return err
	}
	known, err := m.Store.HasFiles(ctx, p.lib.ID)
	if err != nil || !known {
		return err
	}
	folders, err := p.list(trashFolder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, f := range folders {
		if t, err := m.Store.Trashed(ctx, f.Name()); err == nil && t.LibraryID == p.lib.ID {
			return nil // everything is in the trash
		}
	}
	return errNoDrive
}

// bare reports whether there's nothing in a library but what's ours.
func (p *place) bare() (bool, error) {
	dir, err := p.root.Open(".")
	if err != nil {
		return false, err
	}
	defer dir.Close()
	for {
		names, err := dir.Readdirnames(10)
		for _, name := range names {
			if name != ownFolder {
				return false, nil
			}
		}
		if err == io.EOF {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// SetWritable says whether we may change a library's files. Before it allows
// that, it makes sure that we can.
func (m *Manager) SetWritable(ctx context.Context, libraryID int64, writable bool) error {
	return m.Libraries.Exclusive(ctx, libraryID, func() error {
		ctx := context.WithoutCancel(ctx)
		lib, err := m.Store.Library(ctx, libraryID)
		if err != nil || lib.Writable == writable {
			return err
		}
		if !writable {
			m.settleIn(ctx, lib)
			return m.Store.SetWritable(ctx, lib.ID, false, lib.Marker)
		}
		root, err := os.OpenRoot(lib.Root)
		if err != nil {
			return fmt.Errorf("%w (%w)", errNoDrive, err)
		}
		p := &place{lib, root}
		defer root.Close()
		if lib.Marker == "" || m.present(ctx, p) != nil {
			bare, err := p.bare()
			if err != nil {
				return err
			}
			known, err := m.Store.HasFiles(ctx, lib.ID)
			if err != nil {
				return err
			}
			if bare && known {
				return errNoDrive
			}
			if lib.Marker, err = p.mark(); err != nil {
				m.Log.Warn("can't make a library writable", "library", lib.Name, "error", err)
				if e, ok := errors.AsType[*Error](err); ok {
					return e
				}
				if me, unknown := user.Current(); unknown == nil && errors.Is(err, fs.ErrPermission) {
					return refuse(Unavailable, "The server isn't allowed to write to that folder. It runs as the user %s, who has to be allowed to.", me.Username)
				}
				return refuse(Unavailable, "The server can't write to that folder: %v.", cause(err))
			}
		}
		m.Log.Info("a library can now be changed", "library", lib.Name)
		return m.Store.SetWritable(ctx, lib.ID, true, lib.Marker)
	})
}

// cause leaves out the paths from an error about a file.
func cause(err error) error {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return e.Err
	}
	return err
}

// mark puts a new marker in a library, in the same way that files will be
// moved. So it also proves that this works.
func (p *place) mark() (string, error) {
	if err := p.ensure(ownFolder); err != nil {
		return "", err
	}
	name := markerPrefix + strings.ToLower(rand.Text())
	unfinished := ownFolder + "/new-" + name
	f, err := p.root.OpenFile(unfinished, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(markerText)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = renameNew(p.root, unfinished, ownFolder+"/"+name)
	}
	if err != nil {
		_ = p.root.Remove(unfinished) // we made it just now
		return "", err
	}
	p.sync(ownFolder)
	p.sync(".")
	return name, nil
}

// ensure makes one folder of our own, if it isn't there. A link by that name
// won't do, as it could lead to someone's media.
func (p *place) ensure(folder string) error {
	if err := p.root.Mkdir(folder, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if !p.isFolder(folder) {
		return refuse(Unavailable, "There's something called %s in the library that isn't a folder of ours.", folder)
	}
	return nil
}

func (p *place) isFolder(name string) bool {
	stat, err := p.root.Lstat(name)
	return err == nil && stat.IsDir()
}

func (p *place) isFile(name string) bool {
	stat, err := p.root.Lstat(name)
	return err == nil && stat.Mode().IsRegular()
}

func (p *place) list(folder string) ([]fs.DirEntry, error) {
	dir, err := p.root.Open(folder)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

// exists reports whether there's anything with exactly this name. Asking for
// it isn't enough, because some drives ignore case and would find "film" when
// there's only "Film".
func (p *place) exists(name string) (bool, error) {
	if _, err := p.root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	entries, err := p.list(path.Dir(name))
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == path.Base(name) }), nil
}

// sync makes sure that changes to a folder are on the disk. Some filesystems
// can't, and then there's nothing more to be done.
func (p *place) sync(folder string) {
	if dir, err := p.root.Open(folder); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
}

// makeFolder makes a folder with all that it's in, and returns the new ones,
// outermost first. Those that are there must be real folders, since scans
// don't look in links.
func (p *place) makeFolder(folder string) (made []string, err error) {
	if folder == "." {
		return nil, nil
	}
	for i, r := range folder + "/" {
		if r != '/' {
			continue
		}
		part := folder[:i]
		if p.isFolder(part) {
			continue
		}
		if !strings.HasPrefix(part, ownFolder) {
			if err := checkName(path.Base(part)); err != nil {
				return made, err
			}
		}
		err := p.root.Mkdir(part, 0o755)
		if err == nil {
			p.sync(path.Dir(part))
			made = append(made, part)
			continue
		}
		if !errors.Is(err, fs.ErrExist) {
			return made, err
		}
		if !p.isFolder(part) {
			return made, errNoFolder(part)
		}
	}
	return made, nil
}

func errNoFolder(name string) error {
	return refuse(Taken, "“%s” isn't a folder.", printable(path.Base(name)))
}

// removeFolders removes folders that are empty, innermost first, and leaves
// the others.
func (p *place) removeFolders(folders []string) {
	for _, f := range slices.Backward(folders) {
		if p.isFolder(f) {
			_ = p.root.Remove(f) // which fails if there's anything in it
		}
	}
}

// full returns the full path of a file, only to compare or to show.
func (p *place) full(name string) string {
	return filepath.Join(p.lib.Root, filepath.FromSlash(name))
}

func printable(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// unused fails if someone is playing a file that's about to be moved. staying
// means that it only gets another name. A copy that's being made is no reason
// to wait, so that's stopped.
func (m *Manager) unused(p *place, file string, staying bool) error {
	if m.Using != nil {
		if who := m.Using(p.full(file)); len(who) > 0 {
			slices.Sort(who)
			return refuse(InUse, "It's being %s. Try again once that has stopped.", strings.Join(slices.Compact(who), " and "))
		}
	}
	if m.LetGo != nil {
		m.LetGo(p.full(file), staying)
	}
	return nil
}

// Folders lists the folders in a folder of a library, by name.
func (m *Manager) Folders(ctx context.Context, libraryID int64, folder string) ([]string, error) {
	lib, err := m.Store.Library(ctx, libraryID)
	if err != nil {
		return nil, err
	}
	if folder, err = folderPath(folder); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(lib.Root)
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", errNoDrive, err)
	}
	defer root.Close()
	entries, err := (&place{lib, root}).list(folder)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", store.ErrNotFound, err)
	}
	names := []string{}
	for _, e := range entries {
		// Only those that could be asked for.
		if e.IsDir() && selectable(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	const most = 2000
	return names[:min(len(names), most)], nil
}

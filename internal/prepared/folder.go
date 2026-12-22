package prepared

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/disk"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// The files in the folder. It may be one that a user chose, with things of
// their own in it, so nothing is ever deleted unless its name is just like
// these.
const (
	namePrefix = "omgmedia-"
	whole      = ".mp4"  // a copy that's ready, once it's on record
	unindexed  = ".part" // the first step: all of it, but no index yet
	unchecked  = ".new"  // the second

	// marker shows that it's the right folder, and not the empty one that a
	// drive is mounted on.
	marker     = "omgmedia-copies.txt"
	markerText = "OMGMedia keeps copies of films in this folder, for devices that can't play the originals.\n" +
		"It makes and deletes them by itself. They can all be made again, so they need no backup.\n" +
		"This file shows it that the right drive is connected, so please leave it here.\n"
)

var ourName = regexp.MustCompile(`^` + namePrefix + `[a-z2-7]{26}\.(mp4|part|new)$`)

func newName() string { return namePrefix + strings.ToLower(rand.Text()) }

// Folder is where copies are kept.
type Folder struct {
	Path string // absolute
	// Own means that it's in our data directory, and not one that a user chose.
	Own bool
}

// Inside reports whether copies would end up in a library that's at root.
// Nothing of ours belongs there, and scans would take them for films.
func (f Folder) Inside(root string) bool {
	inside, hidden := within(f.Path, root)
	// Our data directory may be in someone's home folder, and that may be a
	// library. As long as scans don't look there, that's how it has always been.
	return inside && !(f.Own && hidden)
}

// within reports whether a path leads into root, or is root itself, and whether
// a scan of root leaves it out. The path needn't be there.
func within(path, root string) (inside, hidden bool) {
	path, root = filepath.Clean(path), filepath.Clean(root)
	// Links can make a path look as if it leads elsewhere. What isn't there yet
	// can't be one.
	there, rest := path, ""
	for {
		if real, err := filepath.EvalSymlinks(there); err == nil {
			path = filepath.Join(real, rest)
			break
		}
		up := filepath.Dir(there)
		if up == there {
			break
		}
		there, rest = up, filepath.Join(filepath.Base(there), rest)
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	want, err := os.Stat(root)
	for at := path; ; {
		if at == root {
			return true, hidden
		}
		// Some systems ignore case, and only they know in what way.
		if stat, e := os.Stat(at); e == nil && err == nil && os.SameFile(stat, want) {
			return true, hidden
		}
		up := filepath.Dir(at)
		if up == at {
			return false, false
		}
		hidden = hidden || library.Ignored(filepath.Base(at))
		at = up
	}
}

// unavailableError is why the folder can't be used, written for people.
type unavailableError struct{ reason string }

func (e *unavailableError) Error() string { return e.reason }

func unavailable(format string, args ...any) error {
	return &unavailableError{fmt.Sprintf(format, args...)}
}

// check makes sure that the folder can be used, and is the one with our copies
// if there are any.
func (m *Manager) check(ctx context.Context) error {
	libraries, err := m.Store.Libraries(ctx)
	if err != nil {
		return err
	}
	for _, l := range libraries {
		if m.Folder.Inside(l.Root) {
			return unavailable("The folder for copies, %s, is inside the library “%s”. Choose another with the setting prepared.dir.", printable(m.Folder.Path), l.Name)
		}
	}
	has, err := m.Store.HasCopies(ctx, m.Folder.Path)
	if err != nil {
		return err
	}
	isGone := unavailable("The folder for copies, %s, isn't as it was left. Is its drive connected?", printable(m.Folder.Path))
	stat, err := os.Lstat(filepath.Join(m.Folder.Path, marker))
	switch {
	case err == nil && stat.Mode().IsRegular():
		return nil
	case err == nil:
		return unavailable("There's something called %s in the folder for copies that isn't ours.", marker)
	case !errors.Is(err, fs.ErrNotExist):
		return unavailable("The folder for copies can't be read: %v.", cause(err))
	case has && !m.Folder.Own:
		return isGone
	}
	// There's nothing yet, or somebody cleared our data directory.
	if err := os.MkdirAll(m.Folder.Path, 0o700); err != nil {
		return unavailable("The folder for copies can't be made: %v.", cause(err))
	}
	f, err := os.OpenFile(filepath.Join(m.Folder.Path, marker), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return unavailable("The server can't write to the folder for copies: %v.", cause(err))
	}
	_, err = f.WriteString(markerText)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(f.Name()) // we made it just now
		return unavailable("The server can't write to the folder for copies: %v.", cause(err))
	}
	// Some drives always say this, so it's no reason to refuse.
	if stat, err := os.Stat(m.Folder.Path); err == nil && runtime.GOOS != "windows" && stat.Mode().Perm()&0o002 != 0 && stat.Mode()&fs.ModeSticky == 0 {
		m.Log.Warn("everyone on this computer can change the folder for copies, and so what's shown instead of films", "folder", m.Folder.Path)
	}
	return nil
}

// cause leaves out the paths from an error about a file.
func cause(err error) error {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return e.Err
	}
	return err
}

func printable(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// clean deletes what a crash left behind: whatever is named like ours, but isn't
// on record as a copy that's ready. Nothing may be being made.
func (m *Manager) clean(ctx context.Context) error {
	copies, err := m.Store.LeastPlayed(ctx, m.Folder.Path)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, p := range copies {
		keep[p.Name] = true
	}
	root, err := os.OpenRoot(m.Folder.Path)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if name := e.Name(); ourName.MatchString(name) && !keep[name] && e.Type().IsRegular() {
			m.Log.Debug("deleting what was left of a copy", "file", name)
			if err := root.Remove(name); err != nil {
				// On Windows, an ffmpeg from before a crash may still have it open.
				m.Log.Warn("can't delete what was left of a copy; will try again after a restart", "file", name, "error", err)
			}
		}
	}
	return nil
}

// remove deletes the file of a copy. It's no error if it isn't there, as long as
// the folder is.
func (m *Manager) remove(p store.Prepared) error {
	if !ourName.MatchString(p.Name) || filepath.Ext(p.Name) != whole {
		return fmt.Errorf("%q isn't a copy", p.Name) // which can't be
	}
	root, err := os.OpenRoot(p.Folder)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(p.Name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// free returns how much may still be written to the drive, given that some room
// has to be left for others.
func (m *Manager) free() (int64, error) {
	dir, err := os.Open(m.Folder.Path)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	left, err := disk.Free(dir)
	return left - m.Leave, err
}

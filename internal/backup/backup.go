// Package backup keeps everything that can't be made again in one file, and puts
// it back.
package backup

import (
	"archive/tar"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/rootfile"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/version"
)

// What's in the data directory, and in a backup by the same name.
const (
	Database = "omgmedia.db"
	AppKey   = "app-passwords.key"
	TMDBKey  = "tmdb.key" // see the online package
	Profiles = "profiles"

	label    = "omgmedia-backup.json" // always first
	settings = "config.toml"
	format   = 1
	maxSmall = 1 << 20 // bytes of anything but the database
)

// keys are secrets that aren't in the database.
var keys = []string{AppKey, TMDBKey}

var profileName = regexp.MustCompile(`^` + Profiles + `/[^/\\:.][^/\\:]{0,200}\.toml$`)

type about struct {
	Format  int       `json:"format"`
	Version string    `json:"version"` // of the program
	Made    time.Time `json:"made"`
}

// Write makes a backup of a data directory, and of the file with the settings if
// there's one. The server can be running. It never replaces a file.
func Write(ctx context.Context, dataDir, config, file string) (err error) {
	database := filepath.Join(dataDir, Database)
	if _, err := os.Stat(database); err != nil {
		return fmt.Errorf("there's nothing to back up: %w", err)
	}
	if _, err := os.Lstat(file); err == nil {
		return fmt.Errorf("%s: %w", file, fs.ErrExist)
	}
	// It's made beside where it goes, under another name until it's whole.
	work, err := os.MkdirTemp(filepath.Dir(file), ".omgmedia-backup-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	copied := filepath.Join(work, Database)
	if err := store.Snapshot(ctx, database, copied); err != nil {
		return err
	}
	part := filepath.Join(work, "part")
	out, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(pack(ctx, out, dataDir, config, copied), out.Sync(), out.Close()); err != nil {
		return err
	}
	// Unlike a rename, a link never replaces what's there, but not every drive
	// can have one.
	if err := os.Link(part, file); err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, err := os.Lstat(file); err == nil {
		return fmt.Errorf("%s: %w", file, fs.ErrExist)
	}
	return os.Rename(part, file)
}

func pack(ctx context.Context, out io.Writer, dataDir, config, database string) error {
	z := gzip.NewWriter(out)
	w := tar.NewWriter(z)
	now := time.Now().UTC().Truncate(time.Second)
	head := func(name string, size int64) error {
		return w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: now, Format: tar.FormatPAX})
	}
	small := func(name string, data []byte) error {
		if len(data) > maxSmall {
			return fmt.Errorf("%s is far too large", name)
		}
		err := head(name, int64(len(data)))
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	text, err := json.Marshal(about{format, version.String(), now})
	if err == nil {
		err = small(label, append(text, '\n'))
	}
	if err != nil {
		return err
	}

	f, err := os.Open(database)
	if err != nil {
		return err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err == nil {
		err = head(Database, stat.Size())
	}
	if err == nil {
		_, err = io.Copy(w, io.LimitReader(contextReader{ctx, f}, stat.Size()))
	}
	if err != nil {
		return err
	}

	// add keeps a file of the user's, if it's there.
	add := func(name, dir, file string) error {
		f, _, err := rootfile.Open(dir, file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, file), err)
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxSmall+1))
		if err != nil {
			return err
		}
		return small(name, data)
	}
	for _, name := range keys {
		if err := add(name, dataDir, name); err != nil {
			return err
		}
	}
	profiles, err := os.ReadDir(filepath.Join(dataDir, Profiles))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range profiles {
		if name := path.Join(Profiles, e.Name()); profileName.MatchString(name) {
			if err := add(name, filepath.Join(dataDir, Profiles), e.Name()); err != nil {
				return err
			}
		}
	}
	if config != "" {
		// It may well be a link, and it's named by whoever runs this.
		data, err := os.ReadFile(config)
		if err == nil {
			err = small(settings, data)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return errors.Join(w.Close(), z.Close())
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Restore puts a backup into a data directory that has no server's data yet. It
// returns the settings that were in it, which are left for people to put back,
// and the version that made it. Nothing changes if it fails.
func Restore(ctx context.Context, file, dataDir string) (config []byte, from string, err error) {
	in, err := os.Open(file)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, "", err
	}
	for _, name := range []string{Database, Database + "-wal", Database + "-shm", Database + "-journal", AppKey, TMDBKey, Profiles} {
		if _, err := os.Lstat(filepath.Join(dataDir, name)); err == nil {
			return nil, "", fmt.Errorf("there's a server's data in %s already (%s); stop the server and move that away first", dataDir, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
	}
	work, err := os.MkdirTemp(dataDir, ".restore-")
	if err != nil {
		return nil, "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	config, from, err = unpack(ctx, in, work)
	if err != nil {
		return nil, "", fmt.Errorf("%s can't be used: %w", file, err)
	}
	if err := store.Revive(ctx, filepath.Join(work, Database)); err != nil {
		return nil, "", fmt.Errorf("%s can't be used: %w", file, err)
	}
	if err := adopt(dataDir, work); err != nil {
		return nil, "", err
	}
	// The database comes last, as that's what makes it a server's data.
	var placed []string
	for _, name := range []string{Profiles, AppKey, TMDBKey, Database} {
		at := filepath.Join(dataDir, name)
		err := os.Rename(filepath.Join(work, name), at)
		if errors.Is(err, fs.ErrNotExist) && name != Database {
			continue
		}
		if err != nil {
			for _, at := range placed { // which we made just now
				err = errors.Join(err, os.RemoveAll(at))
			}
			return nil, "", err
		}
		placed = append(placed, at)
	}
	return config, from, syncFolder(dataDir)
}

func syncFolder(dir string) error {
	if runtime.GOOS == "windows" {
		return nil // where folders can't be
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// unpack reads a backup into an empty folder. Only what Write puts in one can be
// in it.
func unpack(ctx context.Context, in io.Reader, into string) (config []byte, from string, err error) {
	z, err := gzip.NewReader(contextReader{ctx, in})
	if err != nil {
		return nil, "", errors.New("it isn't a backup of OMGMedia")
	}
	r := tar.NewReader(z)
	seen := map[string]bool{}
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("it's damaged: %w", err)
		}
		known := h.Name == label || h.Name == Database || slices.Contains(keys, h.Name) || h.Name == settings || profileName.MatchString(h.Name)
		if !known || seen[h.Name] || h.Typeflag != tar.TypeReg || (h.Name == label) != (len(seen) == 0) || len(seen) > 10_000 {
			return nil, "", errors.New("it isn't a backup of OMGMedia")
		}
		seen[h.Name] = true
		if h.Name != Database && h.Size > maxSmall {
			return nil, "", fmt.Errorf("%s in it is far too large", h.Name)
		}
		switch h.Name {
		case label:
			var a about
			if json.NewDecoder(r).Decode(&a) != nil || a.Format < 1 {
				return nil, "", errors.New("it isn't a backup of OMGMedia")
			}
			if a.Format > format {
				return nil, "", fmt.Errorf("it's from a newer version (%.50q); upgrade OMGMedia", a.Version)
			}
			from = a.Version
		case settings:
			if config, err = io.ReadAll(r); err != nil {
				return nil, "", fmt.Errorf("it's damaged: %w", err)
			}
		default:
			if err := place(r, filepath.Join(into, filepath.FromSlash(h.Name))); err != nil {
				_, corrupt := errors.AsType[flate.CorruptInputError](err)
				if corrupt || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, gzip.ErrChecksum) {
					err = fmt.Errorf("it's damaged: %w", err)
				}
				return nil, "", err
			}
		}
	}
	// What follows has the checksum of it all.
	if _, err := io.Copy(io.Discard, z); err != nil {
		return nil, "", fmt.Errorf("it's damaged: %w", err)
	}
	if !seen[Database] {
		return nil, "", errors.New("it has no database")
	}
	return config, from, nil
}

func place(r io.Reader, at string) error {
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Sync(), f.Close())
}

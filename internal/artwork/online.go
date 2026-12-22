package artwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Folder is where pictures from the internet are kept, each in a file that's
// named after what's in it. They aren't thumbnails, which come and go by
// themselves. An empty one has no pictures.
type Folder string

func (f Folder) path(hash string) (string, bool) {
	name := hash + ".jpg"
	return filepath.Join(string(f), name), f != "" && cacheName.MatchString(name)
}

// Source is a picture in the folder.
func (f Folder) Source(hash string) Source {
	return Source{identity: "online " + hash, stream: -1, load: func(context.Context) ([]byte, error) {
		path, ok := f.path(hash)
		if !ok {
			return nil, ErrNone
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNone, err)
		}
		return data, err
	}}
}

// Save keeps a picture that came from ImportOnline, and returns its hash.
func (f Folder) Save(data []byte) (hash string, err error) {
	sum := sha256.Sum256(data)
	hash = hex.EncodeToString(sum[:16])
	path, ok := f.path(hash)
	if !ok {
		return "", errors.New("there's no folder for pictures")
	}
	if err := os.MkdirAll(string(f), 0o700); err != nil {
		return "", err
	}
	part, err := os.CreateTemp(string(f), "new-*")
	if err != nil {
		return "", err
	}
	_, err = part.Write(data)
	// Synced, as the database may remember it longer than the drive does.
	if err = errors.Join(err, part.Sync(), part.Close()); err == nil {
		err = os.Rename(part.Name(), path)
	}
	if err != nil {
		return "", errors.Join(err, os.Remove(part.Name()))
	}
	return hash, nil
}

// Keep deletes every picture in the folder but those in wanted, thumbnails of
// them included. It returns those that aren't there.
func (c *Cache) Keep(wanted map[string]bool) (lost []string, err error) {
	entries, err := os.ReadDir(string(c.Online))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	there := map[string]bool{}
	var problems []error
	for _, e := range entries {
		hash, picture := strings.CutSuffix(e.Name(), ".jpg")
		picture = picture && cacheName.MatchString(e.Name())
		switch {
		case picture && wanted[hash]:
			there[hash] = true
			continue
		case picture:
			problems = append(problems, c.forget(c.Online.Source(hash)))
		case !strings.HasPrefix(e.Name(), "new-"): // not ours
			continue
		}
		problems = append(problems, os.Remove(filepath.Join(string(c.Online), e.Name())))
	}
	for hash := range wanted {
		if !there[hash] {
			lost = append(lost, hash)
		}
	}
	return lost, errors.Join(problems...)
}

// forget deletes the thumbnails of a picture.
func (c *Cache) forget(src Source) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var problems []error
	for _, size := range []Size{Thumbnail, Small, Medium} {
		path := filepath.Join(c.dir, nameOf(src, size))
		stat, err := os.Stat(path)
		if err != nil {
			continue // it was never made, or has gone
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
			continue
		}
		c.size -= stat.Size()
	}
	return errors.Join(problems...)
}

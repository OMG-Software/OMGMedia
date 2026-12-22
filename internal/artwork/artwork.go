// Package artwork makes and caches thumbnails for media items.
package artwork

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/rootfile"
)

// Size is the box a thumbnail fits inside. These are the sizes DLNA defines
// for JPEG pictures.
type Size struct{ Width, Height int }

var (
	Thumbnail = Size{160, 160}
	Small     = Size{640, 480}
	Medium    = Size{1024, 768}
)

const (
	makeTimeout = 30 * time.Second
	// version is part of every cache key. Raise it when thumbnails are made
	// differently.
	version = "1"
)

// chosenSize is what a picture that a user chose is made to fit inside. It's
// more than any thumbnail needs.
var chosenSize = Size{1600, 1600}

// onlineSize is the same for a picture from the internet: a little more than the
// largest thumbnail.
var onlineSize = Size{1024, 1024}

var (
	// ErrNone means an item has nothing to make a thumbnail from.
	ErrNone = errors.New("no artwork")
	// ErrNotPicture means that a file isn't a picture that we can read.
	ErrNotPicture = errors.New("not a picture")
)

// Source says where an item's picture comes from.
type Source struct {
	root, path  string                                // a file in a folder
	format      string                                // ffprobe's name for what it is, if that's known
	load        func(context.Context) ([]byte, error) // instead of path
	identity    string                                // changes when the picture does
	stream      int                                   // ffmpeg's number, or -1 to let it choose
	frame       bool                                  // of a video, and not a picture that was made to stand for it
	at          time.Duration                         // its position
	orientation int                                   // EXIF orientation to correct
	low         bool                                  // nobody is waiting for it
}

// Frame reports whether it's only a frame of a video, for want of anything
// better.
func (s Source) Frame() bool { return s.frame }

// Find picks the best picture for a file: one beside it, one inside it, or
// failing that a frame of the video. file and sidecar are in the folder root,
// and sidecar may be empty. fingerprint identifies the file's content.
func Find(kind media.Kind, root, file, fingerprint, sidecar string, info *media.Info) (Source, error) {
	if sidecar != "" {
		if f, stat, err := rootfile.Open(root, sidecar); err == nil {
			f.Close()
			id := fmt.Sprint(filepath.Join(root, filepath.FromSlash(sidecar)), stat.Size(), stat.ModTime().UnixNano())
			return Source{root: root, path: sidecar, identity: id, stream: -1}, nil
		}
	}
	src := Source{root: root, path: file, format: info.Format, identity: fingerprint, stream: -1}
	if kind == media.Photo {
		src.orientation = info.Orientation
		return src, nil
	}
	if cover, ok := info.CoverStream(); ok {
		src.stream = cover.Index
		return src, nil
	}
	if kind == media.Video {
		src.frame, src.at = true, info.Duration/10 // past any black opening
		return src, nil
	}
	return Source{}, ErrNone
}

// Chosen is a picture that a user chose, which came from Import. load gets it if
// it's needed.
func Chosen(hash string, load func(context.Context) ([]byte, error)) Source {
	return Source{load: load, identity: "chosen " + hash, stream: -1}
}

// Cache holds thumbnails as JPEG files, dropping the least recently used when
// they take up too much room.
type Cache struct {
	// Online is where pictures from the internet are kept.
	Online Folder

	dir     string
	limit   int64
	program string // ffmpeg

	slots chan struct{} // limits how many are made at once

	mu     sync.Mutex
	size   int64
	making map[string]*call
	failed map[string]failure
}

// failure is a picture that ffmpeg couldn't make. Trying again takes as long as
// the first time, and a list of films asks for the same ones each time it's
// opened.
type failure struct {
	err   error
	until time.Time
}

const (
	retryAfter  = 10 * time.Minute
	maxFailures = 1000
)

type call struct {
	done chan struct{}
	err  error
}

// OpenCache uses the thumbnails in dir, which is created if needed. limit is
// in bytes, and program is the ffmpeg to run.
func OpenCache(dir string, limit int64, program string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &Cache{dir: dir, limit: limit, program: program, slots: make(chan struct{}, 2), making: map[string]*call{}, failed: map[string]failure{}}
	files, err := c.files()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		c.size += f.size
	}
	return c, nil
}

// Get returns the path of a JPEG thumbnail of src, making it if necessary.
func (c *Cache) Get(ctx context.Context, src Source, size Size) (string, error) {
	name := nameOf(src, size)
	path := filepath.Join(c.dir, name)
	for {
		c.mu.Lock()
		if _, err := os.Stat(path); err == nil {
			now := time.Now()
			_ = os.Chtimes(path, now, now) // its last use; only affects what's dropped first
			c.mu.Unlock()
			return path, nil
		}
		if f, ok := c.failed[name]; ok && time.Now().Before(f.until) {
			c.mu.Unlock()
			return "", f.err
		}
		other := c.making[name]
		if other == nil {
			break // still locked
		}
		c.mu.Unlock()
		select {
		case <-other.done:
			// If whoever was making it gave up, it's our turn to try.
			if other.err != nil && !errors.Is(other.err, context.Canceled) {
				return "", other.err
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	mine := &call{done: make(chan struct{})}
	c.making[name] = mine
	c.mu.Unlock()

	data, err := c.make(ctx, src, size)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		err = c.save(path, data)
	}
	mine.err = err
	delete(c.failed, name)
	if _, itsFault := errors.AsType[*ffmpeg.ExitError](err); itsFault {
		if len(c.failed) >= maxFailures {
			clear(c.failed)
		}
		c.failed[name] = failure{err, time.Now().Add(retryAfter)}
	}
	delete(c.making, name)
	close(mine.done)
	if err != nil {
		return "", err
	}
	return path, nil
}

func nameOf(src Source, size Size) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d|%d|%d|%v", version, src.identity, src.stream, src.at, src.orientation, size))
	return hex.EncodeToString(sum[:16]) + ".jpg"
}

func (c *Cache) make(ctx context.Context, src Source, size Size) ([]byte, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, makeTimeout)
	defer cancel()

	if src.load != nil {
		data, err := src.load(ctx)
		if err != nil {
			return nil, err
		}
		path, remove, err := c.temporary(data, ".jpg")
		if err != nil {
			return nil, err
		}
		defer remove()
		src.root, src.path = c.dir, path
	}
	// The file itself is handed over, so that a link that has taken its place
	// can't show someone a picture from elsewhere.
	file, _, err := rootfile.Open(src.root, src.path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNone, err)
	}
	defer file.Close()

	args := []string{"-nostdin", "-v", "error"}
	filter := ""
	if media.KindOf(src.path) == media.Photo {
		// Only some versions of ffmpeg correct EXIF orientation themselves.
		args = append(args, "-noautorotate")
		filter = orient[src.orientation]
	}
	if src.at > 0 {
		args = append(args, "-ss", strconv.FormatFloat(src.at.Seconds(), 'f', 3, 64))
	}
	args = append(args, ffmpeg.OpenInput(cmp.Or(ffmpeg.PhotoFormat(src.path), src.format))...)
	if src.stream >= 0 {
		args = append(args, "-map", "0:"+strconv.Itoa(src.stream))
	}
	// Shrink to fit but never enlarge, allowing for pixels that aren't square,
	// and put anything transparent on white. It's done in one step, as pixels
	// that say they're a thousand times as wide as high would first make a
	// picture that's far too large for the memory.
	fit := fmt.Sprintf("min(1,min(%d/(iw*sar),%d/ih))", size.Width, size.Height)
	filter += fmt.Sprintf("scale=w='max(1,round(iw*sar*%s))':h='max(1,round(ih*%s))',setsar=1,"+
		"format=rgba,split[a][b];[a]drawbox=c=white:t=fill[w];[w][b]overlay=format=auto,format=yuvj420p", fit, fit)
	args = append(args, "-an", "-sn", "-frames:v", "1", "-vf", filter, "-q:v", "4", "-f", "mjpeg", "pipe:1")
	const most = 4 << 20
	var data []byte
	if src.low {
		data, err = ffmpeg.RunLow(ctx, file, most, c.program, args...)
	} else {
		data, err = ffmpeg.RunOn(ctx, file, nil, most, c.program, args...)
	}
	if err == nil && len(data) == 0 {
		return nil, ErrNone // nothing could be decoded
	}
	return data, err
}

// Import turns a picture that someone sent us into one to keep: a JPEG of a
// sensible size, the right way up, with nothing else in it. The error is
// ErrNotPicture if it isn't one.
func (c *Cache) Import(ctx context.Context, data []byte) ([]byte, error) {
	return c.adopt(ctx, data, chosenSize, false)
}

// ImportOnline is Import for a picture from the internet, which nobody is
// waiting for. As there may be thousands, they're smaller.
func (c *Cache) ImportOnline(ctx context.Context, data []byte) ([]byte, error) {
	return c.adopt(ctx, data, onlineSize, true)
}

func (c *Cache) adopt(ctx context.Context, data []byte, size Size, low bool) ([]byte, error) {
	extension, ok := pictureTypes[http.DetectContentType(data)]
	if !ok {
		return nil, ErrNotPicture
	}
	path, remove, err := c.temporary(data, extension)
	if err != nil {
		return nil, err
	}
	defer remove()
	jpeg, err := c.make(ctx, Source{root: c.dir, path: path, stream: -1, orientation: probe.Orientation(filepath.Join(c.dir, path)), low: low}, size)
	if _, failed := errors.AsType[*ffmpeg.ExitError](err); failed || errors.Is(err, ErrNone) {
		return nil, fmt.Errorf("%w: %w", ErrNotPicture, err)
	}
	return jpeg, err
}

var pictureTypes = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif", "image/bmp": ".bmp",
}

// temporary writes data to a file in dir for ffmpeg to read, with a name of our
// own.
func (c *Cache) temporary(data []byte, extension string) (name string, remove func(), err error) {
	f, err := os.CreateTemp(c.dir, "new-*"+extension)
	if err != nil {
		return "", nil, err
	}
	remove = func() { _ = os.Remove(f.Name()) } // it's only in the way
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		remove()
		return "", nil, err
	}
	return filepath.Base(f.Name()), remove, nil
}

// orient holds the filters that undo each EXIF orientation.
var orient = [9]string{
	2: "hflip,", 3: "hflip,vflip,", 4: "vflip,",
	5: "transpose=0,", 6: "transpose=1,", 7: "transpose=3,", 8: "transpose=2,",
}

// save writes a thumbnail, then makes room if needed. Call it with mu held.
func (c *Cache) save(path string, data []byte) error {
	tmp, err := os.CreateTemp(c.dir, "new-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	c.size += int64(len(data))
	if c.size <= c.limit {
		return nil
	}

	files, err := c.files()
	if err != nil {
		return err
	}
	slices.SortFunc(files, func(a, b file) int { return a.used.Compare(b.used) })
	c.size = 0
	for _, f := range files {
		c.size += f.size
	}
	for _, f := range files {
		if c.size <= c.limit*9/10 { // some slack, so this doesn't run every time
			break
		}
		if f.path == path {
			continue
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		c.size -= f.size
	}
	return nil
}

type file struct {
	path string
	size int64
	used time.Time
}

// files lists the cache's own files, and nothing else that may be there.
func (c *Cache) files() ([]file, error) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, err
	}
	var files []file
	for _, e := range entries {
		if !cacheName.MatchString(e.Name()) {
			continue
		}
		if stat, err := e.Info(); err == nil {
			files = append(files, file{filepath.Join(c.dir, e.Name()), stat.Size(), stat.ModTime()})
		}
	}
	return files, nil
}

var cacheName = regexp.MustCompile(`^[0-9a-f]{32}\.jpg$`)

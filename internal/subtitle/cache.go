package subtitle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

const (
	// version is part of every cache key. Raise it when tracks are taken out
	// differently.
	version = "1"

	// extractTimeout is long, as the whole film has to be read, perhaps over a
	// slow network.
	extractTimeout = 2 * time.Hour
	// wantedFor is how long after someone last asked for a film's tracks it's
	// still worth starting on them.
	wantedFor = time.Minute
	// retryAfter is how long a film that failed is left alone.
	retryAfter = time.Minute
)

var (
	// ErrPictures means that a track isn't text.
	ErrPictures = errors.New("these subtitles are pictures, not text")
	// ErrStopping means that the server is starting or stopping.
	ErrStopping = errors.New("the server is starting or stopping")
)

// Film is a film in a library.
type Film struct {
	Root, Path string
	Info       *media.Info
}

func (f Film) frameRate() float64 {
	for _, s := range f.Info.Streams {
		if s.Type == media.VideoStream && !s.Cover {
			return s.FrameRate
		}
	}
	return 0
}

// Cache reads subtitles. Files are quickly read when they're needed. But to
// get at a track inside a film, ffmpeg has to read all of it, so that's done
// once, for all its tracks, and what comes out is kept.
type Cache struct {
	dir     string
	limit   int64
	program string // ffmpeg
	log     *slog.Logger

	slot chan struct{} // so that only one film is read at a time

	mu     sync.Mutex
	ctx    context.Context // nil unless running
	wg     sync.WaitGroup
	jobs   map[string]*job
	failed map[string]failure
}

// job takes the tracks out of a film.
type job struct {
	dir    string // where they are until they're complete
	done   chan struct{}
	wanted time.Time
}

type failure struct {
	err   error
	until time.Time
}

const unfinished = "new-"

// OpenCache uses the tracks in dir, which is created if needed. limit is in
// bytes, and program is the ffmpeg to run.
func OpenCache(dir string, limit int64, program string, log *slog.Logger) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	old, err := filepath.Glob(filepath.Join(dir, unfinished+"*"))
	if err != nil {
		return nil, err
	}
	for _, path := range old {
		if err := os.RemoveAll(path); err != nil {
			return nil, err
		}
	}
	return &Cache{
		dir: dir, limit: limit, program: program, log: log, slot: make(chan struct{}, 1), jobs: map[string]*job{}, failed: map[string]failure{},
	}, nil
}

// Run lets films be read until ctx is cancelled, and then stops.
func (c *Cache) Run(ctx context.Context) error {
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	<-ctx.Done()
	c.mu.Lock()
	c.ctx = nil
	c.mu.Unlock()
	c.wg.Wait()
	return nil
}

// Cues returns the subtitles of a track. The first time that one inside a film
// is asked for, only those that have been found so far are there, and complete
// is false.
func (c *Cache) Cues(ctx context.Context, f Film, track media.Subtitle) (cues []Cue, complete bool, err error) {
	text, _, err := c.text(ctx, f, track)
	if waiting, ok := errors.AsType[*waitingError](err); ok {
		cues, err := Parse(waiting.text, f.frameRate())
		if errors.Is(err, ErrNothing) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return cues[:len(cues)-1], false, nil // half of the last may be missing
	}
	if err != nil {
		return nil, false, err
	}
	cues, err = Parse(text, f.frameRate())
	return cues, true, err
}

// All returns all the subtitles of a track, and waits for them if it has to.
func (c *Cache) All(ctx context.Context, f Film, track media.Subtitle) ([]Cue, error) {
	text, err := c.wait(ctx, f, track)
	if err != nil {
		return nil, err
	}
	return Parse(text, f.frameRate())
}

// Drawable returns the subtitles of a track for ffmpeg to draw. See Drawable.
// It waits for them if it has to.
func (c *Cache) Drawable(ctx context.Context, f Film, track media.Subtitle) (string, error) {
	text, err := c.wait(ctx, f, track)
	if err != nil {
		return "", err
	}
	return Drawable(text, f.frameRate())
}

func (c *Cache) wait(ctx context.Context, f Film, track media.Subtitle) (string, error) {
	for {
		text, done, err := c.text(ctx, f, track)
		if _, ok := errors.AsType[*waitingError](err); !ok {
			return text, err
		}
		if err := c.await(ctx, f, track, done); err != nil {
			return "", err
		}
	}
}

// await waits for a job, and keeps it wanted.
func (c *Cache) await(ctx context.Context, f Film, track media.Subtitle, done <-chan struct{}) error {
	tick := time.NewTicker(wantedFor / 3)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return nil
		case <-tick.C:
			if _, _, err := c.text(ctx, f, track); err != nil {
				if _, ok := errors.AsType[*waitingError](err); !ok {
					return err
				}
			}
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// waitingError means that a track isn't complete yet.
type waitingError struct{ text string }

func (*waitingError) Error() string { return "the subtitles are still being read" }

// text returns what's in a track, in whatever format it has. If that isn't
// complete it fails with a waitingError, and the channel is closed once it is.
func (c *Cache) text(ctx context.Context, f Film, track media.Subtitle) (string, <-chan struct{}, error) {
	if !track.Text() {
		return "", nil, ErrPictures
	}
	if track.Beside() {
		file, stat, err := stream.Open(f.Root, track.Path)
		if err != nil {
			return "", nil, err
		}
		defer file.Close()
		if stat.Size() > MaxFile {
			return "", nil, fmt.Errorf("%w: it's far too large", ErrNothing)
		}
		data, err := io.ReadAll(io.LimitReader(file, MaxFile))
		if err != nil {
			return "", nil, err
		}
		text, charset := Decode(data, track.Language)
		c.log.Debug("read subtitles", "path", track.Path, "charset", charset)
		return text, nil, nil
	}

	file, stat, err := stream.Open(f.Root, f.Path)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s|%d|%d", version, f.Root, f.Path, stat.Size(), stat.ModTime().UnixNano()))
	name := hex.EncodeToString(sum[:16])
	read := func(dir string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, strconv.Itoa(track.Index))) }

	c.mu.Lock()
	defer c.mu.Unlock()
	if data, err := read(filepath.Join(c.dir, name)); err == nil {
		file.Close()
		now := time.Now()
		_ = os.Chtimes(filepath.Join(c.dir, name), now, now) // its last use; only affects what's dropped first
		text, _ := Decode(data, track.Language)
		return text, nil, nil
	}
	if last, ok := c.failed[name]; ok && time.Now().Before(last.until) {
		file.Close()
		return "", nil, last.err
	}
	delete(c.failed, name)
	j := c.jobs[name]
	if j != nil {
		file.Close()
		j.wanted = time.Now()
	} else if j, err = c.start(name, file, f); err != nil {
		file.Close()
		return "", nil, err
	}
	data, err := read(j.dir)
	if err != nil {
		data = nil // it isn't there yet
	}
	text, _ := Decode(data[:bytes.LastIndexByte(data, '\n')+1], track.Language)
	return "", j.done, &waitingError{text}
}

// start begins to read a film. It closes file if it works. Call it with mu
// held.
func (c *Cache) start(name string, file *os.File, f Film) (*job, error) {
	if c.ctx == nil || c.ctx.Err() != nil {
		return nil, ErrStopping
	}
	ctx := c.ctx
	dir, err := os.MkdirTemp(c.dir, unfinished)
	if err != nil {
		return nil, err
	}
	j := &job{dir: dir, done: make(chan struct{}), wanted: time.Now()}
	c.jobs[name] = j
	c.wg.Go(func() {
		defer file.Close()
		err := c.extract(ctx, j, file, f)
		c.mu.Lock()
		defer c.mu.Unlock()
		if err == nil {
			err = c.keep(name, j.dir)
		}
		if err != nil {
			_ = os.RemoveAll(j.dir) // if not now, then at the next start
			if ctx.Err() == nil && !errors.Is(err, errUnwanted) {
				c.log.Warn("can't read the subtitles in a film", "path", f.Path, "error", err)
				c.failed[name] = failure{err, time.Now().Add(retryAfter)}
			}
		}
		delete(c.jobs, name)
		close(j.done)
	})
	return j, nil
}

var errUnwanted = errors.New("nobody wants them any more")

// extract copies every track of text to a file of its own, named after its
// number.
func (c *Cache) extract(ctx context.Context, j *job, file *os.File, f Film) error {
	select {
	case c.slot <- struct{}{}:
		defer func() { <-c.slot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	wanted := time.Since(j.wanted) < wantedFor
	c.mu.Unlock()
	if !wanted {
		return errUnwanted
	}
	ctx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()
	args := append([]string{"-nostdin", "-v", "error"}, ffmpeg.OpenInput(f.Info.Format)...)
	for _, s := range media.Subtitles(f.Info, nil) {
		if !s.Text() {
			continue
		}
		codec, format := "copy", "srt"
		switch s.Codec {
		case "ass", "ssa":
			format = "ass"
		case "webvtt":
			format = "webvtt"
		case "mov_text":
			codec = "srt"
		}
		// What's found can be used before the rest is, so nothing is held back.
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index), "-c", codec, "-map_metadata", "-1", "-flush_packets", "1",
			"-fs", strconv.Itoa(MaxFile), "-f", format, "file:"+filepath.Join(j.dir, strconv.Itoa(s.Index)))
	}
	start := time.Now()
	_, err := ffmpeg.RunOn(ctx, file, nil, 1<<10, c.program, args...)
	if _, ok := errors.AsType[*ffmpeg.ExitError](err); ok && found(j.dir) {
		// The film is damaged, or one of its tracks. This is what there is.
		c.log.Warn("couldn't read all the subtitles in a film", "path", f.Path, "error", err)
		err = nil
	}
	c.log.Debug("read the subtitles in a film", "path", f.Path, "took", time.Since(start))
	return err
}

// found reports whether there's anything in a folder's files.
func found(dir string) bool {
	entries, _ := os.ReadDir(dir)
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		stat, err := e.Info()
		return err == nil && stat.Size() > 0
	})
}

var entryName = regexp.MustCompile(`^[0-9a-f]{32}$`)

// keep moves what's complete to its place, and then makes room if needed. Call
// it with mu held.
func (c *Cache) keep(name, dir string) error {
	if err := os.Rename(dir, filepath.Join(c.dir, name)); err != nil {
		return err
	}
	type film struct {
		path string
		size int64
		used time.Time
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil // which is no reason not to use it
	}
	var films []film
	total := int64(0)
	for _, e := range entries {
		if !entryName.MatchString(e.Name()) {
			continue
		}
		one := film{path: filepath.Join(c.dir, e.Name())}
		if stat, err := e.Info(); err == nil {
			one.used = stat.ModTime()
		}
		files, _ := os.ReadDir(one.path)
		for _, file := range files {
			if stat, err := file.Info(); err == nil {
				one.size += stat.Size()
			}
		}
		total += one.size
		films = append(films, one)
	}
	slices.SortFunc(films, func(a, b film) int { return a.used.Compare(b.used) })
	for _, f := range films {
		if total <= c.limit {
			break
		}
		if filepath.Base(f.path) == name {
			continue
		}
		if err := os.RemoveAll(f.path); err != nil {
			c.log.Warn("can't delete old subtitles", "error", err)
			continue
		}
		total -= f.size
	}
	return nil
}

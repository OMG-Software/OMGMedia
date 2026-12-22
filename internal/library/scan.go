// Package library keeps the database in step with the media on disk.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/rootfile"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	// scanVersion is stored with every file. Raise it when probing or
	// describing files changes, and the next scan reads them all again.
	scanVersion = 4

	// settleTime is how long a file must go unmodified before it's read, so
	// that files still being copied are left alone.
	settleTime = 5 * time.Second

	batchSize  = 50
	batchDelay = time.Second // so progress shows even when files are slow

	fingerprintBlock = 64 << 10
)

// Prober reads media files. See probe.Prober.
type Prober interface {
	Probe(ctx context.Context, path string, kind media.Kind) (*media.Info, error)
}

// Scanner compares libraries with the database.
type Scanner struct {
	Store  *store.Store
	Prober Prober
	Log    *slog.Logger
	// Settle overrides settleTime in tests, where files are always new. A
	// negative value reads files however recent they are.
	Settle time.Duration
}

// Summary counts what a scan did, in files.
type Summary struct {
	Unchanged  int
	Added      int
	Updated    int // the content changed
	Moved      int
	Restored   int // were missing
	Missing    int // newly missing
	Unreadable int // of those added or updated
	Unsettled  int // left for later because they're still changing

	// Unavailable means the library's folder couldn't be read at all, for
	// example because its drive isn't mounted.
	Unavailable bool
}

// LogValue lists only what isn't zero.
func (s Summary) LogValue() slog.Value {
	var attrs []slog.Attr
	for _, c := range []struct {
		name string
		n    int
	}{
		{"unchanged", s.Unchanged}, {"added", s.Added}, {"updated", s.Updated}, {"moved", s.Moved},
		{"restored", s.Restored}, {"missing", s.Missing}, {"unreadable", s.Unreadable}, {"unsettled", s.Unsettled},
	} {
		if c.n > 0 {
			attrs = append(attrs, slog.Int(c.name, c.n))
		}
	}
	if s.Unavailable {
		attrs = append(attrs, slog.Bool("unavailable", true))
	}
	return slog.GroupValue(attrs...)
}

// Scan brings the database up to date with one library. It calls enter with
// each directory before reading it. Files that have gone are marked missing,
// never forgotten, since the cause is often an unmounted drive.
//
// Stopping part-way is safe: the next scan carries on from what was saved.
func (s *Scanner) Scan(ctx context.Context, lib store.Library, enter func(dir string)) (Summary, error) {
	var sum Summary
	known, err := s.Store.Files(ctx, lib.ID)
	if err != nil {
		return sum, err
	}
	edits, err := s.Store.LibraryEdits(ctx, lib.ID)
	if err != nil {
		return sum, err
	}
	found, err := walk(ctx, lib.Root, lib.Kind, enter)
	if ctx.Err() != nil {
		return sum, ctx.Err()
	}
	if err != nil {
		s.Log.Warn("library is unavailable", "library", lib.Name, "error", err)
		sum.Unavailable = true
		found = &listing{}
	}
	for _, dir := range found.unread {
		s.Log.Warn("can't read part of a library, so leaving it as it was", "library", lib.Name, "path", dir)
	}

	m := newMatcher(known)
	var changed []entry
	var rec store.Reconcile
	now := time.Now()
	settled := now.Add(-s.settle())
	for _, e := range found.files {
		f := m.at(e.path)
		if f != nil && f.Size == e.size && f.ModTime == e.modTime && f.ScanVersion == scanVersion {
			m.claim(f)
			if f.Missing {
				sum.Restored++
			} else {
				sum.Unchanged++
			}
			if f.Missing || f.Sidecar != e.sidecar || !sameSubtitles(f.Subtitles, e.subtitles) {
				f.Sidecar, f.Subtitles = e.sidecar, e.subtitles
				rec.Present = append(rec.Present, store.ScannedFile{File: *f})
			}
			continue
		}
		// A date in the future says nothing about whether it's still changing.
		if t := time.Unix(0, e.modTime); s.Settle >= 0 && t.After(settled) && !t.After(now) {
			m.claim(f)
			sum.Unsettled++
			continue
		}
		changed = append(changed, e)
	}
	for i := range known {
		if found.mayContain(known[i].Path) {
			m.claim(&known[i])
		}
	}

	prints, err := s.fingerprints(ctx, lib, changed)
	if err != nil {
		return sum, err
	}
	var readable []entry
	for _, e := range changed {
		if prints[e.path] == "" { // gone again, or the disk failed
			m.claim(m.at(e.path))
			sum.Unsettled++
			continue
		}
		readable = append(readable, e)
	}

	var toRead []job
	for _, match := range m.match(readable, prints) {
		e, f := match.entry, match.file
		file := store.File{Path: e.path, Fingerprint: prints[e.path]}
		if f != nil {
			file = *f
		}
		sameContent := f != nil && f.Fingerprint == prints[e.path] && f.ScanVersion == scanVersion
		file.Path, file.Size, file.ModTime, file.Sidecar, file.Subtitles = e.path, e.size, e.modTime, e.sidecar, e.subtitles
		file.Fingerprint, file.ScanVersion = prints[e.path], scanVersion
		if !sameContent {
			toRead = append(toRead, job{file: file, isNew: f == nil, edits: edits[file.ItemID]})
			continue
		}
		scanned := store.ScannedFile{File: file}
		if f.Error == "" {
			// The name and place matter as well as the content.
			info, err := s.Store.FileInfo(ctx, f.ID)
			if err != nil {
				return sum, err
			}
			if info != nil {
				scanned.Description = Describe(lib.Kind, e.path, e.modTime, info, edits[f.ItemID])
			}
		}
		rec.Present = append(rec.Present, scanned)
		switch {
		case f.Path != e.path:
			sum.Moved++
		case f.Missing:
			sum.Restored++
		default:
			sum.Unchanged++ // only its date changed
		}
	}

	for _, f := range m.unclaimed() {
		if !f.Missing {
			rec.Missing = append(rec.Missing, f.ID)
			sum.Missing++
		}
	}
	if err := s.Store.Reconcile(ctx, lib.ID, rec, time.Now()); err != nil {
		return sum, err
	}
	if err := s.readAll(ctx, lib, toRead, &sum); err != nil {
		return sum, err
	}
	if len(rec.Present)+len(rec.Missing)+len(toRead) > 0 {
		err = s.Store.Prune(ctx, lib.ID)
	}
	return sum, err
}

// sameSubtitles compares what's known, which has IDs, with what was found.
func sameSubtitles(known, found []media.Subtitle) bool {
	if len(known) != len(found) {
		return false
	}
	byPath := map[string]media.Subtitle{}
	for _, s := range known {
		s.ID = ""
		byPath[s.Path] = s
	}
	return !slices.ContainsFunc(found, func(s media.Subtitle) bool { return byPath[s.Path] != s })
}

func (s *Scanner) settle() time.Duration {
	if s.Settle != 0 {
		return s.Settle
	}
	return settleTime
}

// NewFile returns what to save about a file that has just been read, as a scan
// would. f says where it is and what its content is.
func NewFile(lib store.Library, f store.File, info *media.Info, edits store.Edits) store.ScannedFile {
	f.Error, f.ScanVersion = "", scanVersion
	return store.ScannedFile{File: f, Info: info, Description: Describe(lib.Kind, f.Path, f.ModTime, info, edits)}
}

// job is a file to probe.
type job struct {
	file  store.File
	isNew bool
	edits store.Edits
}

// readAll probes files and saves them in batches. No transaction is open
// while a file is being read.
func (s *Scanner) readAll(ctx context.Context, lib store.Library, jobs []job, sum *Summary) error {
	type result struct {
		scanned store.ScannedFile
		isNew   bool
		skip    bool
		err     error
	}
	ctx, cancel := context.WithCancel(ctx)
	results := make(chan result)
	defer func() {
		cancel()
		for range results { // wait for the probes to stop
		}
	}()
	go func() {
		defer close(results)
		parallel(jobs, func(j job) {
			if ctx.Err() != nil {
				return
			}
			scanned, ok, err := s.read(ctx, lib, j.file, j.edits)
			select {
			case results <- result{scanned, j.isNew, !ok, err}:
			case <-ctx.Done():
			}
		})
	}()

	var batch []store.ScannedFile
	save := func() error {
		err := s.Store.SaveScanned(ctx, lib.ID, batch, time.Now())
		batch = batch[:0]
		return err
	}
	tick := time.NewTicker(batchDelay)
	defer tick.Stop()
	for {
		select {
		case r, ok := <-results:
			switch {
			case !ok:
				if err := ctx.Err(); err != nil {
					return err
				}
				return save()
			case r.err != nil:
				return r.err
			case r.skip:
				sum.Unsettled++
				continue
			case r.isNew:
				sum.Added++
			default:
				sum.Updated++
			}
			if r.scanned.Error != "" {
				sum.Unreadable++
			}
			if batch = append(batch, r.scanned); len(batch) >= batchSize {
				if err := save(); err != nil {
					return err
				}
			}
		case <-tick.C:
			if err := save(); err != nil {
				return err
			}
		}
	}
}

// read probes one file. It returns false if the file changed meanwhile, or
// the problem may be temporary. It fails only if scanning can't go on.
func (s *Scanner) read(ctx context.Context, lib store.Library, f store.File, edits store.Edits) (store.ScannedFile, bool, error) {
	full := filepath.Join(lib.Root, filepath.FromSlash(f.Path))
	log := s.Log.With("library", lib.Name, "path", f.Path)
	scanned := store.ScannedFile{File: f}
	// The file has to be the one we started with, before and after. Something
	// else may have taken its place, such as a link to another folder.
	same := func() bool {
		file, stat, err := rootfile.Open(lib.Root, f.Path)
		if err != nil {
			return false
		}
		file.Close()
		return stat.Size() == f.Size && stat.ModTime().UnixNano() == f.ModTime
	}
	if !same() {
		return scanned, false, ctx.Err()
	}
	info, err := s.Prober.Probe(ctx, full, media.KindOf(f.Path))
	if !same() {
		return scanned, false, ctx.Err()
	}
	switch {
	case err == nil:
		scanned.Error = ""
		scanned.Info = info
		scanned.Description = Describe(lib.Kind, f.Path, f.ModTime, info, edits)
		return scanned, true, nil
	case ctx.Err() != nil:
		return scanned, false, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		log.Warn("gave up reading a file for now", "error", err)
		return scanned, false, nil
	}
	if _, ok := errors.AsType[*probe.UnreadableError](err); !ok {
		return scanned, false, fmt.Errorf("probe %s: %w", f.Path, err)
	}
	log.Warn("can't read a file", "error", err)
	scanned.Error = err.Error()
	return scanned, true, nil
}

// fingerprints returns a value for each entry that identifies its content.
// Those that can't be read are left out.
func (s *Scanner) fingerprints(ctx context.Context, lib store.Library, entries []entry) (map[string]string, error) {
	prints := make(map[string]string, len(entries))
	var mu sync.Mutex
	parallel(entries, func(e entry) {
		if ctx.Err() != nil {
			return
		}
		print, err := fingerprint(lib.Root, e.path, e.size)
		if err != nil {
			s.Log.Warn("can't read a file for now", "library", lib.Name, "path", e.path, "error", err)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		prints[e.path] = print
	})
	return prints, ctx.Err()
}

// fingerprint hashes a file's size with its first and last blocks. Hashing
// everything would take hours on a large library.
func fingerprint(root, name string, size int64) (string, error) {
	f, _, err := rootfile.Open(root, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return Fingerprint(f, size)
}

// Fingerprint returns a value that identifies a file's content.
func Fingerprint(f *os.File, size int64) (string, error) {
	h := sha256.New()
	fmt.Fprintln(h, size)
	if _, err := io.CopyN(h, io.NewSectionReader(f, 0, size), min(size, fingerprintBlock)); err != nil {
		return "", err
	}
	if size > fingerprintBlock {
		tail := min(size-fingerprintBlock, fingerprintBlock)
		if _, err := io.Copy(h, io.NewSectionReader(f, size-tail, tail)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16]), nil
}

// parallel calls f for each item, a few at a time. More would only make a
// spinning disk seek.
func parallel[T any](items []T, f func(T)) {
	next := make(chan T)
	var wg sync.WaitGroup
	for range min(4, runtime.NumCPU(), len(items)) {
		wg.Go(func() {
			for item := range next {
				f(item)
			}
		})
	}
	for _, item := range items {
		next <- item
	}
	close(next)
	wg.Wait()
}

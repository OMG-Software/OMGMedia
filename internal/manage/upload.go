package manage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/disk"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

const (
	// MaxPart is the most that can be sent at once. A part counts only when
	// all of it has arrived, so smaller ones lose less if the connection does.
	MaxPart = 64 << 20

	maxUploads      = 200      // unfinished ones, together
	maxSubtitleSize = 10 << 20 // more than any real one
	keepFree        = 256 << 20
	abandonedAfter  = 7 * 24 * time.Hour
	sweepEvery      = time.Hour
)

// Uploads arrive in parts. Each is checked and safely on the disk before it
// counts, and the file stays in our own folder until it's complete and has
// proved to be media. So a scan never sees half a file.

// transfer is a part that's arriving, or something else that needs an upload
// to itself.
type transfer struct {
	stop func()
	done chan struct{}
}

// claim takes an upload for as long as it takes to call the result. A part
// that's still arriving is cut off. It's nearly always from a connection that
// broke, which only one side knows about yet.
func (m *Manager) claim(ctx context.Context, id string, stop func()) (release func(), err error) {
	for {
		m.mu.Lock()
		other := m.transfers[id]
		if other == nil {
			mine := &transfer{stop: stop, done: make(chan struct{})}
			if m.transfers == nil {
				m.transfers = map[string]*transfer{}
			}
			m.transfers[id] = mine
			m.mu.Unlock()
			return func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				delete(m.transfers, id)
				close(mine.done)
			}, nil
		}
		m.mu.Unlock()
		other.stop()
		select {
		case <-other.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func partial(u store.Upload) string {
	return path.Join(uploadFolder, u.ID+strings.ToLower(path.Ext(u.Name)))
}

// Start begins an upload. u says what it is and where it goes; the rest is
// filled in.
func (m *Manager) Start(ctx context.Context, u store.Upload) (store.Upload, error) {
	folder, err := folderPath(u.Folder)
	if err != nil {
		return u, err
	}
	if err := checkName(u.Name); err != nil {
		return u, err
	}
	u.Folder = folder
	err = m.with(ctx, u.LibraryID, func(ctx context.Context, p *place) error {
		isMedia := p.lib.Kind.Accepts(media.KindOf(u.Name))
		isText := p.lib.Kind.Accepts(media.Video) && subtitle.IsFile(u.Name)
		switch {
		case !isMedia && !isText:
			return refuse(Invalid, "A %s library can't hold that kind of file.", p.lib.Kind)
		case u.Size <= 0:
			return refuse(Invalid, "The file is empty.")
		case u.Size > m.MaxUpload, !isMedia && u.Size > maxSubtitleSize:
			return refuse(TooLarge, "That file is too large to upload.")
		}
		if err := p.vacant(folder, u.Name); err != nil {
			return err
		}
		all, err := m.Store.Uploads(ctx)
		if err != nil {
			return err
		}
		if len(all) >= maxUploads {
			return refuse(TooLarge, "There are too many unfinished uploads. Finish or discard some first.")
		}
		need := u.Size + keepFree
		for _, other := range all {
			need += other.Size - other.Received // it may be on another drive, but it's better to be careful
		}
		if err := p.roomFor(need); err != nil {
			return err
		}
		if err := p.ensure(uploadFolder); err != nil {
			return err
		}
		u.ID, u.Received, u.Checksum, u.Updated = strings.ToLower(rand.Text()), 0, 0, time.Now()
		return m.Store.AddUpload(ctx, u)
	})
	return u, err
}

func errTaken(name string) error {
	return refuse(Taken, "There's already something called “%s” there.", printable(name))
}

// vacant fails if a new file can't have this name in a folder, which needn't be
// there yet. On a drive that ignores case, that also goes for a name that only
// differs in case.
func (p *place) vacant(folder, name string) error {
	// Lstat follows links on the way, and one could lead out of the library.
	for i, r := range folder + "/" {
		if r != '/' || folder == "." {
			continue
		}
		stat, err := p.root.Lstat(folder[:i])
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !stat.IsDir() {
			return errNoFolder(folder[:i])
		}
	}
	_, err := p.root.Lstat(path.Join(folder, name))
	if err == nil {
		return errTaken(name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (p *place) roomFor(size int64) error {
	dir, err := p.root.Open(ownFolder)
	if err != nil {
		return err
	}
	defer dir.Close()
	left, err := disk.Free(dir)
	if err != nil {
		return err
	}
	if left < size {
		return refuse(NoSpace, "There isn't enough room on the library's drive.")
	}
	return nil
}

// Part is a piece of a file.
type Part struct {
	Offset   int64 // where it goes
	Size     int64
	Checksum uint32 // CRC-32, as zlib has it
	Body     io.Reader
	// Stop makes a read from Body that's waiting fail.
	Stop func()
}

// Receive adds a part to an upload, or nothing at all if any of it is missing
// or wrong. The upload that it returns says where to go on from, even if there
// was an error of the kind Offset.
func (m *Manager) Receive(ctx context.Context, id string, part Part) (u store.Upload, err error) {
	release, err := m.claim(ctx, id, part.Stop)
	if err != nil {
		return u, err
	}
	defer release()
	if u, err = m.Store.Upload(ctx, id); err != nil {
		return u, err
	}
	if part.Size <= 0 || part.Size > MaxPart || part.Size > u.Size-u.Received {
		return u, refuse(Invalid, "That isn't a part of the file.")
	}
	if part.Offset != u.Received {
		return u, errOffset
	}
	p, err := m.open(ctx, u.LibraryID)
	if err != nil {
		return u, err
	}
	defer p.root.Close()
	if !p.lib.Writable {
		return u, errReadOnly
	}
	f, err := p.openPartial(u)
	if err != nil {
		return u, err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return u, err
	}
	if size < u.Received {
		// Someone has been at it. There's no telling what's left.
		u.Received, u.Checksum, u.Updated = 0, 0, time.Now()
		return u, errors.Join(errOffset, f.Truncate(0), m.Store.SaveUpload(ctx, u))
	}
	checksum, err := receive(f, u, part)
	if err != nil {
		// This also cuts off what a crash left after the last whole part.
		return u, errors.Join(err, f.Truncate(u.Received))
	}
	u.Received, u.Checksum, u.Updated = u.Received+part.Size, checksum, time.Now()
	return u, m.Store.SaveUpload(context.WithoutCancel(ctx), u)
}

var errOffset = refuse(Offset, "The upload goes on from another place.")

// receive writes a part to a file and makes sure that it's right. It returns
// the checksum of everything up to there.
func receive(f *os.File, u store.Upload, part Part) (checksum uint32, err error) {
	if err := f.Truncate(u.Received); err != nil {
		return 0, err
	}
	sum, total := crc32.NewIEEE(), &running{u.Checksum}
	n, err := io.CopyBuffer(io.MultiWriter(io.NewOffsetWriter(f, u.Received), sum, total), io.LimitReader(part.Body, part.Size), make([]byte, 256<<10))
	switch {
	case disk.Full(err):
		return 0, refuse(NoSpace, "There isn't enough room on the library's drive.")
	case errors.Is(err, syscall.EFBIG):
		return 0, refuse(TooLarge, "The library's drive can't hold a file that large.")
	case err != nil:
		return 0, fmt.Errorf("receive a part of a file: %w", err)
	case n != part.Size:
		return 0, refuse(Changed, "Part of the file didn't arrive.")
	case sum.Sum32() != part.Checksum:
		return 0, refuse(Changed, "Part of the file was damaged on the way.")
	}
	return total.sum, f.Sync()
}

// running is a checksum that carries on from an earlier one.
type running struct{ sum uint32 }

func (r *running) Write(p []byte) (int, error) {
	r.sum = crc32.Update(r.sum, crc32.IEEETable, p)
	return len(p), nil
}

// openPartial opens the file that an upload is kept in, and makes it if it
// isn't there.
func (p *place) openPartial(u store.Upload) (*os.File, error) {
	if err := p.ensure(uploadFolder); err != nil {
		return nil, err
	}
	name := partial(u)
	f, err := p.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		if !p.isFile(name) {
			return nil, refuse(Unavailable, "There's something in the way of the upload.")
		}
		f, err = p.root.OpenFile(name, os.O_RDWR, 0)
	}
	return f, err
}

// Finish checks a complete upload and moves it into the library. It returns
// the new item, or 0 for subtitles. name is what to call it instead, or "".
// If something else has its name by now, the upload is kept.
func (m *Manager) Finish(ctx context.Context, user, id, name string) (itemID int64, err error) {
	release, err := m.claim(ctx, id, func() {})
	if err != nil {
		return 0, err
	}
	defer release()
	u, err := m.Store.Upload(ctx, id)
	if err != nil {
		return 0, err
	}
	if u.Received != u.Size {
		return 0, errOffset
	}
	if name != "" && name != u.Name {
		if err := checkName(name); err != nil {
			return 0, err
		}
		if !strings.EqualFold(path.Ext(name), path.Ext(u.Name)) {
			return 0, refuse(Invalid, "The name has to end with %s.", path.Ext(u.Name))
		}
		u.Name = name
		if err := m.Store.SaveUpload(ctx, u); err != nil {
			return 0, err
		}
	}
	// This can take a while, so it's done before anything has to wait for us.
	ready, err := m.check(ctx, u)
	if bad, ok := errors.AsType[*badUpload](err); ok {
		// It can never be of any use, so don't keep it.
		return 0, errors.Join(refuse(Invalid, "“%s” %s, so it wasn't added.", printable(u.Name), bad.what), m.discard(ctx, u))
	}
	if err != nil {
		return 0, err
	}
	err = m.with(ctx, u.LibraryID, func(ctx context.Context, p *place) error {
		itemID, err = m.add(ctx, p, u, user, ready)
		return err
	})
	return itemID, m.after(u.LibraryID, err)
}

// badUpload means that a file isn't what it seemed to be.
type badUpload struct{ what string }

func (e *badUpload) Error() string { return "it " + e.what }

// checked is what's known about a complete upload. info is nil for subtitles.
type checked struct {
	file store.File
	info *media.Info
}

// check reads a complete upload in the same way as a scan would.
func (m *Manager) check(ctx context.Context, u store.Upload) (c checked, err error) {
	p, err := m.open(ctx, u.LibraryID)
	if err != nil {
		return c, err
	}
	defer p.root.Close()
	name := partial(u)
	f, err := p.openPartial(u)
	if err != nil {
		return c, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return c, err
	}
	if stat.Size() != u.Size {
		u.Received, u.Checksum = 0, 0
		return c, errors.Join(errOffset, m.Store.SaveUpload(ctx, u))
	}
	if !p.lib.Kind.Accepts(media.KindOf(u.Name)) {
		data, err := io.ReadAll(io.LimitReader(f, maxSubtitleSize))
		if err != nil {
			return c, err
		}
		text, _ := subtitle.Decode(data, "")
		if _, err := subtitle.Parse(text, 25); err != nil {
			return c, &badUpload{"has no subtitles that can be read"}
		}
	} else if c.info, err = m.Prober.Probe(ctx, p.full(name), media.KindOf(u.Name)); err != nil {
		if e, ok := errors.AsType[*probe.UnreadableError](err); ok {
			m.Log.Warn("an uploaded file can't be read", "library", p.lib.Name, "name", u.Name, "error", e)
			return c, &badUpload{"isn't a file that can be played"}
		}
		return c, err
	}
	// Photos without a date inside go by the file's.
	if err := p.root.Chtimes(name, time.Time{}, u.Modified); err != nil {
		return c, err
	}
	if stat, err = f.Stat(); err != nil {
		return c, err
	}
	c.file = store.File{Size: stat.Size(), ModTime: stat.ModTime().UnixNano()}
	c.file.Fingerprint, err = library.Fingerprint(f, stat.Size())
	return c, errors.Join(err, f.Sync())
}

func (m *Manager) add(ctx context.Context, p *place, u store.Upload, user string, ready checked) (itemID int64, err error) {
	to := path.Join(u.Folder, u.Name)
	if err := p.vacant(u.Folder, u.Name); err != nil {
		return 0, err
	}
	c := store.Change{LibraryID: p.lib.ID, Action: store.Add, Moves: []store.Move{{From: partial(u), To: to}}, Ref: u.ID, User: user}
	var file store.ScannedFile
	if ready.info != nil {
		f := ready.file
		f.Path = to
		// It may be a file that went missing. Then it's that one again, just as
		// if a scan had found it.
		if f.ID, f.ItemID, err = m.lost(ctx, p, f.Fingerprint); err != nil {
			return 0, err
		}
		edits, err := m.Store.ItemEdits(ctx, f.ItemID)
		if err != nil {
			return 0, err
		}
		file, c.FileID = library.NewFile(p.lib, f, ready.info, edits), f.ID
	} else if ok, err := p.hasFilmFor(u.Folder, u.Name); err != nil {
		return 0, err
	} else if !ok {
		return 0, refuse(Invalid, "There's no film for “%s” in that folder. Its name has to start with the film's.", printable(u.Name))
	}

	if c, err = m.Store.Begin(ctx, c); err != nil {
		return 0, err
	}
	if err := m.at("recorded"); err != nil {
		return 0, err
	}
	if err := m.moveAll(p, c.Moves); err != nil {
		if errors.Is(err, errCrash) || errors.Is(err, errStuck) {
			return 0, err
		}
		return 0, errors.Join(err, m.Store.Cancel(ctx, c))
	}
	if err := m.at("moved"); err != nil {
		return 0, err
	}
	if ready.info == nil {
		return 0, errors.Join(m.Store.DeleteUpload(ctx, u.ID), m.Store.Cancel(ctx, c))
	}
	return m.Store.Relocated(ctx, c, file, time.Now())
}

// lost finds the one missing file with this content.
func (m *Manager) lost(ctx context.Context, p *place, fingerprint string) (fileID, itemID int64, err error) {
	files, err := m.Store.Files(ctx, p.lib.ID)
	if err != nil {
		return 0, 0, err
	}
	files = slices.DeleteFunc(files, func(f store.File) bool { return f.Fingerprint != fingerprint })
	if len(files) != 1 || !files[0].Missing {
		return 0, 0, nil
	}
	return files[0].ID, files[0].ItemID, nil
}

// hasFilmFor reports whether subtitles would be found if they were in a
// folder.
func (p *place) hasFilmFor(folder, name string) (bool, error) {
	entries, err := p.list(folder)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	for _, e := range entries {
		if e.Type().IsRegular() && media.KindOf(e.Name()) == media.Video {
			if beside, _ := (subtitle.Files{Beside: []string{name}}).For(e.Name(), false); len(beside) > 0 {
				return true, nil
			}
		}
	}
	return false, err
}

// Discard gives up an upload, and deletes what has arrived of it.
func (m *Manager) Discard(ctx context.Context, id string) error {
	release, err := m.claim(ctx, id, func() {})
	if err != nil {
		return err
	}
	defer release()
	u, err := m.Store.Upload(ctx, id)
	if err != nil {
		return err
	}
	return m.discard(ctx, u)
}

func (m *Manager) discard(ctx context.Context, u store.Upload) error {
	p, err := m.open(ctx, u.LibraryID)
	if err != nil {
		return err
	}
	defer p.root.Close()
	if name := partial(u); p.isFolder(uploadFolder) && p.isFile(name) {
		if err := p.root.Remove(name); err != nil {
			return refuse(Unavailable, "What has arrived can't be deleted: %v.", cause(err))
		}
	}
	return m.Store.DeleteUpload(ctx, u.ID)
}

// Forget deletes the unfinished uploads of a library that's about to be
// removed, as nobody would know about them afterwards. What's in its trash
// stays, because that's somebody's media.
func (m *Manager) Forget(ctx context.Context, libraryID int64) {
	m.sweep(ctx, func(u store.Upload) bool { return u.LibraryID == libraryID })
}

// Run deletes uploads that have been abandoned, now and then, until ctx is
// cancelled.
func (m *Manager) Run(ctx context.Context) error {
	ticker := time.NewTicker(sweepEvery)
	defer ticker.Stop()
	for {
		m.sweep(ctx, func(u store.Upload) bool { return time.Since(u.Updated) > abandonedAfter })
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *Manager) sweep(ctx context.Context, unwanted func(store.Upload) bool) {
	all, err := m.Store.Uploads(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.Log.Error("can't look for abandoned uploads", "error", err)
		}
		return
	}
	for _, u := range all {
		if !unwanted(u) {
			continue
		}
		if err := m.Discard(ctx, u.ID); err != nil {
			m.Log.Info("can't delete an unfinished upload yet", "name", u.Name, "error", err)
			continue
		}
		m.Log.Info("deleted an unfinished upload", "name", u.Name)
	}
}

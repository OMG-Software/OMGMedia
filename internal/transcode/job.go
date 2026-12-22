package transcode

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

const (
	// aheadTime and aheadBytes are how far a job gets ahead of whoever is
	// watching. Bytes are for devices, which take a stream as it comes.
	aheadTime  = 90 * time.Second
	aheadBytes = 64 << 20
	// pieceBytes is the size of the files that a stream for devices is kept
	// in. Segments of HLS are divided by time.
	pieceBytes = 4 << 20

	maxReaders   = 8         // of one job
	stalledAfter = time.Hour // for a device that keeps its connection, but doesn't read
)

// Job is one conversion. Its results are for whoever asked, and for others who
// want exactly the same.
type Job struct {
	ID string
	// Start is the place in the film where the results start.
	Start time.Duration

	m      *Manager
	key    string
	source Source
	plan   playback.Decision
	dir    string

	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{} // closed once nothing is left of it

	mu      sync.Mutex
	changed chan struct{} // closed, and replaced, when anything below changes
	owners  map[string]Owner
	pieces  []piece // on the disk now
	number  int     // of the first of them
	breaks  int     // how many before the first started a new part
	parts   [][]byte
	size    int64 // of all pieces
	length  time.Duration
	taken   int   // the number after that of the last piece anyone took
	ended   bool  // there's no more to come
	err     error // why there's nothing to play
	readers int
	waiting int // how many wait for the first piece
	used    time.Time
	encoder *encoder // nil for software, or if the picture isn't converted

	// To work out the speed.
	process *ffmpeg.Process
	base    time.Duration // what was done before this process
	busy    time.Duration
	since   time.Time // when it last started to work, or zero while it waits
}

// ItemID says which item this is a conversion of.
func (j *Job) ItemID() int64 { return j.source.ItemID }

var errNothing = errors.New("ffmpeg made nothing")

// piece is a part of the result, in a file of its own.
type piece struct {
	size   int64
	length time.Duration // for HLS
	part   int           // which of parts it needs
	whole  bool          // nothing will be added to it
}

func newJob(m *Manager, r Request, key string) *Job {
	id := newID()
	j := &Job{
		ID: id, Start: r.Start, m: m, key: key, source: r.Source, plan: r.Plan, dir: m.dirOf(id), done: make(chan struct{}),
		changed: make(chan struct{}), owners: map[string]Owner{r.Owner.ID: r.Owner}, used: time.Now(),
	}
	j.ctx, j.cancel = context.WithCancelCause(m.ctx)
	return j
}

// Container returns what the result is.
func (j *Job) Container() string { return j.plan.Container }

// Context ends when the job does.
func (j *Job) Context() context.Context { return j.ctx }

// change makes a change, and tells everyone who's waiting for one.
func (j *Job) change(do func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	do()
	close(j.changed)
	j.changed = make(chan struct{})
}

// await waits until ready, which is called with mu held, returns true. If
// limit isn't 0, that's how long it waits at most.
func (j *Job) await(ctx context.Context, limit time.Duration, ready func() bool) error {
	var late <-chan time.Time
	if limit > 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		late = timer.C
	}
	for {
		j.mu.Lock()
		ok, changed := ready(), j.changed
		j.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-changed:
		case <-late:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-j.ctx.Done():
			return j.over()
		}
	}
}

// over says why a job has ended.
func (j *Job) over() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.err != nil {
		return j.err
	}
	if cause := context.Cause(j.ctx); errors.Is(cause, ErrStopped) {
		return cause
	}
	return ErrNotFound
}

// ready waits until there's something to play.
func (j *Job) ready(ctx context.Context) error {
	j.mu.Lock()
	j.waiting++
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.waiting--
		j.used = time.Now()
	}()
	return j.await(ctx, 0, func() bool { return len(j.pieces) > 0 && (j.pieces[0].whole || j.plan.Container != media.HLS) })
}

// fresh reports whether someone could still start from the beginning.
func (j *Job) fresh() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.ctx.Err() == nil && j.err == nil && j.number == 0
}

func (j *Job) ownedBy(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, ok := j.owners[id]
	return ok
}

func (j *Job) ownerList() []Owner {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.SortedFunc(maps.Values(j.owners), func(a, b Owner) int { return strings.Compare(a.Name, b.Name) })
}

func (j *Job) adopt(o Owner) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.owners[o.ID], j.used = o, time.Now()
}

// abandon ends the job if nobody but this owner wanted it.
func (j *Job) abandon(owner string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.owners[owner]; !ok {
		return
	}
	delete(j.owners, owner)
	if len(j.owners) == 0 {
		j.cancel(errUnwanted)
	}
}

func (j *Job) forGuests() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.all(func(o Owner) bool { return o.Guest })
}

func (j *Job) all(is func(Owner) bool) bool {
	for _, o := range j.owners {
		if !is(o) {
			return false
		}
	}
	return true
}

// unused returns how long nobody has asked for anything.
func (j *Job) unused(now time.Time) time.Duration {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.all(func(o Owner) bool { return !o.Keep }) {
		return 0
	}
	return now.Sub(j.used)
}

func (j *Job) idle(now time.Time) bool {
	limit := idleAfter
	if j.forGuests() {
		limit = guestIdleAfter
	}
	j.mu.Lock()
	if j.readers+j.waiting > 0 {
		limit = stalledAfter
	}
	j.mu.Unlock()
	return j.unused(now) >= limit
}

// run converts everything, and then waits until nobody wants the result.
func (j *Job) run(before []*Job) {
	defer j.m.forget(j)
	defer j.m.live.set(j, false)
	defer close(j.done)
	defer j.cancel(nil)
	for _, other := range before {
		<-other.done
	}
	defer os.RemoveAll(j.dir)
	if j.ctx.Err() != nil {
		return
	}
	err := os.Mkdir(j.dir, 0o700)
	if err == nil {
		err = j.convert()
	}
	if j.ctx.Err() != nil {
		return
	}
	if err == nil && len(j.pieces) == 0 { // nobody else changes that
		err = errNothing
	}
	if err != nil {
		j.m.Log.Warn("can't convert", "item", j.source.ItemID, "error", err)
		j.change(func() { j.err = &FailedError{Err: err} })
		return
	}
	j.change(func() { j.ended = true })
	j.m.live.set(j, false)
	<-j.ctx.Done()
}

// convert runs ffmpeg. If some hardware lets us down, it carries on without.
func (j *Job) convert() error {
	if err := j.prepareText(); err != nil {
		return err
	}
	var failed []*encoder
	for {
		e := j.m.choose(j.plan, failed)
		j.mu.Lock()
		j.encoder, j.base = e, j.reached()
		from := j.base
		j.mu.Unlock()
		err := j.once(e, from)
		if j.ctx.Err() != nil || err == nil {
			return nil
		}
		_, itsFault := errors.AsType[*ffmpeg.ExitError](err)
		j.mu.Lock()
		reached, some := j.reached(), len(j.pieces) > 0
		j.mu.Unlock()
		if itsFault && e != nil {
			j.m.Log.Warn("hardware encoding failed", "encoder", e.name, "at", (j.Start + reached).String(), "error", err)
			failed = append(failed, e)
			j.m.distrust(e)
		}
		switch {
		case itsFault && e != nil && (!some || canJoin(j.plan.Container)):
			// Carry on with something else.
		case itsFault && e == nil && some:
			// The file is probably damaged. This is as far as it plays.
			j.m.Log.Warn("converting ended early", "item", j.source.ItemID, "at", (j.Start + reached).String(), "error", err)
			return nil
		default:
			return err
		}
	}
}

const drawnFile = ffmpeg.OtherName

// prepareText puts the text to draw onto the picture, if any, in a file. The
// first time, that can take as long as reading the whole film.
func (j *Job) prepareText() error {
	track := j.plan.Drawn()
	if track == nil || !track.Text() {
		return nil
	}
	text, err := j.m.Subtitles.Drawable(j.ctx, subtitle.Film{Root: j.source.Root, Path: j.source.Path, Info: j.source.Info}, *track)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(j.dir, drawnFile), []byte(text), 0o600)
}

// canJoin reports whether what two processes made can be played as one.
func canJoin(container string) bool {
	switch container {
	case media.HLS, media.MPEGTS, media.MP3, media.ADTS:
		return true
	}
	return false
}

// reached returns how much has been converted, from the start of the job. Call
// it with mu held.
func (j *Job) reached() time.Duration {
	if j.plan.Container == media.HLS {
		return j.length
	}
	if j.process != nil {
		return j.base + j.process.Made()
	}
	return j.base
}

// once runs one process until it has nothing more to say.
func (j *Job) once(e *encoder, from time.Duration) error {
	file, _, err := stream.Open(j.source.Root, j.source.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	ctx, cancel := context.WithCancel(j.ctx)
	defer cancel()
	var text *os.File
	if track := j.plan.Drawn(); track != nil && track.Text() {
		if text, err = os.Open(filepath.Join(j.dir, drawnFile)); err != nil {
			return err
		}
		defer text.Close()
	}
	p, err := ffmpeg.Start(ctx, j.m.FFmpeg, file, text, arguments(j.source.Info, j.plan, j.Start+from, from, e, j.m.canToneMap())...)
	if err != nil {
		return err
	}
	j.change(func() { j.process, j.since = p, time.Now() })
	if j.plan.Container == media.HLS {
		err = j.divide(p.Output)
	} else {
		err = j.pour(p.Output)
	}
	if err != nil {
		cancel() // there's no use in the rest
	}
	failure := p.Wait()
	j.change(func() {
		j.rest()
		j.base, j.process = j.reached(), nil
	})
	// If ffmpeg failed, that's why its output made no sense.
	if _, ok := errors.AsType[*ffmpeg.ExitError](failure); ok || err == nil {
		return failure
	}
	return err
}

// rest stops the clock that measures speed. Call it with mu held.
func (j *Job) rest() {
	if !j.since.IsZero() {
		j.busy += time.Since(j.since)
		j.since = time.Time{}
	}
}

// hold waits while there's enough to be going on with, or too much on the disk.
// The process waits too, as nobody reads what it writes.
func (j *Job) hold() error {
	allowed := j.m.allowance()
	var drop []int
	for {
		wait := false
		j.mu.Lock()
		// What has been played makes room, but isn't thrown away before that:
		// it's what going back a little needs.
		for j.size > allowed/2 && j.number < j.taken-1 && len(j.pieces) > 1 && j.pieces[0].whole {
			j.size -= j.pieces[0].size
			if j.pieces[1].part != j.pieces[0].part {
				j.breaks++
			}
			drop = append(drop, j.number)
			j.pieces = j.pieces[1:]
			j.number++
		}
		var ahead int64
		var playing time.Duration
		waiting := 0 // pieces that nobody has taken yet
		for i, p := range j.pieces {
			if j.number+i >= j.taken && p.whole {
				waiting++
				ahead += p.size
				playing += p.length
			}
		}
		if waiting > 0 && (j.size > allowed || playing > aheadTime || (j.plan.Container != media.HLS && ahead > min(aheadBytes, allowed/2))) {
			wait = true
			j.rest()
		} else if j.since.IsZero() {
			j.since = time.Now()
		}
		changed := j.changed
		j.mu.Unlock()
		j.m.live.set(j, !wait)
		for _, n := range drop {
			_ = os.Remove(j.file(n)) // if not now, then with the rest
		}
		drop = nil
		if !wait {
			return nil
		}
		select {
		case <-changed:
		case <-j.ctx.Done():
			return context.Cause(j.ctx)
		}
	}
}

func (j *Job) file(n int) string { return filepath.Join(j.dir, strconv.Itoa(n)) }

// create starts a new piece. Only the goroutine that converts calls it, and
// whatever else changes pieces.
func (j *Job) create(part int) (*os.File, error) {
	j.mu.Lock()
	n := j.number + len(j.pieces)
	j.mu.Unlock()
	f, err := os.OpenFile(j.file(n), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		j.change(func() { j.pieces = append(j.pieces, piece{part: part}) })
	}
	return f, err
}

func (j *Job) grow(n int64, length time.Duration) {
	j.change(func() {
		last := &j.pieces[len(j.pieces)-1]
		last.size += n
		last.length += length
		j.size += n
		j.length += length
	})
}

func (j *Job) finishPiece() {
	j.change(func() {
		if len(j.pieces) > 0 {
			j.pieces[len(j.pieces)-1].whole = true
		}
	})
}

// pour keeps a stream for devices.
func (j *Job) pour(r io.Reader) error {
	buf := make([]byte, 64<<10)
	var out *os.File
	var size int64
	defer func() {
		if out != nil {
			out.Close()
			j.finishPiece()
		}
	}()
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if out == nil {
				if err := j.hold(); err != nil {
					return err
				}
				if out, err = j.create(0); err != nil {
					return err
				}
				size = 0
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			j.grow(int64(n), 0)
			if size += int64(n); size >= pieceBytes {
				err := out.Close()
				out = nil
				j.finishPiece()
				if err != nil {
					return err
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

var errTooLarge = errors.New("a moment of the film takes more room than a whole conversion may")

// divide keeps a stream for browsers, in segments that start with a whole
// picture.
func (j *Job) divide(r io.Reader) error {
	f := fragments{r: bufio.NewReaderSize(r, 64<<10)}
	start, err := f.start()
	if err == io.EOF {
		return nil // it made nothing
	}
	if err != nil {
		return err
	}
	var part int
	j.change(func() { part, j.parts = len(j.parts), append(j.parts, start) })
	goal, most := segmentLength(j.plan)
	var out *os.File
	var length time.Duration
	var size int64
	made := 0
	allowed := j.m.allowance()
	finish := func() error {
		if out == nil {
			return nil
		}
		err := out.Close()
		out, length, size = nil, 0, 0
		made++
		j.finishPiece()
		return err
	}
	defer finish()
	for {
		if err := j.hold(); err != nil {
			return err
		}
		next, err := f.next()
		if err == io.EOF {
			return finish()
		}
		if err != nil {
			return err
		}
		enough := goal
		if made < 3 {
			enough = firstSegments // to start playing sooner
		}
		// A file can say that its pictures last no time at all, so length alone
		// wouldn't keep a piece from filling the disk.
		own := int64(len(next.header)) + next.media
		if own > allowed {
			return errTooLarge
		}
		if (next.whole && length >= enough) || (length > 0 && length+next.length > most) || (size > 0 && size+own > allowed/2) {
			if err := finish(); err != nil {
				return err
			}
		}
		if out == nil {
			if out, err = j.create(part); err != nil {
				return err
			}
		}
		if _, err := out.Write(next.header); err != nil {
			return err
		}
		if _, err := io.CopyN(out, f.r, next.media); err != nil {
			return fmt.Errorf("%w: %w", errMP4, err)
		}
		length += next.length
		size += own
		j.grow(own, next.length)
	}
}

// State is what a job is doing.
type State string

const (
	Starting   State = "starting"
	Converting State = "converting"
	Waiting    State = "waiting" // it's far enough ahead
	Finished   State = "finished"
)

// Status describes a job to an admin.
type Status struct {
	ID       string
	ItemID   int64
	Title    string
	For      []string // the names of its owners
	Decision playback.Decision
	Encoder  string // for the picture, if that's converted
	State    State
	Start    time.Duration
	Reached  time.Duration // the place in the film that it has got to
	Duration time.Duration // of the film
	Speed    float64       // how much faster than playing it, or 0 if that's not known yet
}

func (j *Job) status() Status {
	owners := j.ownerList()
	j.mu.Lock()
	defer j.mu.Unlock()
	s := Status{
		ID: j.ID, ItemID: j.source.ItemID, Title: j.source.Title, Decision: j.plan, State: Converting,
		Start: j.Start, Reached: j.Start + j.reached(), Duration: j.source.Info.Duration,
	}
	for _, o := range owners {
		if !slices.Contains(s.For, o.Name) {
			s.For = append(s.For, o.Name)
		}
	}
	if j.plan.Video != nil && !j.plan.Video.Copy {
		s.Encoder = Software
		if j.encoder != nil {
			s.Encoder = j.encoder.name
		}
	}
	switch {
	case j.ended:
		s.State = Finished
	case len(j.pieces) == 0:
		s.State = Starting
	case j.since.IsZero():
		s.State = Waiting
	}
	busy := j.busy
	if !j.since.IsZero() {
		busy += time.Since(j.since)
	}
	if busy > 100*time.Millisecond {
		s.Speed = j.reached().Seconds() / busy.Seconds()
	}
	return s
}

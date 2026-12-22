// Package transcode converts films and music as they're played, with ffmpeg.
//
// ffmpeg writes to a pipe, and what we read goes into short files that are
// thrown away once they've been played. When there's enough to be going on
// with we stop reading, which makes ffmpeg wait. So it never runs far ahead,
// never fills the disk, and can't outlive us.
package transcode

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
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
	// idleAfter is how long nobody may ask for anything before a job ends. A
	// browser asks every few seconds, but only once a minute in a hidden tab.
	idleAfter = 3 * time.Minute
	// guestIdleAfter is the same for devices. Some look at the start of a
	// film, and then ask for it again to play it.
	guestIdleAfter = 20 * time.Second
	// spareAfter is how long something may be paused before it has to make way
	// for someone else, if there's no more room. It starts again when it's
	// wanted.
	spareAfter = time.Minute
	// refuseFor is how long something that an admin stopped can't be started
	// again, as many devices try to at once.
	refuseFor = time.Minute

	sweepEvery  = 5 * time.Second
	seekTimeout = 10 * time.Second
	// maxSeeks is how many places to start can be looked for at once, for guests
	// and for users.
	maxSeeks = 2
)

var (
	ErrOff      = errors.New("converting is turned off")
	ErrBusy     = errors.New("too much is being converted already")
	ErrStopped  = errors.New("an admin stopped it")
	ErrStopping = errors.New("the server is starting or stopping")
	ErrNotFound = errors.New("no such conversion")

	errUnwanted = errors.New("nobody wants it any more")
)

// FailedError means that ffmpeg couldn't convert something.
type FailedError struct{ Err error }

func (e *FailedError) Error() string { return "it couldn't be converted: " + e.Err.Error() }
func (e *FailedError) Unwrap() error { return e.Err }

// Config is what a Manager needs.
type Config struct {
	FFmpeg, FFprobe string // programs
	// Dir is where conversions are kept while they're played. Everything in it
	// is deleted at the start.
	Dir string
	// DiskLimit is the most that they may take up together, in bytes.
	DiskLimit int64
	// MaxJobs is how many can run at once. 0 turns converting off.
	MaxJobs int
	// Encoder is what may convert pictures: Auto, Software, or one kind of
	// hardware.
	Encoder string
	// Subtitles reads those that are to be drawn onto a film.
	Subtitles *subtitle.Cache
	Log       *slog.Logger
}

// Manager runs the conversions.
type Manager struct {
	Config

	// candidates lists the encoders to try. Tests supply their own.
	candidates func() []*encoder
	recheck    chan struct{} // holds one signal to try the encoders again
	checked    chan struct{} // closed once it's known what ffmpeg can do
	live       gate          // open while nothing is converted for anyone
	// These have a place for each search for where to start.
	seeks, guestSeeks chan struct{}

	mu       sync.Mutex
	ctx      context.Context // nil unless running
	wg       sync.WaitGroup
	jobs     []*Job               // oldest first
	refused  map[string]time.Time // what an admin stopped, and until when
	stopped  map[string]time.Time // the IDs of jobs that an admin stopped
	encoders []*encoder           // best first
	toneMap  bool                 // whether ffmpeg can
	cantDraw bool                 // whether ffmpeg can't draw text
	proved   bool                 // whether the last three are known
	// noSoftware means that ffmpeg can't convert pictures without hardware.
	noSoftware bool
}

// New makes a manager, and clears away anything that a crash left behind.
func New(c Config) (*Manager, error) {
	m := &Manager{Config: c, recheck: make(chan struct{}, 1), checked: make(chan struct{}), refused: map[string]time.Time{}, stopped: map[string]time.Time{}, toneMap: true, seeks: make(chan struct{}, maxSeeks), guestSeeks: make(chan struct{}, maxSeeks)}
	m.candidates = func() []*encoder { return candidates(c.Encoder) }
	// Only what we made ourselves, in case the setting is wrong.
	old, err := filepath.Glob(filepath.Join(c.Dir, jobPrefix+"*"))
	if err != nil {
		return nil, err
	}
	for _, dir := range old {
		// Windows keeps a folder that a program uses, and an ffmpeg from before
		// the crash may take a moment to end. Then it goes the next time.
		if err := os.RemoveAll(dir); err != nil && runtime.GOOS != "windows" {
			return nil, err
		}
	}
	return m, os.MkdirAll(c.Dir, 0o700)
}

// Outputs returns the containers to offer a browser or a device, best first.
func (m *Manager) Outputs(inBrowser bool) []string {
	switch {
	case m == nil || m.MaxJobs == 0:
		return nil
	case inBrowser:
		return []string{media.HLS}
	}
	// Nearly every TV plays MPEG-TS as it arrives, and fewer the others.
	return []string{media.MPEGTS, media.Matroska, media.MP4, media.MP3, media.ADTS}
}

// Run finds out what the hardware can do, and lets conversions start until ctx
// is cancelled. Then it ends them all.
func (m *Manager) Run(ctx context.Context) error {
	if m.MaxJobs == 0 {
		return nil
	}
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.ctx = nil
		m.mu.Unlock()
		m.wg.Wait()
	}()
	m.wg.Go(func() {
		for {
			m.prove(ctx)
			select {
			case <-m.recheck:
			case <-ctx.Done():
				return
			}
		}
	})
	ticker := time.NewTicker(sweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			m.sweep(now)
		}
	}
}

// Source is a library's file.
type Source struct {
	ItemID     int64
	Title      string
	Root, Path string
	Info       *media.Info
}

// Owner is who something is converted for.
type Owner struct {
	ID   string // of a page in a browser, a cast session or a device
	Name string // for admins
	// Jobs is how many it may have at once. Another takes the place of the
	// oldest.
	Jobs int
	// Guest means that anyone on the network can be one, or that it's a music
	// app, which fetches songs before they're played. Guests always leave room
	// for someone who's waiting for a film.
	Guest bool
	// Keep means to carry on until Release, even if nothing is asked for.
	Keep bool
}

// Request asks for something to be converted.
type Request struct {
	Owner  Owner
	Source Source
	Plan   playback.Decision // Remux or Transcode
	Start  time.Duration     // from where
}

// Open starts to convert something, or joins in if that's being done already.
// It returns once there's something to play. The place where the job starts can
// be a little before the one asked for, as a picture that isn't converted can't
// start just anywhere.
func (m *Manager) Open(ctx context.Context, r Request) (*Job, error) {
	if m == nil || m.MaxJobs == 0 {
		return nil, ErrOff
	}
	m.mu.Lock()
	err := m.refuses(r)
	m.mu.Unlock()
	if err != nil {
		return nil, err // before looking for where to start, which takes time
	}
	file, stat, err := stream.Open(r.Source.Root, r.Source.Path)
	if err != nil {
		return nil, err
	}
	r.Start, err = m.snap(ctx, file, r)
	file.Close()
	if err != nil {
		return nil, err
	}
	plan := r.Plan
	plan.Reasons = nil // they don't change the result
	if drawn := plan.Drawn(); drawn != nil {
		plan.Subtitle = &playback.Subtitle{Track: *drawn, How: playback.Draw}
	} else {
		plan.Subtitle = nil // what goes beside a film doesn't either
	}
	key, err := json.Marshal([]any{r.Source.Root, r.Source.Path, stat.Size(), stat.ModTime().UnixNano(), plan, r.Start})
	if err != nil {
		return nil, err
	}
	j, err := m.join(r, string(key))
	if err != nil {
		return nil, err
	}
	return j, j.ready(ctx)
}

func refusal(owner string, item int64) string { return owner + "\x00" + strconv.FormatInt(item, 10) }

// refuses fails if nothing can be started for someone now. Call it with mu held.
func (m *Manager) refuses(r Request) error {
	if m.ctx == nil || m.ctx.Err() != nil {
		return ErrStopping
	}
	if time.Now().Before(m.refused[refusal(r.Owner.ID, r.Source.ItemID)]) {
		return ErrStopped
	}
	return nil
}

// join finds a job, or starts it.
func (m *Manager) join(r Request, key string) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.refuses(r); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(m.jobs, func(j *Job) bool { return j.key == key && j.fresh() })
	if i >= 0 {
		j := m.jobs[i]
		j.adopt(r.Owner)
		m.disown(r.Owner, j)
		return j, nil
	}
	m.disown(r.Owner, nil)
	if err := m.makeRoom(r.Owner); err != nil {
		return nil, err
	}
	// It waits for these, so that there are never more than the limit.
	ending := slices.DeleteFunc(slices.Clone(m.jobs), func(j *Job) bool { return j.ctx.Err() == nil })
	j := newJob(m, r, key)
	m.jobs = append(m.jobs, j)
	m.live.set(j, true)
	m.wg.Go(func() { j.run(ending) })
	return j, nil
}

// disown takes an owner's oldest jobs away, to leave it with no more than it
// may have, counting keep or one that's about to start. Call it with mu held.
func (m *Manager) disown(o Owner, keep *Job) {
	var its []*Job
	for _, j := range m.current() {
		if j != keep && j.ownedBy(o.ID) {
			its = append(its, j)
		}
	}
	for len(its) > max(o.Jobs, 1)-1 {
		its[0].abandon(o.ID)
		its = its[1:]
	}
}

// current returns the jobs that haven't been told to end. Call it with mu held.
func (m *Manager) current() []*Job {
	return slices.DeleteFunc(slices.Clone(m.jobs), func(j *Job) bool { return j.ctx.Err() != nil })
}

// makeRoom ends whatever has gone unused the longest, if there's no room for
// one more. Call it with mu held.
func (m *Manager) makeRoom(o Owner) error {
	live := m.current()
	guests := slices.DeleteFunc(slices.Clone(live), func(j *Job) bool { return !j.forGuests() })
	from := live
	if o.Guest && len(guests) >= max(1, m.MaxJobs-1) {
		from = guests
	} else if len(live) < m.MaxJobs {
		return nil
	}
	var spare *Job
	longest := spareAfter
	for _, j := range from {
		if unused := j.unused(time.Now()); unused >= longest {
			spare, longest = j, unused
		}
	}
	if spare == nil && o.Guest {
		spare = surplus(guests, o.ID)
	}
	if spare == nil {
		return ErrBusy
	}
	m.Log.Info("ending a paused conversion to make room", "item", spare.source.ItemID)
	spare.cancel(errUnwanted)
	return nil
}

// surplus returns a job of a guest who has several, for one who has none. It's
// the one that was used the longest ago.
func surplus(guests []*Job, newcomer string) *Job {
	has := map[string][]*Job{}
	for _, j := range guests {
		if owners := j.ownerList(); len(owners) == 1 {
			has[owners[0].ID] = append(has[owners[0].ID], j)
		}
	}
	if len(has[newcomer]) > 0 {
		return nil
	}
	var spare *Job
	longest := time.Duration(-1)
	for _, its := range has {
		for _, j := range its {
			if unused := j.unused(time.Now()); len(its) > 1 && unused > longest {
				spare, longest = j, unused
			}
		}
	}
	return spare
}

// Release ends whatever an owner has, unless someone else wants it too.
func (m *Manager) Release(owner string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		j.abandon(owner)
	}
}

// Find returns a job by its ID. It fails with ErrStopped if an admin stopped
// it, and otherwise with ErrNotFound.
func (m *Manager) Find(id string) (*Job, error) {
	if m == nil {
		return nil, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.current() {
		if j.ID == id {
			return j, nil
		}
	}
	if _, ok := m.stopped[id]; ok {
		return nil, ErrStopped
	}
	return nil, ErrNotFound
}

// Stop ends a job for everyone who's watching, and keeps them from starting it
// again for a while.
func (m *Manager) Stop(id string) error {
	j, err := m.Find(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	until := time.Now().Add(refuseFor)
	for _, o := range j.ownerList() {
		m.refused[refusal(o.ID, j.source.ItemID)] = until
	}
	m.stopped[id] = until
	j.cancel(ErrStopped)
	return nil
}

// List describes the jobs, oldest first.
func (m *Manager) List() []Status {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Status
	for _, j := range m.current() {
		all = append(all, j.status())
	}
	return all
}

// wantedFor is how long after someone last asked for a piece of a conversion it
// still counts as being played. A browser asks once a minute in a hidden tab,
// and never if it has been closed.
const wantedFor = 75 * time.Second

// Using says who a file is being converted for. file is its full path.
func (m *Manager) Using(file string) []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []string
	for _, j := range m.current() {
		if filepath.Join(j.source.Root, filepath.FromSlash(j.source.Path)) != file || j.unused(time.Now()) >= wantedFor {
			continue
		}
		for _, o := range j.ownerList() {
			if !slices.Contains(all, o.Name) {
				all = append(all, o.Name)
			}
		}
	}
	return all
}

// sweep ends the jobs that nobody uses any more.
func (m *Manager) sweep(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.current() {
		if j.idle(now) {
			m.Log.Debug("ending a conversion that nobody is using", "item", j.source.ItemID)
			j.cancel(errUnwanted)
		}
	}
	for _, old := range []map[string]time.Time{m.refused, m.stopped} {
		for k, until := range old {
			if now.After(until) {
				delete(old, k)
			}
		}
	}
}

// forget takes a job off the list once it has ended.
func (m *Manager) forget(j *Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs = slices.DeleteFunc(m.jobs, func(other *Job) bool { return other == j })
}

// snap returns where a job can really start. A picture that's sent as it is has
// to start with a whole frame, of which there may only be one every few
// seconds. It picks the last one before the start asked for.
func (m *Manager) snap(ctx context.Context, file *os.File, r Request) (time.Duration, error) {
	start := max(r.Start, 0)
	if d := r.Source.Info.Duration; d > 0 && start >= d {
		start = 0
	}
	if start == 0 || r.Plan.Video == nil || !r.Plan.Video.Copy {
		return start.Truncate(time.Millisecond), nil
	}
	places := m.seeks
	if r.Owner.Guest {
		places = m.guestSeeks // anyone can be one, so they mustn't keep users waiting
	}
	select {
	case places <- struct{}{}:
		defer func() { <-places }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, seekTimeout)
	defer cancel()
	const slack = time.Millisecond // times are rounded in most kinds of file
	out, err := ffmpeg.RunOn(ctx, file, nil, 1<<20, m.FFprobe, append([]string{
		"-v", "error", "-select_streams", strconv.Itoa(r.Plan.Video.Index), "-of", "json",
		// From there, on from the start of the file, for this many packets.
		"-read_intervals", "+" + seconds(start+slack) + "%+#600",
		"-show_entries", "packet=pts_time,flags:format=start_time",
	}, ffmpeg.OpenInput(r.Source.Info.Format)...)...)
	var found struct {
		Packets []struct {
			Time  string `json:"pts_time"`
			Flags string `json:"flags"`
		}
		Format struct {
			Start string `json:"start_time"`
		}
	}
	if err == nil {
		err = json.Unmarshal(out, &found)
	}
	if err != nil {
		m.Log.Debug("can't look for a place to start", "item", r.Source.ItemID, "error", err)
		return start, nil
	}
	first := parseSeconds(found.Format.Start)
	best := time.Duration(-1)
	for _, p := range found.Packets {
		if !strings.HasPrefix(p.Flags, "K") || p.Time == "" || p.Time == "N/A" {
			continue
		}
		at := max(0, parseSeconds(p.Time)-first)
		if best >= 0 && at > start+slack {
			break
		}
		best = at // or the first one after it, if there's none before
	}
	if best < 0 {
		return start, nil
	}
	return best, nil
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 6, 64) }

func parseSeconds(s string) time.Duration {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f > -1e9 && f < 1e9) {
		return 0
	}
	return time.Duration(f * float64(time.Second)).Round(time.Microsecond)
}

const jobPrefix = "job-"

func newID() string { return strings.ToLower(rand.Text()) }

func (m *Manager) dirOf(id string) string { return filepath.Join(m.Dir, jobPrefix+id) }

// allowance is how much of the disk one job may use.
func (m *Manager) allowance() int64 { return m.DiskLimit / int64(m.MaxJobs) }

// Limit returns how many jobs can run at once, or 0 if converting is turned
// off.
func (m *Manager) Limit() int {
	if m == nil {
		return 0
	}
	return m.MaxJobs
}

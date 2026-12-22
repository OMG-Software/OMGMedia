package transcode

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/ffmpeg"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/stream"
)

// careful converts pictures better than when someone is waiting. It's always
// done in software, which gives more for the same size than hardware does. See
// D74 in the plan for what was measured.
var careful = &encoder{name: Software, codec: "libx264", format: "yuv420p", options: []string{"-preset", "medium", "-crf", "20"}}

// CantPrepareError is a reason why this server can't make some copy now, that
// has nothing to do with the film itself. It's written for people.
type CantPrepareError struct{ Reason string }

func (e *CantPrepareError) Error() string { return e.Reason }

// gate keeps what's done in the background from getting in the way of what
// people are waiting for.
type gate struct {
	mu   sync.Mutex
	busy map[*Job]bool
	open chan struct{} // closed when nothing is busy; nil if that's now
}

// set says whether a job is converting something at the moment.
func (g *gate) set(j *Job, busy bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !busy {
		delete(g.busy, j)
		if len(g.busy) == 0 && g.open != nil {
			close(g.open)
			g.open = nil
		}
		return
	}
	if g.busy == nil {
		g.busy = map[*Job]bool{}
	}
	g.busy[j] = true
	if g.open == nil {
		g.open = make(chan struct{})
	}
}

// closed returns a channel that's closed once nobody is waiting for anything,
// or nil if that's so now.
func (g *gate) closed() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

// Preparation is a copy that's being made. Its methods may be called from any
// goroutine.
type Preparation struct {
	mu      sync.Mutex
	process *ffmpeg.Process
	made    time.Duration
	paused  bool
	busy    time.Duration
	since   time.Time
}

// Progress is how far a copy has got.
type Progress struct {
	Reached time.Duration // the place in the film
	Speed   float64       // times as fast as it plays, or 0 if that's not known yet
	Paused  bool          // for someone who's playing something that's converted
}

// Progress returns how far it is.
func (p *Preparation) Progress() Progress {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.process != nil {
		p.made = p.process.Made()
	}
	busy := p.busy
	if !p.since.IsZero() {
		busy += time.Since(p.since)
	}
	now := Progress{Reached: p.made, Paused: p.paused}
	if busy > 100*time.Millisecond {
		now.Speed = p.made.Seconds() / busy.Seconds()
	}
	return now
}

func (p *Preparation) pause(paused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.paused = paused
	if paused && !p.since.IsZero() {
		p.busy += time.Since(p.since)
		p.since = time.Time{}
	} else if !paused && p.since.IsZero() {
		p.since = time.Now()
	}
}

func (p *Preparation) use(process *ffmpeg.Process) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if process == nil {
		p.made = p.process.Made()
	}
	p.process = process
}

// Prepare converts a whole file to MP4, and writes it to out, in a form that
// Index has to finish. It lets everything else on the computer go first, and
// stands still while something is converted for someone who's playing it.
//
// It's up to the caller to make only one at a time. The file is open until this
// returns.
func (m *Manager) Prepare(ctx context.Context, s Source, plan playback.Decision, out io.Writer, p *Preparation) error {
	if m == nil || m.MaxJobs == 0 {
		return ErrOff
	}
	if err := m.canPrepare(ctx, plan); err != nil {
		return err
	}
	if err := m.quiet(ctx, p); err != nil {
		return err
	}
	file, _, err := stream.Open(s.Root, s.Path)
	if err != nil {
		return err
	}
	defer file.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	process, err := ffmpeg.StartLow(ctx, m.FFmpeg, file, arguments(s.Info, plan, 0, 0, careful, m.canToneMap())...)
	if err != nil {
		return err
	}
	p.use(process)
	err = m.copyQuietly(ctx, out, process.Output, p)
	if err != nil {
		cancel() // there's no use in the rest
	}
	failure := process.Wait()
	p.use(nil)
	if _, ok := errors.AsType[*ffmpeg.ExitError](failure); ok || err == nil {
		return failure
	}
	return err
}

// canPrepare waits until it's known what ffmpeg can do, and whether that's
// enough.
func (m *Manager) canPrepare(ctx context.Context, plan playback.Decision) error {
	select {
	case <-m.checked:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	if plan.Video == nil || plan.Video.Copy {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.noSoftware:
		return &CantPrepareError{"this server's ffmpeg can't convert pictures, which needs libx264"}
	case plan.Video.ToneMap && !m.toneMap:
		// A film would look pale for as long as the copy is there, even once
		// there's an ffmpeg that can do better.
		return &CantPrepareError{"this server's ffmpeg can't convert HDR colours, which needs zscale"}
	}
	return nil
}

// quiet waits until nothing is being converted for anyone.
func (m *Manager) quiet(ctx context.Context, p *Preparation) error {
	for {
		open := m.live.closed()
		p.pause(open != nil)
		if open == nil {
			return nil
		}
		select {
		case <-open:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// Quiet waits until nothing is being converted for anyone. It's for other things
// that are done in the background.
func (m *Manager) Quiet(ctx context.Context) error { return m.quiet(ctx, &Preparation{}) }

// copyQuietly copies what a process makes. While nobody reads that, the process
// has to wait, which works on every system and loses nothing.
func (m *Manager) copyQuietly(ctx context.Context, out io.Writer, in io.Reader, p *Preparation) error {
	buf := make([]byte, 64<<10)
	for {
		if err := m.quiet(ctx, p); err != nil {
			return err
		}
		n, err := in.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
		}
		switch {
		case ctx.Err() != nil: // which closes what it reads
			return context.Cause(ctx)
		case err == io.EOF:
			return nil
		case err != nil:
			return err
		}
	}
}

// Index finishes what Prepare wrote: it makes a file called name in folder with
// the same in it, and its index at the front. Then players know all about it
// as soon as they open it. There must be nothing by that name yet.
func (m *Manager) Index(ctx context.Context, made *os.File, folder, name string) error {
	if _, err := made.Seek(0, io.SeekStart); err != nil { // on some systems, ffmpeg goes on from here
		return err
	}
	return ffmpeg.Rewrite(ctx, m.FFmpeg, made, folder, name, append(ffmpeg.OpenInput("mov"),
		"-map", "0", "-c", "copy", "-map_metadata", "-1", "-movflags", "+faststart", "-f", media.MP4)...)
}

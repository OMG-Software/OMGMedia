package transcode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/playback"
)

const (
	firstSegments = 2 * time.Second
	// headStart is how many segments the first playlist should have, and
	// headStartWait how long to wait for them. With only one, a player would
	// have to ask again at once.
	headStart     = 3
	headStartWait = time.Second
)

// segmentLength returns how long segments should be, and how long they can be.
// We decide where whole pictures go when we convert, but otherwise some films
// only have one every ten seconds, or fewer.
func segmentLength(plan playback.Decision) (goal, most time.Duration) {
	if plan.Video != nil && plan.Video.Copy {
		return 5 * time.Second, 20 * time.Second
	}
	return 4 * time.Second, 8 * time.Second
}

// Playlist returns the HLS playlist as it is now. It starts at Start, and grows
// as the job goes on.
func (j *Job) Playlist(ctx context.Context) ([]byte, error) {
	err := j.await(ctx, headStartWait, func() bool {
		whole := len(j.pieces)
		if whole > 0 && !j.pieces[whole-1].whole {
			whole--
		}
		return j.number > 0 || whole >= headStart || j.ended
	})
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.used = time.Now()
	var b bytes.Buffer
	_, most := segmentLength(j.plan)
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n", int(math.Ceil(most.Seconds())))
	b.WriteString("#EXT-X-START:TIME-OFFSET=0\n") // and not with the newest, as for live television
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", j.number, j.breaks)
	part := -1
	for i, p := range j.pieces {
		if !p.whole {
			break
		}
		if p.part != part {
			if part >= 0 {
				b.WriteString("#EXT-X-DISCONTINUITY\n")
			}
			fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"start-%d.mp4\"\n", p.part)
			part = p.part
		}
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%d.m4s\n", p.length.Seconds(), j.number+i)
	}
	if j.ended {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	return b.Bytes(), nil
}

// Segment returns one of the files that the playlist lists.
func (j *Job) Segment(name string) (io.ReadSeekCloser, error) {
	if text, ok := strings.CutPrefix(name, "start-"); ok {
		n, err := number(text, ".mp4")
		j.mu.Lock()
		defer j.mu.Unlock()
		if err != nil || n >= len(j.parts) {
			return nil, ErrNotFound
		}
		j.used = time.Now()
		return memory{bytes.NewReader(j.parts[n])}, nil
	}
	n, err := number(name, ".m4s")
	if err != nil {
		return nil, err
	}
	f, err := j.take(n)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func number(name, suffix string) (int, error) {
	text, ok := strings.CutSuffix(name, suffix)
	n, err := strconv.Atoi(text)
	if !ok || err != nil || n < 0 || strconv.Itoa(n) != text {
		return 0, ErrNotFound
	}
	return n, nil
}

type memory struct{ *bytes.Reader }

func (memory) Close() error { return nil }

// take opens a piece that's whole, and notes that someone got that far.
func (j *Job) take(n int) (*os.File, error) {
	var f *os.File
	err := ErrNotFound
	j.change(func() {
		if i := n - j.number; i >= 0 && i < len(j.pieces) && j.pieces[i].whole {
			f, err = os.Open(j.file(n))
			j.taken, j.used = max(j.taken, n+1), time.Now()
		}
	})
	return f, err
}

// Read returns the result from its beginning, as one stream. Reading waits for
// what hasn't been made yet. The error is io.EOF only if everything was read.
func (j *Job) Read(ctx context.Context) (io.ReadCloser, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.number > 0 || j.ctx.Err() != nil {
		return nil, ErrNotFound
	}
	if j.readers >= maxReaders {
		return nil, ErrBusy
	}
	j.readers++
	j.used = time.Now()
	return &reader{j: j, ctx: ctx}, nil
}

// Send answers a request with the whole result, as it's made. An error means
// that nothing has been sent yet. The caller sets the headers.
func (j *Job) Send(w http.ResponseWriter, r *http.Request, status int) error {
	in, err := j.Read(r.Context())
	if err != nil {
		return err
	}
	defer in.Close()
	// A device that's paused doesn't read, so that writing to it waits. If the
	// job ends, that has to end too.
	control := http.NewResponseController(w)
	stop := context.AfterFunc(j.ctx, func() { _ = control.SetWriteDeadline(time.Now()) })
	defer func() {
		if !stop() {
			_ = control.SetWriteDeadline(time.Time{}) // or it would cut off what's sent next
		}
	}()
	w.WriteHeader(status)
	_ = control.Flush()
	if _, err := io.CopyBuffer(struct{ io.Writer }{w}, in, make([]byte, 64<<10)); err != nil {
		if r.Context().Err() == nil {
			j.m.Log.Info("stopped sending a converted item", "item", j.source.ItemID, "error", err)
		}
		panic(http.ErrAbortHandler) // or it would seem to be complete
	}
	return nil
}

type reader struct {
	j    *Job
	ctx  context.Context
	n    int // the piece it's at
	at   int64
	file *os.File
	shut bool
}

var errTooSlow = errors.New("what comes next has been thrown away")

func (r *reader) Read(p []byte) (int, error) {
	for {
		var size int64
		var whole, gone, end bool
		look := func() bool {
			i := r.n - r.j.number
			gone = i < 0
			if gone || i >= len(r.j.pieces) {
				end = !gone && r.j.ended
				return gone || end
			}
			size, whole = r.j.pieces[i].size, r.j.pieces[i].whole
			return size > r.at || whole
		}
		if err := r.j.await(r.ctx, 0, look); err != nil {
			return 0, err
		}
		switch {
		case end:
			return 0, io.EOF
		case gone && r.file == nil:
			return 0, errTooSlow
		}
		if r.file == nil {
			var err error
			// It may have been thrown away since, but not if this is being read.
			if r.file, err = os.Open(r.j.file(r.n)); err != nil {
				return 0, err
			}
			r.j.change(func() { r.j.taken = max(r.j.taken, r.n) })
		}
		n, err := r.file.Read(p)
		if n > 0 {
			r.at += int64(n)
			r.j.mu.Lock()
			r.j.used = time.Now()
			r.j.mu.Unlock()
			return n, nil
		}
		if err != nil && err != io.EOF {
			return 0, err
		}
		if gone || whole {
			r.file.Close()
			r.file, r.at = nil, 0
			r.n++
			r.j.change(func() { r.j.taken = max(r.j.taken, r.n) })
		}
	}
}

func (r *reader) Close() error {
	r.j.mu.Lock()
	defer r.j.mu.Unlock()
	if r.shut {
		return nil
	}
	r.shut = true
	r.j.readers--
	r.j.used = time.Now()
	if r.file != nil {
		return r.file.Close()
	}
	return nil
}

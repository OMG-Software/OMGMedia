// Package fakefcast is a pretend FCast receiver for tests. It speaks the same
// protocol, and fetches what it's given as a real one would, but then only acts
// as if it's playing. It can also be slow, silent and awkward.
//
// It's modelled on the source of the released receivers, not on a running one.
// Where they differ, it does as the app for computers in version 4, and as the
// older one, which webOS has too, in versions 2 and 3.
package fakefcast

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fcast"
	"github.com/OMG-Software/OMGMedia/internal/fcast/flat"
)

// Behaviour is how a receiver differs from a perfect one.
type Behaviour struct {
	Delay  time.Duration // before each answer
	Silent bool          // it accepts connections, but never answers

	StartDelay time.Duration // before it plays what it was given
	CantPlay   bool          // it fails to play whatever it's given
	OnlyPlays  string        // it fails to play addresses that don't end with this

	NoSubtitles bool // it turns down those beside a film
	PausesAtEnd bool // it says that it's paused when it gets to the end, as Android's does
	WrongKey    bool // it uses another key than the one that it announces
	Older       bool // it says that it speaks version 3, whatever it announces
}

// The states, by their numbers in version 4.
const (
	idle      = 0
	buffering = 1
	playing   = 2
	paused    = 3
	ended     = 4
)

var stateNames = [...]string{"IDLE", "BUFFERING", "PLAYING", "PAUSED", "ENDED"}

// The messages of version 4, by their numbers.
const (
	load                 = 1
	progressChanged      = 2
	volumeChanged        = 3
	playbackStateChanged = 4
	senderIntroduction   = 6
	receiverIntroduction = 7
	stopPlayback         = 8
	addSubtitleSource    = 16
	failed               = 23

	unsupportedFormat = 5
	invalidState      = 7
)

// Config is what a Receiver needs.
type Config struct {
	Version int          // the newest that it speaks
	HTTP    *http.Client // fetches what it plays
	Log     *slog.Logger
}

// Receiver is a pretend FCast receiver.
type Receiver struct {
	Config
	right, wrong tls.Certificate
	key          string

	wg sync.WaitGroup

	mu        sync.Mutex
	ctx       context.Context // nil unless it's running
	behaviour Behaviour
	conns     map[*client]bool // all of them
	clients   map[*client]bool // those that got through

	item       item
	state      int
	position   time.Duration // at since
	since      time.Time
	duration   time.Duration
	growing    bool // the list that it plays isn't complete yet
	generation int  // goes up with each change, so that old timers can tell
	level      float64

	calls     []string
	fetches   []int
	subtitles string
}

type item struct {
	Container string            `json:"container"`
	URL       string            `json:"url"`
	Time      float64           `json:"time"`
	Volume    *float64          `json:"volume,omitempty"`
	Metadata  map[string]any    `json:"metadata,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// New makes a receiver.
func New(c Config) (*Receiver, error) {
	r := &Receiver{Config: c, conns: map[*client]bool{}, clients: map[*client]bool{}, level: 1}
	var err error
	if r.right, err = selfSigned(); err != nil {
		return nil, err
	}
	if r.wrong, err = selfSigned(); err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(r.right.Certificate[0])
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	r.key = base64.StdEncoding.EncodeToString(sum[:])
	return r, nil
}

func selfSigned() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "receiver"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// Text is what the receiver announces.
func (r *Receiver) Text() []string {
	if r.Version >= 4 {
		return []string{"v=4", "fp=" + r.key}
	}
	return []string{fmt.Sprint("version=", r.Version), "appName=Pretend receiver", "appVersion=1.0"}
}

// Serve answers whoever connects to a listener, until ctx is cancelled.
func (r *Receiver) Serve(ctx context.Context, l net.Listener) error {
	r.mu.Lock()
	r.ctx = ctx
	r.mu.Unlock()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		raw, err := l.Accept()
		if err != nil {
			r.mu.Lock()
			r.ctx = nil
			for c := range r.conns {
				c.close()
			}
			r.mu.Unlock()
			r.wg.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		c := &client{r: r, raw: raw, c: raw, version: 2, out: make(chan packet, 64), done: make(chan struct{})}
		r.mu.Lock()
		r.conns[c] = true
		r.mu.Unlock()
		r.wg.Go(c.serve)
	}
}

type packet struct {
	op   fcast.Opcode
	body []byte
	due  time.Time
}

// client is one connection.
type client struct {
	r       *Receiver
	raw, c  net.Conn
	version int
	out     chan packet
	once    sync.Once
	done    chan struct{}

	events bool // it wants to know when something ends; only with the receiver's mu
	number int  // of the packet that it sent last; only for read
}

func (c *client) close() {
	c.once.Do(func() {
		close(c.done)
		c.raw.Close()
	})
}

func (c *client) serve() {
	r := c.r
	defer func() {
		c.close()
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.conns, c)
		delete(r.clients, c)
	}()
	if err := c.agree(); err != nil {
		r.Log.Debug("a client didn't get through", "error", err)
		return
	}
	r.mu.Lock()
	if r.ctx == nil {
		r.mu.Unlock()
		return
	}
	r.clients[c] = true
	r.wg.Go(c.write)
	c.welcome()
	r.mu.Unlock()
	for {
		// A real one hangs up too if it hears nothing.
		_ = c.raw.SetReadDeadline(time.Now().Add(10 * time.Second))
		op, body, err := fcast.ReadPacket(c.c, c.version)
		if err != nil {
			return
		}
		c.number++
		r.mu.Lock()
		if c.version >= 4 {
			r.handleFlat(c, op, body)
		} else {
			r.handle(c, op, body)
		}
		r.mu.Unlock()
	}
}

// agree settles on a version.
func (c *client) agree() error {
	b := c.r.current()
	if b.Silent {
		<-c.done // it's closed when we stop
		return errors.New("silent")
	}
	ours := c.r.Version
	if b.Older {
		ours = 3
	}
	_ = c.raw.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = c.raw.SetDeadline(time.Time{}) }()
	// Both send at once, and a pretend network has room for nothing.
	sent := make(chan error, 1)
	go func() {
		sent <- fcast.WritePacket(c.raw, 2, fcast.OpVersion, fmt.Appendf(nil, `{"version":%d}`, ours))
	}()
	op, body, err := fcast.ReadPacket(c.raw, 2)
	if err := errors.Join(err, <-sent); err != nil {
		return err
	}
	var theirs struct{ Version int }
	if err := json.Unmarshal(body, &theirs); err != nil || op != fcast.OpVersion {
		return errors.New("no version")
	}
	if c.version = min(ours, theirs.Version); c.version < 4 {
		return nil
	}
	certificate := c.r.right
	if b.WrongKey {
		certificate = c.r.wrong
	}
	secure := tls.Server(c.raw, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS13})
	c.c = secure
	return secure.Handshake()
}

func (c *client) write() {
	defer c.close()
	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()
	for {
		p := packet{op: fcast.OpPing}
		select {
		case p = <-c.out:
		case <-ticker.C:
		case <-c.done:
			return
		}
		if c.r.current().Silent {
			continue
		}
		if wait := time.Until(p.due); wait > 0 && !c.r.sleep(wait) {
			return
		}
		if fcast.WritePacket(c.c, c.version, p.op, p.body) != nil {
			return
		}
	}
}

// sleep waits, unless the receiver stops first.
func (r *Receiver) sleep(t time.Duration) bool {
	r.mu.Lock()
	ctx := r.ctx
	r.mu.Unlock()
	if ctx == nil {
		return false
	}
	timer := time.NewTimer(t)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// send queues a packet. Nobody waits for a client that doesn't read. Call it
// with the receiver's mu held.
func (c *client) send(op fcast.Opcode, body []byte) {
	select {
	case c.out <- packet{op, body, time.Now().Add(c.r.behaviour.Delay)}:
	default:
		c.close()
	}
}

func (c *client) sendJSON(op fcast.Opcode, body any) {
	text, err := json.Marshal(body)
	if err != nil {
		panic(err) // it's all made here
	}
	c.send(op, text)
}

func (c *client) sendFlat(kind byte, fields flat.Fields) {
	c.send(fcast.OpFlat, flat.Write(flat.Fields{0: kind, 1: fields}))
}

// welcome says who this is and how things are. Call it with the receiver's mu
// held, as with all that follow.
func (c *client) welcome() {
	r := c.r
	switch c.version {
	case 3:
		hello := map[string]any{"displayName": "Pretend", "appName": "Pretend receiver", "appVersion": "1.0"}
		if r.item.URL != "" {
			hello["playData"] = r.item
		}
		c.sendJSON(fcast.OpInitial, hello)
	case 4:
		media := flat.Fields{
			0: []string{"http", "https"}, 1: []string{"ogg", "hls", "mp4", "mkv", "webm", "wav"}, 2: []string{"vp8", "vp9", "av1", "h264", "h265"},
			3: []string{"flac", "opus", "vorbis", "mp3", "aac", "pcm"}, 4: []string{"ass", "srt", "vtt"}, 5: []string{"hdr10"}, 6: []string{"jpeg", "png"}, 7: true,
		}
		c.sendFlat(receiverIntroduction, flat.Fields{0: flat.Fields{0: "Pretend", 1: "Pretend receiver", 2: "1.0"}, 1: flat.Fields{0: media}})
		c.sendFlat(volumeChanged, flat.Fields{0: float32(r.level)})
		if r.item.URL != "" {
			c.sendFlat(load, r.item.flat())
			c.tellState()
		}
	}
}

func (i item) flat() flat.Fields {
	return flat.Fields{0: byte(1), 1: flat.Fields{0: i.Container, 1: i.URL}}
}

// tellState says how it's playing.
func (c *client) tellState() {
	r := c.r
	if c.version >= 4 {
		c.sendFlat(playbackStateChanged, flat.Fields{0: byte(r.state)})
		if r.state != idle {
			c.sendFlat(progressChanged, flat.Fields{0: uint64(r.now().Microseconds()), 1: uint64(r.duration.Microseconds())})
		}
		return
	}
	update := map[string]any{"generationTime": time.Now().UnixMilli(), "state": 0, "time": 0, "duration": 0, "speed": 0}
	switch r.state {
	case buffering, idle, ended:
		if r.state == ended && r.behaviour.PausesAtEnd {
			update["state"], update["time"], update["duration"] = 2, r.now().Seconds(), r.duration.Seconds()
		}
	default:
		update["state"], update["time"], update["duration"], update["speed"] = r.state-1, r.now().Seconds(), r.duration.Seconds(), 1
	}
	c.sendJSON(fcast.OpPlaybackUpdate, update)
}

func (r *Receiver) tell() {
	for c := range r.clients {
		c.tellState()
	}
}

func (r *Receiver) handle(c *client, op fcast.Opcode, body []byte) {
	var in struct {
		item
		Event struct{ Type int }
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			r.Log.Warn("a message makes no sense", "error", err)
			c.close()
			return
		}
	}
	switch op {
	case fcast.OpPing:
		c.send(fcast.OpPong, nil)
	case fcast.OpPong, fcast.OpInitial:
	case fcast.OpSubscribe:
		c.events = c.events || in.Event.Type == 1
	case fcast.OpPlay:
		r.called("play")
		if in.Volume == nil {
			one := 1.0
			in.Volume = &one // as real ones do
		}
		r.play(c, in.item)
	case fcast.OpPause:
		r.called("pause")
		r.pause()
	case fcast.OpResume:
		r.called("resume")
		r.resume()
	case fcast.OpStop:
		r.called("stop")
		r.stop(c)
	case fcast.OpSeek:
		r.called(fmt.Sprint("seek ", in.Time))
		r.seek(time.Duration(in.Time * float64(time.Second)))
	case fcast.OpSetVolume:
		r.called("volume")
		if in.Volume != nil {
			r.setVolume(*in.Volume)
		}
	default:
		r.Log.Warn("an unknown message", "opcode", op)
	}
}

func (r *Receiver) handleFlat(c *client, op fcast.Opcode, body []byte) {
	switch op {
	case fcast.OpPing:
		c.send(fcast.OpPong, nil)
		return
	case fcast.OpFlat:
	default:
		return
	}
	whole, ok := flat.Root(body)
	if !ok {
		c.close()
		return
	}
	m, _ := whole.Table(1)
	switch whole.Byte(0) {
	case senderIntroduction:
	case load:
		r.called("play")
		media, _ := m.Table(1)
		at, _ := media.Uint64(2)
		i := item{Container: media.Text(0), URL: media.Text(1), Time: (time.Duration(at) * time.Microsecond).Seconds(), Metadata: map[string]any{"title": media.Text(6)}}
		if about, ok := media.Table(9); ok && media.Byte(8) == 2 {
			i.Metadata["artist"], i.Metadata["album"] = about.Text(0), about.Text(1)
		}
		if v, ok := media.Float(3); ok {
			i.Volume = &v
		}
		r.play(c, i)
	case progressChanged:
		to, _ := m.Uint64(0)
		r.called(fmt.Sprint("seek ", (time.Duration(to) * time.Microsecond).Seconds()))
		r.seek(time.Duration(to) * time.Microsecond)
	case volumeChanged:
		r.called("volume")
		v, _ := m.Float(0)
		r.setVolume(v)
	case playbackStateChanged:
		if m.Byte(0) == paused {
			r.called("pause")
			r.pause()
		} else {
			r.called("resume")
			r.resume()
		}
	case stopPlayback:
		r.called("stop")
		r.stop(c)
	case addSubtitleSource:
		r.called("subtitles")
		if r.behaviour.NoSubtitles || r.item.URL == "" {
			c.sendFlat(failed, flat.Fields{0: byte(invalidState), 1: uint32(c.number)})
			return
		}
		r.addSubtitles(m.Text(0))
	default:
		r.Log.Warn("an unknown message", "type", whole.Byte(0))
	}
}

func (r *Receiver) called(what string) { r.calls = append(r.calls, what) }

func (r *Receiver) setVolume(to float64) {
	r.level = min(max(to, 0), 1)
	r.tellVolume()
}

func (r *Receiver) tellVolume() {
	for c := range r.clients {
		if c.version >= 4 {
			c.sendFlat(volumeChanged, flat.Fields{0: float32(r.level)})
		} else {
			c.sendJSON(fcast.OpVolumeUpdate, map[string]any{"generationTime": time.Now().UnixMilli(), "volume": r.level})
		}
	}
}

// play starts something. by is who gave it, or nil.
func (r *Receiver) play(by *client, i item) {
	r.item, r.subtitles, r.duration, r.growing = i, "", 0, false
	if i.Volume != nil {
		r.setVolume(*i.Volume)
	}
	for c := range r.clients {
		switch {
		case c.version == 3:
			c.sendJSON(fcast.OpPlayUpdate, map[string]any{"generationTime": time.Now().UnixMilli(), "playData": i})
		case c.version >= 4 && c != by:
			c.sendFlat(load, i.flat())
		}
	}
	number := 0
	if by != nil {
		number = by.number
	}
	r.enter(buffering, time.Duration(i.Time*float64(time.Second)))
	generation, b, ctx := r.generation, r.behaviour, r.ctx
	if ctx == nil {
		return
	}
	r.wg.Go(func() {
		status, length, growing := r.fetch(ctx, i)
		if b.StartDelay > 0 && !r.sleep(b.StartDelay) {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.fetches = append(r.fetches, status)
		if r.item.URL != i.URL {
			return
		}
		if b.CantPlay || !strings.HasSuffix(i.URL, b.OnlyPlays) || status/100 != 2 {
			r.fail(by, number)
			return
		}
		r.duration, r.growing = length, growing
		if r.generation == generation {
			r.enter(playing, r.position)
		}
	})
}

func (r *Receiver) fail(by *client, number int) {
	r.item = item{}
	for c := range r.clients {
		if c.version < 4 {
			// Real ones repeat the address in some of these.
			c.sendJSON(fcast.OpPlaybackError, map[string]any{"message": "Failed to play"})
		} else if c == by {
			c.sendFlat(failed, flat.Fields{0: byte(unsupportedFormat), 1: uint32(number)})
		}
	}
	r.enter(idle, 0)
}

func (r *Receiver) pause() {
	if r.state == playing {
		r.enter(paused, r.now())
	}
}

func (r *Receiver) resume() {
	if r.state == paused {
		r.enter(playing, r.position)
	}
}

func (r *Receiver) seek(to time.Duration) {
	if r.state != playing && r.state != paused {
		return
	}
	if r.duration > 0 {
		to = min(to, r.duration)
	}
	r.enter(r.state, to)
}

// stop goes back to the start screen. Older ones tell nobody, and newer ones
// tell everyone but the one who asked.
func (r *Receiver) stop(by *client) {
	for c := range r.clients {
		if c.version >= 4 && c != by {
			c.sendFlat(stopPlayback, nil)
		}
	}
	r.generation++
	r.item, r.state, r.position = item{}, idle, 0
}

func (r *Receiver) now() time.Duration {
	if r.state != playing {
		return r.position
	}
	return r.position + time.Since(r.since)
}

// enter changes the state, and tells everyone.
func (r *Receiver) enter(state int, position time.Duration) {
	r.generation++
	r.state, r.position, r.since = state, position, time.Now()
	r.tell()
	if state != playing || r.ctx == nil {
		return
	}
	generation := r.generation
	r.wg.Go(func() {
		for {
			r.mu.Lock()
			if r.generation != generation {
				r.mu.Unlock()
				return
			}
			wait := time.Second
			if r.Version >= 4 {
				wait = 500 * time.Millisecond
			}
			if r.duration > 0 && !r.growing {
				left := r.duration - r.now()
				if left <= 0 {
					r.end()
					r.mu.Unlock()
					return
				}
				wait = min(wait, left)
			}
			i, growing := r.item, r.growing
			r.mu.Unlock()
			if !r.sleep(wait) {
				return
			}
			length := time.Duration(0)
			if growing {
				_, length, growing = r.fetch(r.context(), i)
			}
			r.mu.Lock()
			if r.generation == generation {
				if r.growing && length > 0 {
					r.duration, r.growing = length, growing
				}
				if r.growing || r.now() < r.duration || r.duration == 0 {
					r.tell()
				}
			}
			r.mu.Unlock()
		}
	})
}

func (r *Receiver) context() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx == nil {
		ended, cancel := context.WithCancel(context.Background())
		cancel()
		return ended
	}
	return r.ctx
}

func (r *Receiver) end() {
	was := r.item
	r.generation++
	r.state, r.position, r.item = ended, r.duration, item{}
	r.tell()
	for c := range r.clients {
		if c.version == 3 && c.events {
			c.sendJSON(fcast.OpEvent, map[string]any{"generationTime": time.Now().UnixMilli(), "event": map[string]any{"type": 1, "item": was}})
		}
	}
}

func (r *Receiver) addSubtitles(address string) {
	ctx, i := r.ctx, r.item
	if ctx == nil {
		return
	}
	r.wg.Go(func() {
		status, text := r.get(ctx, address, "")
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.item.URL == i.URL && status == http.StatusOK {
			r.subtitles = string(text)
		}
	})
}

var lengthOfPart = regexp.MustCompile(`(?m)^#EXTINF:([0-9.]+)`)

// fetch gets what it was given, or the start of that, and returns how long it
// lasts.
func (r *Receiver) fetch(ctx context.Context, i item) (status int, length time.Duration, growing bool) {
	if i.Container != "application/vnd.apple.mpegurl" {
		status, body := r.get(ctx, i.URL, "bytes=0-")
		return status, lengthOf(body), false
	}
	status, body := r.get(ctx, i.URL, "")
	if status != http.StatusOK || !bytes.HasPrefix(body, []byte("#EXTM3U\n")) {
		return http.StatusUnsupportedMediaType, 0, false
	}
	base, err := url.Parse(i.URL)
	if err != nil {
		return 0, 0, false
	}
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			part := *base
			part.Path = path.Join(path.Dir(base.Path), line)
			if status, _ = r.get(ctx, part.String(), ""); status != http.StatusOK {
				return status, 0, false
			}
			break // one will do
		}
	}
	total := 0.0
	for _, m := range lengthOfPart.FindAllSubmatch(body, -1) {
		n, _ := strconv.ParseFloat(string(m[1]), 64)
		total += n
	}
	return http.StatusOK, time.Duration(total * float64(time.Second)), !bytes.Contains(body, []byte("#EXT-X-ENDLIST"))
}

// lengthOf reads how long an MP4 or MP3 file is, or a text such as "lasts
// 1h0m0s", for tests without a real one. It returns 0 for anything else.
func lengthOf(body []byte) time.Duration {
	if text, ok := strings.CutPrefix(string(body[:min(len(body), 40)]), "lasts "); ok {
		length, _ := time.ParseDuration(strings.TrimSpace(text))
		return length
	}
	if at := bytes.Index(body[:min(len(body), 1<<20)], []byte("Info\x00\x00\x00")); at >= 36 && at+12 <= len(body) {
		// ffmpeg writes how many frames there are in the first one.
		for _, back := range []int{36, 21} { // in stereo, and mono
			if frame := body[at-back:]; frame[0] == 0xff && frame[1]&0xfe == 0xfa && frame[2]>>2&3 < 3 {
				rate := []time.Duration{44100, 48000, 32000}[frame[2]>>2&3]
				return time.Duration(binary.BigEndian.Uint32(body[at+8:])) * 1152 * time.Second / rate
			}
		}
	}
	_, head, ok := bytes.Cut(body, []byte("mvhd"))
	if !ok || len(head) < 32 {
		return 0
	}
	scale, length := binary.BigEndian.Uint32(head[12:]), uint64(binary.BigEndian.Uint32(head[16:]))
	if head[0] == 1 {
		scale, length = binary.BigEndian.Uint32(head[20:]), binary.BigEndian.Uint64(head[24:])
	}
	if scale == 0 {
		return 0
	}
	return time.Duration(float64(length) / float64(scale) * float64(time.Second))
}

// get returns 0 if the answer is of no use. Receivers that are built on a
// browser can only read what allows any page to do so.
func (r *Receiver) get(ctx context.Context, address, part string) (int, []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, nil
	}
	if r.Version < 4 {
		req.Header.Set("Origin", "null")
	}
	if part != "" {
		req.Header.Set("Range", part)
	}
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil || (r.Version < 4 && resp.Header.Get("Access-Control-Allow-Origin") != "*") {
		return 0, nil
	}
	return resp.StatusCode, data
}

func (r *Receiver) current() Behaviour {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.behaviour
}

// Behave changes how the receiver behaves.
func (r *Receiver) Behave(b Behaviour) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.behaviour = b
}

// Status is what the receiver is really doing, whatever it says.
type Status struct {
	State    string        `json:"state"`
	URI      string        `json:"uri"`
	Type     string        `json:"type"`
	Title    string        `json:"title"`
	Start    float64       `json:"start"` // in seconds, as it was asked
	Position time.Duration `json:"position"`
	Duration time.Duration `json:"duration"`
	Volume   int           `json:"volume"`  // percent
	Calls    []string      `json:"calls"`   // what it was told to do
	Fetches  []int         `json:"fetches"` // the result of getting each thing it was given
	// Subtitles is the file that it was given to show with it, or "".
	Subtitles string `json:"subtitles"`
	Clients   int    `json:"clients"` // that are connected
}

// Status returns what the receiver is doing.
func (r *Receiver) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	title, _ := r.item.Metadata["title"].(string)
	return Status{
		State: stateNames[r.state], URI: r.item.URL, Type: r.item.Container, Title: title, Start: r.item.Time, Position: r.now(), Duration: r.duration,
		Volume: int(r.level*100 + 0.5), Calls: append([]string{}, r.calls...), Fetches: append([]int{}, r.fetches...), Subtitles: r.subtitles, Clients: len(r.clients),
	}
}

// PressPlay is the play button on the receiver's own screen.
func (r *Receiver) PressPlay() { r.press(r.resume) }

// PressPause is its pause button.
func (r *Receiver) PressPause() { r.press(r.pause) }

// PressStop closes what it's playing.
func (r *Receiver) PressStop() {
	r.press(func() {
		if r.Version >= 4 {
			r.item = item{}
			r.enter(idle, 0)
		} else {
			r.stop(nil)
		}
	})
}

// TakeOver has another app play something on it.
func (r *Receiver) TakeOver() {
	r.press(func() {
		r.generation++
		r.item = item{Container: "video/mp4", URL: "http://192.0.2.1/other.mp4"}
		for c := range r.clients {
			if c.version >= 4 {
				c.sendFlat(load, r.item.flat())
			} else if c.version == 3 {
				c.sendJSON(fcast.OpPlayUpdate, map[string]any{"playData": r.item})
			}
		}
		r.duration = time.Hour
		r.enter(playing, 0)
	})
}

// HangUp ends every connection.
func (r *Receiver) HangUp() {
	r.press(func() {
		for c := range r.clients {
			c.close()
		}
	})
}

// Skip moves to another part of what it's playing.
func (r *Receiver) Skip(to time.Duration) { r.press(func() { r.seek(to) }) }

func (r *Receiver) press(do func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	do()
}

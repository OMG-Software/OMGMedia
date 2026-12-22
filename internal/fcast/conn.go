package fcast

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fcast/flat"
	"github.com/OMG-Software/OMGMedia/internal/lan"
)

const (
	// Either side closes a connection that's silent for long.
	pingEvery  = 5 * time.Second
	silentFor  = 15 * time.Second
	writeLimit = 5 * time.Second

	// maxRate is how many packets a receiver may send in a second. A busy one
	// sends a few.
	maxRate = 200
	// maxPings is how many of ours may be waiting for an answer.
	maxPings = 20

	// newest is the newest version that we speak, and oldest the oldest. The
	// first has no Ping, so there's no way to tell when it has done something.
	newest = 4
	oldest = 2

	us = "OMGMedia"
)

var (
	// ErrClosed is for a connection that has ended.
	ErrClosed = errors.New("the connection to the device has ended")
	// ErrWrongKey is for a device that isn't the one that was announced.
	ErrWrongKey = errors.New("the device has another key than it announced")

	errNotLocal = errors.New("the device isn't on the local network")
	errMute     = errors.New("the device doesn't answer")
	errFlood    = errors.New("the device sends too much")
	errOther    = errors.New("the device doesn't speak FCast")
	errTooOld   = errors.New("the device speaks a version of FCast that's too old")
	errOlder    = errors.New("the device speaks an older version of FCast than it announced")
	errCannot   = errors.New("this version of FCast can't do that")
)

// Key is what a receiver of version 4 can be told by: the SHA-256 of its public
// key. It's "" for older ones, which have none.
type Key string

// ReadKey reads a key as receivers announce it.
func ReadKey(text string) (Key, bool) {
	k, err := base64.StdEncoding.DecodeString(text)
	return Key(k), err == nil && len(k) == sha256.Size
}

// Dialer connects to an address, as net.Dialer does.
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

// Conn is a connection to a receiver.
type Conn struct {
	raw     net.Conn
	c       net.Conn // raw, or TLS over it
	version int
	heard   func(any)

	cancel context.CancelFunc
	ctx    context.Context
	wg     sync.WaitGroup

	writing sync.Mutex
	sent    int64 // packets, which version 4 numbers from 0

	mu        sync.Mutex
	err       error
	pings     []chan struct{} // that have no answer yet, oldest first; nil if nobody waits
	peer      Peer
	media     int64 // the number of the packet that gave it something, or -1
	subtitles int64
}

// Dial connects to a receiver, and returns once it has said who it is. heard is
// told what it says, one thing at a time: a Playback, Volume, Given, Finished,
// Stopped or Failed. It must not wait for the connection. dial is nil for the
// real network.
//
// With a key, the connection is encrypted, and it fails unless the receiver
// proves that the key is its own, or if it wants an older version. That keeps
// out those who only listen. It doesn't keep out someone who announces a
// receiver of their own, as announcements are signed by nobody. Without a key,
// anyone on the way can read and change everything. So nothing that matters may
// be sent: only what to play, at an address that's good for that alone.
func Dial(ctx context.Context, dial Dialer, to netip.AddrPort, key Key, heard func(any)) (*Conn, error) {
	if !lan.IsLocal(to.Addr()) {
		return nil, errNotLocal
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext // or it goes on after ctx has ended
	}
	raw, err := dial(ctx, "tcp4", to.String())
	if err != nil {
		return nil, err
	}
	c := &Conn{raw: raw, c: raw, heard: heard, media: -1, subtitles: -1}
	c.ctx, c.cancel = context.WithCancel(context.WithoutCancel(ctx)) // it goes on once Dial has returned
	give := context.AfterFunc(ctx, func() { raw.Close() })
	err = c.agree(ctx, key)
	if !give() && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		c.cancel()
		raw.Close()
		return nil, err
	}
	c.wg.Go(c.read)
	c.wg.Go(c.ping)
	if err := c.greet(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// agree settles which version to speak, and makes the connection secure if
// that's possible. Both sides start with the newest that they know, and the
// older one is used.
func (c *Conn) agree(ctx context.Context, key Key) error {
	want := 3
	if key != "" {
		want = newest
	}
	c.version = oldest // for how long a packet may be
	if err := c.sendJSON(OpVersion, versionJSON{float64(want)}); err != nil {
		return err
	}
	_ = c.raw.SetReadDeadline(time.Now().Add(silentFor))
	op, body, err := ReadPacket(c.raw, oldest)
	if err != nil {
		return fmt.Errorf("%w: %w", errOther, err)
	}
	var v versionJSON
	switch {
	case op != OpVersion:
		return errOther
	case !decode(body, &v) || !(v.Version >= oldest):
		return errTooOld
	}
	c.version = int(min(v.Version, float64(want)))
	if key == "" {
		return nil
	}
	if c.version < newest {
		return errOlder // someone on the way may have changed what it said
	}
	// Receivers make their own certificates, so who signed one means nothing,
	// and its key has to be right instead. Nothing else may use this
	// configuration, so it's made here.
	secure := tls.Client(c.raw, &tls.Config{ // NOSONAR: VerifyConnection compares the key instead
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 {
				return ErrWrongKey
			}
			if sum := sha256.Sum256(s.PeerCertificates[0].RawSubjectPublicKeyInfo); Key(sum[:]) != key {
				return ErrWrongKey
			}
			return nil
		},
	})
	if err := secure.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("no TLS: %w", err)
	}
	c.c = secure
	return nil
}

// greet says who we are, and waits until the receiver has too.
func (c *Conn) greet(ctx context.Context) error {
	hello := introductionJSON{DisplayName: us, AppName: us}
	var err error
	switch c.version {
	case 3:
		var subscribe subscribeJSON
		subscribe.Event.Type = itemEnd
		if err = c.sendJSON(OpInitial, hello); err == nil {
			err = c.sendJSON(OpSubscribe, subscribe)
		}
	case newest:
		_, err = c.send(OpFlat, envelope(flatSenderIntroduction, flat.Fields{0: flat.Fields{0: us, 1: us}}))
	}
	if err != nil {
		return err
	}
	return c.settle(ctx)
}

// Peer returns what the receiver said about itself.
func (c *Conn) Peer() Peer {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.peer
	p.Version = c.version
	return p
}

// Done is closed when the connection ends.
func (c *Conn) Done() <-chan struct{} { return c.ctx.Done() }

// Err returns why the connection ended, or nil if it hasn't.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection. Nothing is heard after it returns.
func (c *Conn) Close() {
	c.fail(ErrClosed)
	c.wg.Wait()
}

func (c *Conn) fail(err error) {
	c.mu.Lock()
	first := c.err == nil
	if first {
		c.err = err
	}
	c.mu.Unlock()
	if first {
		c.cancel()
		c.raw.Close() // not the TLS connection, as that first waits to say goodbye
	}
}

// send sends a packet, and returns its number.
func (c *Conn) send(op Opcode, body []byte) (int64, error) {
	c.writing.Lock()
	defer c.writing.Unlock()
	return c.sendLocked(op, body)
}

func (c *Conn) sendLocked(op Opcode, body []byte) (int64, error) {
	if err := c.Err(); err != nil {
		return 0, err
	}
	_ = c.c.SetWriteDeadline(time.Now().Add(writeLimit)) // it fails if writing would too
	if err := WritePacket(c.c, c.version, op, body); errors.Is(err, errTooLong) {
		return 0, err
	} else if err != nil {
		c.fail(err) // part of it may have been sent
		return 0, err
	}
	c.sent++
	return c.sent - 1, nil
}

func (c *Conn) sendJSON(op Opcode, body any) error {
	text, err := json.Marshal(body)
	if err == nil {
		_, err = c.send(op, text)
	}
	return err
}

// sendPing sends a Ping. answered is closed when its answer comes. It can be
// nil.
func (c *Conn) sendPing(answered chan struct{}) error {
	c.writing.Lock() // so that they're listed in the order that they're sent
	defer c.writing.Unlock()
	c.mu.Lock()
	c.pings = append(c.pings, answered)
	waiting := len(c.pings)
	c.mu.Unlock()
	if waiting > maxPings {
		c.fail(errMute) // though it says other things, or it would have ended before
		return errMute
	}
	_, err := c.sendLocked(OpPing, nil)
	return err
}

// settle waits until the receiver has read all that it has been sent. It deals
// with one thing after another, so the answer to a Ping comes after those to
// what was sent before.
func (c *Conn) settle(ctx context.Context) error {
	answered := make(chan struct{})
	if err := c.sendPing(answered); err != nil {
		return err
	}
	select {
	case <-answered:
		return nil
	case <-c.Done():
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Conn) ping() {
	ticker := time.NewTicker(pingEvery)
	defer ticker.Stop()
	for {
		select {
		case <-c.Done():
			return
		case <-ticker.C:
			_ = c.sendPing(nil) // if that fails, the connection has ended
		}
	}
}

func (c *Conn) read() {
	var second time.Time
	count := 0
	for {
		_ = c.c.SetReadDeadline(time.Now().Add(silentFor))
		op, body, err := ReadPacket(c.c, c.version)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("it hung up")
			}
			c.fail(fmt.Errorf("lost the connection to the device: %w", err))
			return
		}
		if now := time.Now(); now.Sub(second) >= time.Second {
			second, count = now, 0
		}
		if count++; count > maxRate {
			c.fail(errFlood)
			return
		}
		switch {
		case op == OpPing:
			_, _ = c.send(OpPong, nil)
		case op == OpPong:
			c.ponged()
		case op == OpInitial && c.version == 3:
			c.introduced(body)
		case op == OpFlat && c.version == newest:
			c.hear(readFlat(body))
		case c.version < newest:
			c.hear(readJSON(op, body))
		}
	}
}

func (c *Conn) ponged() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pings) == 0 {
		return // nobody asked
	}
	if c.pings[0] != nil {
		close(c.pings[0])
	}
	c.pings = c.pings[1:]
}

// introduced takes what a receiver of version 3 says about itself.
func (c *Conn) introduced(body []byte) {
	var i introductionJSON
	if !decode(body, &i) {
		return
	}
	p := Peer{Name: i.DisplayName, App: i.AppName, Software: i.AppVersion, Has: true}
	if i.PlayData != nil {
		p.Loaded = i.PlayData.URL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.peer = p
}

func (c *Conn) hear(what any) {
	switch w := what.(type) {
	case nil:
	case Peer:
		c.mu.Lock()
		c.peer = w
		c.mu.Unlock()
	case failure:
		f := Failed{Reason: w.reason}
		c.mu.Lock()
		switch {
		case w.about < 0:
		case w.about == c.media:
			f.What = TheMedia
		case w.about == c.subtitles:
			f.What = Subtitles
		}
		c.mu.Unlock()
		c.heard(f)
	default:
		c.heard(w)
	}
}

// do sends something and waits until the receiver has read it. That doesn't
// mean that it has worked: what comes of it is heard.
func (c *Conn) do(ctx context.Context, op Opcode, old any, message []byte) error {
	var err error
	if c.version >= newest {
		_, err = c.send(OpFlat, message)
	} else if old == nil {
		_, err = c.send(op, nil)
	} else {
		err = c.sendJSON(op, old)
	}
	if err != nil {
		return err
	}
	return c.settle(ctx)
}

// Load gives the receiver something, which it starts at once.
func (c *Conn) Load(ctx context.Context, item Item) error {
	if c.version < newest {
		err := c.do(ctx, OpPlay, playMessage(c.version, item), nil)
		if err == nil && c.version == 2 && item.Volume >= 0 {
			err = c.SetVolume(ctx, item.Volume) // it couldn't be said, and may now be at its loudest
		}
		return err
	}
	return c.numbered(ctx, &c.media, flatItem(item))
}

// AddSubtitles shows subtitles from a file beside what was last loaded. Only
// version 4 can.
func (c *Conn) AddSubtitles(ctx context.Context, url, name string) error {
	if c.version < newest {
		return errCannot
	}
	return c.numbered(ctx, &c.subtitles, envelope(flatAddSubtitleSource, flat.Fields{0: url, 1: true, 2: name}))
}

// numbered sends a message, and notes its number for when it fails.
func (c *Conn) numbered(ctx context.Context, number *int64, body []byte) error {
	c.writing.Lock()
	c.mu.Lock()
	*number = c.sent // before it's sent, as the answer can be quick
	c.mu.Unlock()
	_, err := c.sendLocked(OpFlat, body)
	c.writing.Unlock()
	if err != nil {
		return err
	}
	return c.settle(ctx)
}

// Pause pauses.
func (c *Conn) Pause(ctx context.Context) error {
	return c.do(ctx, OpPause, nil, envelope(flatPlaybackStateChanged, flat.Fields{0: byte(3)}))
}

// Resume goes on after a pause.
func (c *Conn) Resume(ctx context.Context) error {
	return c.do(ctx, OpResume, nil, envelope(flatPlaybackStateChanged, flat.Fields{0: byte(2)}))
}

// Stop has the receiver go back to what it shows when nobody uses it.
func (c *Conn) Stop(ctx context.Context) error {
	return c.do(ctx, OpStop, nil, envelope(flatStopPlayback, nil))
}

// Seek moves to another part of what's playing.
func (c *Conn) Seek(ctx context.Context, to time.Duration) error {
	to = max(0, to)
	return c.do(ctx, OpSeek, timeJSON{to.Seconds()}, envelope(flatProgressChanged, flat.Fields{0: uint64(to.Microseconds())}))
}

// SetVolume changes the volume, from 0 to 1.
func (c *Conn) SetVolume(ctx context.Context, to float64) error {
	to = level(to)
	return c.do(ctx, OpSetVolume, volumeJSON{&to}, envelope(flatVolumeChanged, flat.Fields{0: float32(to)}))
}

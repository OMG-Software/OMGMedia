package castv2

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/lan"
)

// The namespaces that every device has. An app has others, such as Media.
const (
	Connection = "urn:x-cast:com.google.cast.tp.connection"
	Heartbeat  = "urn:x-cast:com.google.cast.tp.heartbeat"
	Receiver   = "urn:x-cast:com.google.cast.receiver"
	Media      = "urn:x-cast:com.google.cast.media"
)

const (
	// Us and Platform are the two ends of a connection: this program, and the
	// device itself. An app on the device has a name of its own.
	Us       = "sender-0"
	Platform = "receiver-0"
	Everyone = "*"
)

const (
	// Devices close a connection that's silent for long, and so do we.
	pingEvery  = 5 * time.Second
	silentFor  = 15 * time.Second
	writeLimit = 5 * time.Second

	// maxRate is how many messages a device may send in a second. A busy one
	// sends a few.
	maxRate = 200
)

var (
	// ErrClosed is for a connection that has ended.
	ErrClosed = errors.New("the connection to the device has ended")

	errNotLocal = errors.New("the device isn't on the local network")
	errFlood    = errors.New("the device sends too much")
)

// Event is something that a device says. Data is the whole JSON object.
type Event struct {
	Source, Namespace string
	Type              string
	Data              []byte
}

// Conn is a connection to a device.
type Conn struct {
	c     *tls.Conn
	heard func(Event)

	cancel context.CancelFunc
	ctx    context.Context
	wg     sync.WaitGroup

	writing sync.Mutex

	mu      sync.Mutex
	err     error
	last    int
	waiting map[int]chan Event
}

// Dialer connects to an address, as net.Dialer does.
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

// Dial connects to a device. heard is told all that it says, one thing at a
// time, and before anyone who asked for it gets the answer. It must not wait
// for the connection. dial is nil for the real network.
//
// Every device makes its own certificate, and a new one every few days, so it
// says nothing about who's there. Devices can prove that Google certified them,
// but not whose they are, and that would keep out no one on this network who
// can't as easily pretend to be a TV. So nothing that matters may be sent: only
// what to play, at an address that's good for that alone.
func Dial(ctx context.Context, dial Dialer, to netip.AddrPort, heard func(Event)) (*Conn, error) {
	if !lan.IsLocal(to.Addr()) {
		return nil, errNotLocal
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext // or it goes on after ctx has ended
	}
	plain, err := dial(ctx, "tcp4", to.String())
	if err != nil {
		return nil, err
	}
	// Nothing else may use this configuration, so it's made here.
	secure := tls.Client(plain, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}) // NOSONAR: Chromecasts make their own certificates; see above
	if err := secure.HandshakeContext(ctx); err != nil {
		plain.Close()
		return nil, fmt.Errorf("no TLS: %w", err)
	}
	c := &Conn{c: secure, heard: heard, last: rand.N(1 << 20), waiting: map[int]chan Event{}}
	c.ctx, c.cancel = context.WithCancel(context.WithoutCancel(ctx)) // it goes on once Dial has returned
	c.wg.Go(c.read)
	c.wg.Go(c.ping)
	return c, nil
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
	if c.Err() == nil {
		_ = c.Say(Platform, Connection, "CLOSE") // to be polite
	}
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
		// Not the TLS connection, as that first waits to say goodbye.
		c.c.NetConn().Close()
	}
}

// Connect opens a way to something on the device: Platform, or an app.
// Everything else needs that first.
func (c *Conn) Connect(to string) error { return c.Say(to, Connection, "CONNECT") }

// Say sends something that has no answer and needs no details.
func (c *Conn) Say(to, namespace, kind string) error {
	return c.send(to, namespace, map[string]any{"type": kind})
}

func (c *Conn) send(to, namespace string, body map[string]any) error {
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	if err := c.Err(); err != nil {
		return err
	}
	_ = c.c.SetWriteDeadline(time.Now().Add(writeLimit)) // it fails if writing would too
	err = Write(c.c, Message{Source: Us, Destination: to, Namespace: namespace, Payload: string(text)})
	if err != nil && !errors.Is(err, errTooLong) {
		c.fail(err) // part of it may have been sent
	}
	return err
}

// Ask sends something and waits for the answer. body needs a type, and gets a
// number to tell the answer by.
func (c *Conn) Ask(ctx context.Context, to, namespace string, body map[string]any) (Event, error) {
	answer := make(chan Event, 1)
	c.mu.Lock()
	c.last++
	id := c.last
	c.waiting[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.waiting, id)
	}()
	body["requestId"] = id
	if err := c.send(to, namespace, body); err != nil {
		return Event{}, err
	}
	select {
	case e := <-answer:
		return e, nil
	case <-c.Done():
		return Event{}, c.Err()
	case <-ctx.Done():
		return Event{}, ctx.Err()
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
			_ = c.Say(Platform, Heartbeat, "PING") // if that fails, the connection has ended
		}
	}
}

func (c *Conn) read() {
	var second time.Time
	count := 0
	for {
		_ = c.c.SetReadDeadline(time.Now().Add(silentFor))
		m, err := Read(c.c)
		if err != nil {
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
		if m.Destination != Us && m.Destination != Everyone {
			continue
		}
		var head struct {
			Type      string  `json:"type"`
			RequestID float64 `json:"requestId"`
		}
		if json.Unmarshal([]byte(m.Payload), &head) != nil {
			continue
		}
		switch {
		case m.Namespace == Heartbeat:
			if head.Type == "PING" {
				_ = c.Say(m.Source, Heartbeat, "PONG")
			}
			continue
		case m.Namespace == Connection && head.Type == "CLOSE" && m.Source == Platform:
			c.fail(ErrClosed)
			return
		}
		e := Event{Source: m.Source, Namespace: m.Namespace, Type: head.Type, Data: []byte(m.Payload)}
		c.heard(e)
		c.mu.Lock()
		if answer := c.waiting[int(head.RequestID)]; answer != nil {
			select {
			case answer <- e:
			default: // it has said so twice
			}
		}
		c.mu.Unlock()
	}
}

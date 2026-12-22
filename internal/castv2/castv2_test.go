package castv2

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/testnet"
)

const device = "192.168.1.20:8009"

// golden is a message as Google's own library for protocol buffers writes it,
// from the definition in Chromium's cast_channel.proto, by way of pychromecast.
const golden = "00000058" + // the length
	"0800" + // protocol_version: CASTV2_1_0
	"120873656e6465722d30" + // source_id: sender-0
	"1a0a72656365697665722d30" + // destination_id: receiver-0
	"222875726e3a782d636173743a636f6d2e676f6f676c652e636173742e74702e636f6e6e656374696f6e" + // namespace
	"2800" + // payload_type: STRING
	"32127b2274797065223a22434f4e4e454354227d" // payload_utf8

func TestMessages(t *testing.T) {
	m := Message{Source: "sender-0", Destination: "receiver-0", Namespace: Connection, Payload: `{"type":"CONNECT"}`}
	var b bytes.Buffer
	if err := Write(&b, m); err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(b.Bytes()); got != golden {
		t.Errorf("wrote %s\nwant  %s", got, golden)
	}
	if got, err := Read(&b); err != nil || got != m {
		t.Errorf("read %+v, %v", got, err)
	}
	if _, err := Read(&b); err != io.EOF {
		t.Errorf("at the end: %v", err)
	}
	m.Payload = strings.Repeat("x", MaxMessage)
	if err := Write(&b, m); err == nil || b.Len() > 0 {
		t.Errorf("wrote a message that's too long: %v, %d bytes", err, b.Len())
	}
}

func TestStrangeMessages(t *testing.T) {
	head := "0800" + "120161" + "1a0162" + "220163" // to b from a, about c
	framed := func(body string) string { return fmt.Sprintf("%08x", len(body)/2) + body }
	for name, tt := range map[string]struct {
		hex  string
		want string // the payload, or the error
	}{
		"newer fields":            {framed(head + "2800" + "32017b" + "4001" + "4a0178" + "510000000000000000" + "5d00000000"), "{"},
		"no text":                 {framed(head), ""},
		"binary, and then a text": {framed(head+"2801") + framed(head+"320178"), "x"},

		"nothing":               {framed(""), "broken"},
		"no namespace":          {framed("32017b"), "broken"},
		"not UTF-8":             {framed(head + "3201ff"), "broken"},
		"a length past the end": {framed(head + "32057b"), "broken"},
		"a huge length inside":  {framed(head + "32ffffffffffffffffff01"), "broken"},
		"an endless number":     {framed(head + "28ffffffffffffffffffffffff"), "broken"},
		"a group":               {framed("0b"), "broken"},
		"half a number":         {framed("5100"), "broken"},
		"too long":              {"00010001", "too long"},
		"far too long":          {"ffffffff", "too long"},
		"cut off":               {"00000010" + "0800", "unexpected EOF"},
		"cut off in the length": {"0000", "unexpected EOF"},
	} {
		data, err := hex.DecodeString(tt.hex)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m, err := Read(bytes.NewReader(data))
		if err != nil && !strings.Contains(err.Error(), tt.want) || err == nil && m.Payload != tt.want {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
}

func FuzzRead(f *testing.F) {
	data, _ := hex.DecodeString(golden)
	f.Add(data)
	f.Add([]byte{0, 0, 0, 3, 0x32, 1, '{'})
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Read(bytes.NewReader(data))
		if err != nil {
			return
		}
		var b bytes.Buffer
		if err := Write(&b, m); err != nil {
			return // it can be a little longer than it was
		}
		if again, err := Read(&b); err != nil || again != m {
			t.Fatalf("%+v became %+v, %v", m, again, err)
		}
	})
}

// serve accepts one connection and leaves the rest to do.
func serve(t *testing.T, n *testnet.Network, do func(*tls.Conn)) {
	l := n.Listen(device)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		do(tls.Server(c, &tls.Config{Certificates: []tls.Certificate{certificate(t)}}))
	}()
	t.Cleanup(func() { l.Close(); <-done })
}

func dial(t *testing.T, n *testnet.Network, heard func(Event)) *Conn {
	t.Helper()
	c, err := Dial(t.Context(), n.Dialer("192.168.1.5"), netip.MustParseAddrPort(device), heard)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAsking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		serve(t, n, func(c *tls.Conn) {
			for {
				m, err := Read(c)
				if err != nil {
					return
				}
				id := m.Payload[strings.Index(m.Payload, `"requestId":`)+len(`"requestId":`):]
				id = id[:strings.IndexAny(id, ",}")]
				for _, out := range []Message{
					{Platform, "sender-7", Receiver, `{"type":"FOR_ANOTHER","requestId":` + id + `}`},
					{Platform, Us, Receiver, `not JSON`},
					{Platform, Everyone, Receiver, `{"type":"NEWS","requestId":0}`},
					{Platform, Us, Receiver, `{"type":"ANSWER","requestId":` + id + `}`},
					{Platform, Us, Receiver, `{"type":"ANSWER","requestId":` + id + `}`},
				} {
					if Write(c, out) != nil {
						return
					}
				}
			}
		})
		heard := make(chan string, 10)
		c := dial(t, n, func(e Event) { heard <- e.Type })
		e, err := c.Ask(t.Context(), Platform, Receiver, map[string]any{"type": "GET_STATUS"})
		if err != nil || e.Type != "ANSWER" || e.Source != Platform {
			t.Errorf("got %+v, %v", e, err)
		}
		synctest.Wait()
		if len(heard) != 3 || <-heard != "NEWS" || <-heard != "ANSWER" {
			t.Error("heard something else")
		}
		c.Close()
		if _, err := c.Ask(t.Context(), Platform, Receiver, map[string]any{"type": "GET_STATUS"}); !errors.Is(err, ErrClosed) {
			t.Errorf("asking after the end: %v", err)
		}
	})
}

// TestUselessDevices checks that nothing a device does keeps us for long.
func TestUselessDevices(t *testing.T) {
	forever := func(c *tls.Conn) { _, _ = io.Copy(io.Discard, c) }
	for name, tt := range map[string]struct {
		do   func(*tls.Conn)
		want string
	}{
		"silent": {forever, "timeout"},
		"says goodbye": {func(c *tls.Conn) {
			go forever(c)
			_ = Write(c, Message{Platform, Us, Connection, `{"type":"CLOSE"}`})
			time.Sleep(time.Hour)
		}, "has ended"},
		"too much": {func(c *tls.Conn) {
			go forever(c)
			for Write(c, Message{Platform, Us, Receiver, `{}`}) == nil {
			}
		}, "too much"},
		"too long": {func(c *tls.Conn) {
			go forever(c)
			_, _ = c.Write([]byte{0xff, 0xff, 0xff, 0xff})
			time.Sleep(time.Hour)
		}, "too long"},
		// One byte at a time would keep a connection open that only has a
		// limit for each read.
		"slow": {func(c *tls.Conn) {
			go forever(c)
			for _, err := c.Write([]byte{0, 0, 1, 0}); err == nil; _, err = c.Write([]byte{0}) {
				time.Sleep(5 * time.Second)
			}
		}, "timeout"},
		"doesn't read": {func(c *tls.Conn) {
			_ = c.Handshake()
			time.Sleep(time.Hour)
		}, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := testnet.New(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				serve(t, n, func(c *tls.Conn) {
					stop := context.AfterFunc(ctx, func() { c.NetConn().Close() })
					defer stop()
					tt.do(c)
				})
				c := dial(t, n, func(Event) {})
				before := time.Now()
				<-c.Done()
				if err := c.Err(); err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("it ended with %v", err)
				}
				if took := time.Since(before); took > silentFor+writeLimit {
					t.Errorf("it took %s", took)
				}
				c.Close()
			})
		})
	}
}

func TestConnecting(t *testing.T) {
	called := false
	never := func(context.Context, string, string) (net.Conn, error) { called = true; return nil, errors.New("no") }
	for _, address := range []string{"203.0.113.5:8009", "224.0.0.251:8009", "0.0.0.0:8009"} {
		if _, err := Dial(t.Context(), never, netip.MustParseAddrPort(address), nil); err == nil || called {
			t.Errorf("it would connect to %s", address)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		l := n.Listen(device) // which takes connections, but knows no TLS
		done := make(chan struct{})
		go func() {
			defer close(done)
			c, err := l.Accept()
			if err == nil {
				defer c.Close()
				_, _ = io.Copy(io.Discard, c)
			}
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := Dial(ctx, n.Dialer("192.168.1.5"), netip.MustParseAddrPort(device), nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("without an answer: %v", err)
		}
		l.Close()
		<-done
	})
}

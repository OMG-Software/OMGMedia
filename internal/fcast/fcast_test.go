package fcast

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fcast/flat"
	"github.com/OMG-Software/OMGMedia/internal/testnet"
)

const receiver = "192.168.1.20:46899"

func TestPackets(t *testing.T) {
	// The example in the documentation has this form: a length of 32 bits, the
	// lowest byte first, that counts the opcode, which comes next.
	const want = "0c000000" + "05" + "7b2274696d65223a357d" + "00"
	var b bytes.Buffer
	if err := WritePacket(&b, 3, OpSeek, []byte("{\"time\":5}\x00")); err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(b.Bytes()); got != want {
		t.Errorf("wrote %s", got)
	}
	if op, body, err := ReadPacket(&b, 3); err != nil || op != OpSeek || string(body) != "{\"time\":5}\x00" {
		t.Errorf("read %d, %q, %v", op, body, err)
	}
	for name, tt := range map[string]struct {
		hex     string
		version int
		want    error
	}{
		"the end":               {"", 3, io.EOF},
		"cut off in the length": {"0000", 3, io.ErrUnexpectedEOF},
		"cut off":               {"0500000001", 3, io.ErrUnexpectedEOF},
		"nothing":               {"00000000", 3, errEmpty},
		"too long":              {"017d0000", 3, errTooLong},
		"far too long":          {"ffffffff", 4, errTooLong},
		"longest in version 4":  {"01000800", 4, errTooLong},
	} {
		data, _ := hex.DecodeString(tt.hex)
		if _, _, err := ReadPacket(bytes.NewReader(data), tt.version); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := WritePacket(&b, 3, OpPlay, make([]byte, maxPacket)); !errors.Is(err, errTooLong) || b.Len() > 0 {
		t.Errorf("wrote a packet that's too long: %v", err)
	}
}

func TestNewsInJSON(t *testing.T) {
	for name, tt := range map[string]struct {
		op   Opcode
		body string
		want any
	}{
		"playing": {OpPlaybackUpdate, `{"generationTime":1700000000000,"time":5.5,"duration":60,"speed":1,"state":1,"itemIndex":0}`,
			Playback{State: Playing, Timed: true, Position: 5500 * time.Millisecond, Duration: time.Minute, Speed: 1}},
		"idle":                 {OpPlaybackUpdate, `{"generationTime":1,"state":0}`, Playback{State: Idle}},
		"nonsense":             {OpPlaybackUpdate, `{"generationTime":-1,"state":2,"time":-5,"duration":1e300,"speed":-3}`, Playback{State: Paused, Timed: true, Duration: longest}},
		"wrong types":          {OpPlaybackUpdate, `{"state":1,"time":"5"}`, nil},
		"no length":            {OpPlaybackUpdate, `{"state":1,"time":5,"duration":null}`, Playback{State: Playing, Timed: true, Position: 5 * time.Second}},
		"a new state":          {OpPlaybackUpdate, `{"state":7}`, nil},
		"no state":             {OpPlaybackUpdate, `{"time":1}`, nil},
		"not JSON":             {OpPlaybackUpdate, `state=1`, nil},
		"nothing":              {OpPlaybackUpdate, ``, nil},
		"volume":               {OpVolumeUpdate, `{"generationTime":1,"volume":0.35}`, Volume{0.35}},
		"too loud":             {OpVolumeUpdate, `{"volume":35}`, Volume{1}},
		"no volume":            {OpVolumeUpdate, `{}`, nil},
		"an error":             {OpPlaybackError, `{"message":"no such codec"}`, Failed{TheMedia, "no such codec"}},
		"an error, unsaid":     {OpPlaybackError, ``, Failed{What: TheMedia}},
		"given":                {OpPlayUpdate, `{"generationTime":1,"playData":{"container":"video/mp4","url":"http://a/b"}}`, Given{"http://a/b"}},
		"given its content":    {OpPlayUpdate, `{"playData":{"container":"application/json","content":"{}"}}`, Given{}},
		"given nothing":        {OpPlayUpdate, `{"generationTime":1}`, Stopped{}},
		"the end":              {OpEvent, `{"generationTime":1,"event":{"type":1,"item":{"container":"video/mp4","url":"http://a/b"}}}`, Finished{"http://a/b"}},
		"another event":        {OpEvent, `{"event":{"type":0,"item":{"url":"http://a/b"}}}`, nil},
		"something unheard of": {200, `{}`, nil},
	} {
		if got := readJSON(tt.op, []byte(tt.body)); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}

func TestNewsInVersion4(t *testing.T) {
	info := flat.Fields{0: "Living room", 1: "FCast Receiver", 2: "3.0.4"}
	can := flat.Fields{1: []string{"mp4"}, 2: []string{"h264"}, 3: []string{"aac"}, 4: []string{"srt"}, 5: []string{"hdr10"}, 6: []string{"png"}, 7: true}
	for name, tt := range map[string]struct {
		body []byte
		want any
	}{
		"progress":       {envelope(flatProgressChanged, flat.Fields{0: uint64(5_000_000), 1: uint64(60_000_000)}), Playback{Timed: true, Position: 5 * time.Second, Duration: time.Minute}},
		"endless":        {envelope(flatProgressChanged, flat.Fields{0: ^uint64(0)}), Playback{Timed: true, Position: longest}},
		"paused":         {envelope(flatPlaybackStateChanged, flat.Fields{0: byte(3)}), Playback{State: Paused}},
		"idle, left out": {envelope(flatPlaybackStateChanged, nil), Playback{State: Idle}},
		"a new state":    {envelope(flatPlaybackStateChanged, flat.Fields{0: byte(5)}), nil},
		"volume":         {envelope(flatVolumeChanged, flat.Fields{0: float32(0.5)}), Volume{0.5}},
		"speed":          {envelope(flatSpeedChanged, flat.Fields{0: float32(1.5)}), Playback{Speed: 1.5}},
		"stopped":        {envelope(flatStopPlayback, nil), Stopped{}},
		"given":          {envelope(flatLoad, flat.Fields{0: byte(1), 1: flat.Fields{0: "video/mp4", 1: "http://a/b"}}), Given{"http://a/b"}},
		"given a queue":  {envelope(flatLoad, flat.Fields{0: byte(2), 1: flat.Fields{}}), Given{}},
		"an error":       {envelope(flatError, flat.Fields{0: byte(5), 1: uint32(7)}), failure{"it can't play this format", 7}},
		"a new error":    {envelope(flatError, flat.Fields{0: byte(99)}), failure{"", -1}},
		"an introduction": {envelope(flatReceiverIntroduction, flat.Fields{0: info, 1: flat.Fields{0: can}}), Peer{Version: 4, Name: "Living room", App: "FCast Receiver", Software: "3.0.4", Media: &Media{
			Containers: []string{"mp4"}, Video: []string{"h264"}, Audio: []string{"aac"}, Subtitles: []string{"srt"}, HDR: []string{"hdr10"}, Images: []string{"png"}, Beside: true,
		}}},
		"a new message": {envelope(99, nil), nil},
		"nothing":       {nil, nil},
	} {
		if got := readFlat(tt.body); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}

func FuzzNews(f *testing.F) {
	f.Add(byte(OpPlaybackUpdate), []byte(`{"state":1,"time":5,"duration":60}`))
	f.Add(byte(OpEvent), []byte(`{"event":{"type":1,"item":{"url":"http://a/b"}}}`))
	f.Add(byte(OpFlat), envelope(flatError, flat.Fields{0: byte(5), 1: uint32(7)}))
	f.Fuzz(func(t *testing.T, op byte, body []byte) {
		for _, news := range []any{readJSON(Opcode(op), body), readFlat(body)} {
			switch n := news.(type) {
			case Playback:
				if n.Position < 0 || n.Position > longest || n.Duration < 0 || n.Duration > longest || n.Speed < 0 || n.Speed > 16 {
					t.Errorf("%+v", n)
				}
			case Volume:
				if !(n.Level >= 0 && n.Level <= 1) {
					t.Errorf("%+v", n)
				}
			}
		}
	})
}

func certificate(t *testing.T) (tls.Certificate, Key) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1)} // even expired, as receivers' clocks can be wrong
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	k, ok := ReadKey(base64.StdEncoding.EncodeToString(sum[:]))
	if !ok {
		t.Fatal("can't read a key")
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, k
}

func TestKeys(t *testing.T) {
	for _, text := range []string{"", "x", "AAAA", strings.Repeat("A", 44), strings.Repeat("A", 60)} {
		if _, ok := ReadKey(text); ok {
			t.Errorf("%q is a key", text)
		}
	}
}

// serve accepts one connection and leaves the rest to do.
func serve(t *testing.T, n *testnet.Network, do func(net.Conn)) {
	l := n.Listen(receiver)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		do(c)
	}()
	t.Cleanup(func() { cancel(); l.Close(); <-done })
}

// meet reads a version, and answers with another.
func meet(c net.Conn, version string) (theirs string) {
	_, body, err := ReadPacket(c, 3)
	if err == nil {
		err = WritePacket(c, 3, OpVersion, []byte(`{"version":`+version+`}`))
	}
	if err != nil {
		return err.Error()
	}
	return string(body)
}

// polite answers every Ping until the connection ends.
func polite(c net.Conn, version int) {
	for {
		op, _, err := ReadPacket(c, version)
		if err == nil && op == OpPing {
			err = WritePacket(c, version, OpPong, nil)
		}
		if err != nil {
			return
		}
	}
}

func dial(t *testing.T, n *testnet.Network, key Key, heard func(any)) (*Conn, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return Dial(ctx, n.Dialer("192.168.1.5"), netip.MustParseAddrPort(receiver), key, heard)
}

func TestVersions(t *testing.T) {
	right, key := certificate(t)
	other, _ := certificate(t)
	secure := func(with tls.Certificate, newest uint16) func(net.Conn) {
		return func(c net.Conn) {
			if meet(c, "4") != `{"version":4}` {
				return
			}
			polite(tls.Server(c, &tls.Config{Certificates: []tls.Certificate{with}, MaxVersion: newest}), 4)
		}
	}
	plain := func(version string) func(net.Conn) {
		return func(c net.Conn) {
			meet(c, version)
			polite(c, 3)
		}
	}
	for name, tt := range map[string]struct {
		do      func(net.Conn)
		key     Key
		version int
		want    error
	}{
		"4": {secure(right, 0), key, 4, nil},
		"newer": {func(c net.Conn) {
			meet(c, "5")
			polite(tls.Server(c, &tls.Config{Certificates: []tls.Certificate{right}}), 4)
		}, key, 4, nil},
		"3":                       {plain("3"), "", 3, nil},
		"2":                       {plain("2"), "", 2, nil},
		"4, without a key":        {plain("4"), "", 3, nil}, // it then speaks ours
		"1":                       {plain("1"), "", 0, errTooOld},
		"not a number":            {plain(`"4"`), "", 0, errTooOld},
		"older than it announced": {plain("3"), key, 0, errOlder},
		"another key":             {secure(other, 0), key, 0, ErrWrongKey},
		"old TLS":                 {secure(right, tls.VersionTLS12), key, 0, errAny},
		"another protocol": {func(c net.Conn) {
			go func() { _, _ = io.Copy(io.Discard, c) }()
			_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
		}, "", 0, errOther},
		"another packet":  {func(c net.Conn) { _, _, _ = ReadPacket(c, 3); _ = WritePacket(c, 3, OpPing, nil) }, "", 0, errOther},
		"hangs up":        {func(net.Conn) {}, "", 0, errAny},
		"silent":          {func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }, "", 0, context.DeadlineExceeded},
		"silent later on": {func(c net.Conn) { meet(c, "3"); _, _ = io.Copy(io.Discard, c) }, "", 0, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := testnet.New(t)
				serve(t, n, tt.do)
				c, err := dial(t, n, tt.key, func(any) {})
				if tt.want == nil {
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					if v := c.Peer().Version; v != tt.version {
						t.Errorf("it's version %d", v)
					}
				} else if err == nil || (tt.want != errAny && !errors.Is(err, tt.want)) {
					t.Errorf("got %v", err)
				}
			})
		})
	}
}

var errAny = errors.New("any")

func TestConnecting(t *testing.T) {
	called := false
	never := func(context.Context, string, string) (net.Conn, error) { called = true; return nil, errors.New("no") }
	for _, address := range []string{"203.0.113.5:46899", "224.0.0.251:46899", "0.0.0.0:46899"} {
		if _, err := Dial(t.Context(), never, netip.MustParseAddrPort(address), "", nil); err == nil || called {
			t.Errorf("it would connect to %s", address)
		}
	}
}

// TestUselessReceivers checks that nothing a receiver does keeps us for long.
func TestUselessReceivers(t *testing.T) {
	forever := func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }
	for name, tt := range map[string]struct {
		do   func(net.Conn)
		want string
	}{
		"silent":   {forever, "timeout"},
		"hangs up": {func(net.Conn) {}, "hung up"},
		"too much": {func(c net.Conn) {
			go forever(c)
			for WritePacket(c, 3, OpVolumeUpdate, []byte(`{}`)) == nil {
			}
		}, "too much"},
		"never answers": {func(c net.Conn) {
			go forever(c)
			for WritePacket(c, 3, OpVolumeUpdate, []byte(`{}`)) == nil {
				time.Sleep(time.Second)
			}
		}, "doesn't answer"},
		"too long": {func(c net.Conn) {
			go forever(c)
			_, _ = c.Write([]byte{0xff, 0xff, 0xff, 0xff})
			time.Sleep(time.Hour)
		}, "too long"},
		"slow": {func(c net.Conn) {
			go forever(c)
			for _, err := c.Write([]byte{0, 1, 0, 0}); err == nil; _, err = c.Write([]byte{0}) {
				time.Sleep(5 * time.Second)
			}
		}, "timeout"},
		"doesn't read": {func(net.Conn) { time.Sleep(time.Hour) }, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := testnet.New(t)
				serve(t, n, func(c net.Conn) {
					meet(c, "3")
					for op := OpVersion; op != OpPing; op, _, _ = ReadPacket(c, 3) {
					}
					_ = WritePacket(c, 3, OpPong, nil)
					tt.do(c)
				})
				before := time.Now()
				c, err := dial(t, n, "", func(any) {})
				if err != nil {
					// It can be over before Dial has returned, which then says why.
					if !strings.Contains(err.Error(), tt.want) {
						t.Errorf("no connection: %v", err)
					}
					return
				}
				<-c.Done()
				if err := c.Err(); err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("it ended with %v", err)
				}
				if took := time.Since(before); took > max(silentFor+writeLimit, (maxPings+1)*pingEvery) {
					t.Errorf("it took %s", took)
				}
				c.Close()
				if err := c.Pause(t.Context()); err == nil {
					t.Error("it took a command after the end")
				}
			})
		})
	}
}

// TestCommands compares what we send with the documentation's form.
func TestCommands(t *testing.T) {
	film := Item{Type: "video/mp4", URL: "http://192.168.1.5/cast/x/media.mp4", Title: "Film", Picture: "http://192.168.1.5/cast/x/art.jpg", Volume: 0.5}
	song := Item{Type: "audio/flac", URL: "http://192.168.1.5/cast/x/media.flac", Title: "Song", Audio: true, Artist: "Singer", Album: "Album", Volume: -1, Start: time.Millisecond}
	do := func(t *testing.T, c *Conn) {
		for _, err := range []error{
			c.Load(t.Context(), film), c.Load(t.Context(), song), c.Pause(t.Context()), c.Resume(t.Context()),
			c.Seek(t.Context(), 90*time.Second), c.SetVolume(t.Context(), 0.25), c.Stop(t.Context()),
		} {
			if err != nil {
				t.Error(err)
			}
		}
	}
	record := func(c net.Conn, version int, all chan<- string) {
		for {
			op, body, err := ReadPacket(c, version)
			if err != nil {
				return
			}
			switch op {
			case OpPing:
				err = WritePacket(c, version, OpPong, nil)
			case OpFlat:
				all <- hex.EncodeToString(body)
			default:
				all <- string(rune('A'+op-1)) + " " + string(body)
			}
			if err != nil {
				return
			}
		}
	}
	for name, tt := range map[string]struct {
		version string
		want    []string
	}{
		"version 2": {"2", []string{
			`A {"container":"video/mp4","url":"http://192.168.1.5/cast/x/media.mp4","time":0}`, `H {"volume":0.5}`,
			`A {"container":"audio/flac","url":"http://192.168.1.5/cast/x/media.flac","time":0.001}`,
			"B ", "C ", `E {"time":90}`, `H {"volume":0.25}`, "D ",
		}},
		"version 3": {"3", []string{
			`N {"displayName":"OMGMedia","appName":"OMGMedia"}`, `Q {"event":{"type":1}}`,
			`A {"container":"video/mp4","url":"http://192.168.1.5/cast/x/media.mp4","time":0,"volume":0.5,"metadata":{"type":0,"title":"Film","thumbnailUrl":"http://192.168.1.5/cast/x/art.jpg"}}`,
			`A {"container":"audio/flac","url":"http://192.168.1.5/cast/x/media.flac","time":0.001,"metadata":{"type":0,"title":"Singer – Song"}}`,
			"B ", "C ", `E {"time":90}`, `H {"volume":0.25}`, "D ",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := testnet.New(t)
				all := make(chan string, 20)
				serve(t, n, func(c net.Conn) { meet(c, tt.version); record(c, 3, all) })
				c, err := dial(t, n, "", func(any) {})
				if err != nil {
					t.Fatal(err)
				}
				do(t, c)
				if err := c.AddSubtitles(t.Context(), "http://a/b.srt", "en"); err == nil {
					t.Error("it says that it can add subtitles")
				}
				c.Close()
				close(all)
				var got []string
				for line := range all {
					got = append(got, line)
				}
				if !reflect.DeepEqual(got, tt.want) {
					t.Errorf("sent\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
				}
			})
		})
	}
	t.Run("version 4", func(t *testing.T) {
		with, key := certificate(t)
		synctest.Test(t, func(t *testing.T) {
			n := testnet.New(t)
			all := make(chan string, 20)
			serve(t, n, func(c net.Conn) {
				meet(c, "4")
				record(tls.Server(c, &tls.Config{Certificates: []tls.Certificate{with}}), 4, all)
			})
			c, err := dial(t, n, key, func(any) {})
			if err != nil {
				t.Fatal(err)
			}
			do(t, c)
			if err := c.AddSubtitles(t.Context(), "http://a/b.srt", "en"); err != nil {
				t.Error(err)
			}
			c.Close()
			close(all)
			next := func(k kind) flat.Table {
				b, _ := hex.DecodeString(<-all)
				got, m, ok := open(b)
				if !ok || got != k {
					t.Errorf("got message %d, want %d", got, k)
				}
				return m
			}
			hello, _ := next(flatSenderIntroduction).Table(0)
			if hello.Text(0) != us || hello.Text(1) != us {
				t.Error("it doesn't say who we are")
			}
			for _, item := range []Item{film, song} {
				m := next(flatLoad)
				i, _ := m.Table(1)
				at, _ := i.Uint64(2)
				volume, has := i.Float(3)
				about, _ := i.Table(9)
				if m.Byte(0) != 1 || i.Text(0) != item.Type || i.Text(1) != item.URL || at != uint64(item.Start.Microseconds()) || i.Text(6) != item.Title || i.Text(7) != item.Picture {
					t.Errorf("%s isn't right", item.Title)
				}
				if has != (item.Volume >= 0) || (has && volume != item.Volume) || (i.Byte(8) == 2) != item.Audio || about.Text(0) != item.Artist || about.Text(1) != item.Album {
					t.Errorf("the rest of %s isn't right", item.Title)
				}
			}
			if next(flatPlaybackStateChanged).Byte(0) != 3 || next(flatPlaybackStateChanged).Byte(0) != 2 {
				t.Error("wrong states")
			}
			if at, _ := next(flatProgressChanged).Uint64(0); at != 90_000_000 {
				t.Errorf("moved to %d", at)
			}
			if to, _ := next(flatVolumeChanged).Float(0); to != 0.25 {
				t.Errorf("the volume is %g", to)
			}
			next(flatStopPlayback)
			if m := next(flatAddSubtitleSource); m.Text(0) != "http://a/b.srt" || m.Byte(1) != 1 || m.Text(2) != "en" {
				t.Error("wrong subtitles")
			}
		})
	})
}

// TestOrder checks that all that comes before the answer to a Ping is heard
// first, and which errors are about what.
func TestOrder(t *testing.T) {
	with, key := certificate(t)
	synctest.Test(t, func(t *testing.T) {
		n := testnet.New(t)
		serve(t, n, func(raw net.Conn) {
			meet(raw, "4")
			c := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{with}})
			// We've sent a packet already, and this counts those that follow.
			for number := uint32(1); ; number++ {
				op, body, err := ReadPacket(c, 4)
				if err != nil {
					return
				}
				if k, _, _ := open(body); op == OpFlat && k != flatSenderIntroduction {
					_ = WritePacket(c, 4, OpFlat, envelope(flatError, flat.Fields{0: byte(5), 1: number}))
				} else if op == OpPing {
					_ = WritePacket(c, 4, OpPong, nil)
				}
			}
		})
		var heard []any
		c, err := dial(t, n, key, func(e any) { heard = append(heard, e) })
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute) // with Pings of its own in between
		for _, err := range []error{
			c.Load(t.Context(), Item{Type: "a", URL: "b"}), c.AddSubtitles(t.Context(), "c", ""), c.Pause(t.Context()),
		} {
			if err != nil {
				t.Error(err)
			}
		}
		c.Close()
		const why = "it can't play this format"
		if want := []any{Failed{TheMedia, why}, Failed{Subtitles, why}, Failed{SomethingElse, why}}; !reflect.DeepEqual(heard, want) {
			t.Errorf("heard %+v", heard)
		}
	})
}

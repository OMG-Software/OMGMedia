// Package fcast is how programs talk to an FCast receiver: small packets over
// TCP, with JSON in them up to version 3 of the protocol, and FlatBuffers over
// TLS in version 4. Its users see neither, nor which version it is.
//
// It's written from the protocol's documentation, https://docs.fcast.org, and
// the source of the receivers, https://github.com/futo-org/fcast, both as of
// 2026-12-22.
package fcast

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/fcast/flat"
)

// Port is where receivers listen, unless they say otherwise.
const Port = 46899

// Opcode is what kind of packet something is.
type Opcode byte

// The opcodes that we know. Those up to Pong are in version 2, and those up to
// Event in version 3. Version 4 has only Flat, Ping, Pong and Version.
const (
	OpPlay           Opcode = 1
	OpPause          Opcode = 2
	OpResume         Opcode = 3
	OpStop           Opcode = 4
	OpSeek           Opcode = 5
	OpPlaybackUpdate Opcode = 6
	OpVolumeUpdate   Opcode = 7
	OpSetVolume      Opcode = 8
	OpPlaybackError  Opcode = 9
	OpVersion        Opcode = 11
	OpPing           Opcode = 12
	OpPong           Opcode = 13
	OpInitial        Opcode = 14
	OpPlayUpdate     Opcode = 15
	OpSubscribe      Opcode = 17
	OpEvent          Opcode = 19
	OpFlat           Opcode = 20
)

// How long a packet may be, without the four bytes that say so.
const (
	maxPacket     = 32_000
	maxFlatPacket = 512 << 10 // in version 4
)

var (
	errTooLong = errors.New("the message is too long")
	errEmpty   = errors.New("a packet without anything in it")
)

func limitFor(version int) int {
	if version >= 4 {
		return maxFlatPacket
	}
	return maxPacket
}

// WritePacket sends a packet, all in one go. Some receivers get confused if it
// comes in parts.
func WritePacket(w io.Writer, version int, op Opcode, body []byte) error {
	if len(body)+1 > limitFor(version) {
		return errTooLong
	}
	b := binary.LittleEndian.AppendUint32(make([]byte, 0, 5+len(body)), uint32(len(body)+1))
	_, err := w.Write(append(append(b, byte(op)), body...))
	return err
}

// ReadPacket reads a packet, and nothing after it.
func ReadPacket(r io.Reader, version int) (Opcode, []byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	size := binary.LittleEndian.Uint32(head[:])
	switch {
	case size == 0:
		return 0, nil, errEmpty
	case size > uint32(limitFor(version)):
		return 0, nil, errTooLong
	}
	packet := make([]byte, size)
	if _, err := io.ReadFull(r, packet); err == io.EOF {
		return 0, nil, io.ErrUnexpectedEOF
	} else if err != nil {
		return 0, nil, err
	}
	return Opcode(packet[0]), packet[1:], nil
}

// State is what a receiver is doing.
type State int

// The states that there are. Before version 4, only Idle, Playing and Paused.
const (
	Unsaid State = iota // it's about something else
	Idle                // it has nothing to play, or not yet
	Buffering
	Playing
	Paused
	Ended
)

// Playback says how far a receiver has got.
type Playback struct {
	State State
	// Timed is whether Position and Duration mean anything.
	Timed              bool
	Position, Duration time.Duration // 0 if it doesn't know
	Speed              float64       // 0 if it doesn't say
}

// Volume says how loud a receiver is, from 0 to 1.
type Volume struct{ Level float64 }

// Given says that a receiver has something to play, whoever gave it that. The
// URL is "" if it can't be told.
type Given struct{ URL string }

// Finished says that what was playing came to its end.
type Finished struct{ URL string }

// Stopped says that someone has stopped a receiver.
type Stopped struct{}

// Subject is what a receiver has trouble with.
type Subject int

// The things that can fail.
const (
	SomethingElse Subject = iota
	TheMedia              // what it was last given
	Subtitles
)

// Failed says that something didn't work. Reason is what a receiver says about
// it, which can be anything, or "".
type Failed struct {
	What   Subject
	Reason string
}

// Item is something to play.
type Item struct {
	Type    string // MIME
	URL     string
	Start   time.Duration
	Volume  float64 // from 0 to 1, or less to leave it as it is
	Title   string
	Picture string // the URL of one, or ""
	// Audio says that it's music, by Artist and from Album if they're known.
	Audio         bool
	Artist, Album string
}

// Media is what a receiver says that it can play, in FCast's own words.
type Media struct {
	Containers, Video, Audio, Subtitles, HDR, Images []string
	// Beside is whether it takes subtitles that aren't in the film.
	Beside bool
}

// Peer is what a receiver says about itself.
type Peer struct {
	Version             int // that's spoken with it
	Name, App, Software string
	Media               *Media // nil if it doesn't say, as before version 4
	// Has is whether it said if it has something to play, and Loaded what that
	// is. Only version 3 does so here.
	Has    bool
	Loaded string
}

// The JSON of versions 2 and 3.
type (
	versionJSON struct {
		Version float64 `json:"version"`
	}
	metadataJSON struct {
		Type         int    `json:"type"` // 0, the only one
		Title        string `json:"title,omitempty"`
		ThumbnailURL string `json:"thumbnailUrl,omitempty"`
	}
	playJSON struct {
		Container string        `json:"container"`
		URL       string        `json:"url,omitempty"`
		Time      *float64      `json:"time,omitempty"`
		Volume    *float64      `json:"volume,omitempty"`
		Metadata  *metadataJSON `json:"metadata,omitempty"`
	}
	timeJSON struct {
		Time float64 `json:"time"`
	}
	updateJSON struct {
		State    *float64 `json:"state"`
		Time     *float64 `json:"time"`
		Duration *float64 `json:"duration"`
		Speed    *float64 `json:"speed"`
	}
	volumeJSON struct {
		Volume *float64 `json:"volume"`
	}
	errorJSON struct {
		Message string `json:"message"`
	}
	introductionJSON struct {
		DisplayName string    `json:"displayName,omitempty"`
		AppName     string    `json:"appName,omitempty"`
		AppVersion  string    `json:"appVersion,omitempty"`
		PlayData    *playJSON `json:"playData,omitempty"`
	}
	playUpdateJSON struct {
		PlayData *playJSON `json:"playData"`
	}
	subscribeJSON struct {
		Event struct {
			Type int `json:"type"`
		} `json:"event"`
	}
	eventJSON struct {
		Event struct {
			Type float64  `json:"type"`
			Item playJSON `json:"item"`
		} `json:"event"`
	}
)

const itemEnd = 1 // the type of the event that something has ended

// decode reads what a receiver says, if it's as it should be. Fields that we
// don't use can be anything.
func decode(body []byte, into any) bool { return json.Unmarshal(body, into) == nil }

const longest = 1000 * time.Hour

// seconds turns a number of seconds into a time, however wrong the number.
func seconds(n *float64) time.Duration {
	if n == nil || !(*n > 0) {
		return 0
	}
	return time.Duration(min(*n, longest.Seconds()) * float64(time.Second))
}

func micros(n uint64) time.Duration {
	return time.Duration(min(n, uint64(longest.Microseconds()))) * time.Microsecond
}

func level(n float64) float64 {
	if !(n > 0) {
		return 0
	}
	return min(n, 1)
}

// speed returns 0 for what can't be one.
func speed(n float64) float64 {
	if n > 0 && n <= 16 {
		return n
	}
	return 0
}

// readJSON returns what a packet of version 2 or 3 says, or nil if that's
// nothing that we use.
func readJSON(op Opcode, body []byte) any {
	switch op {
	case OpPlaybackUpdate:
		var u updateJSON
		if !decode(body, &u) || u.State == nil {
			return nil
		}
		p := Playback{State: Idle, Timed: u.Time != nil, Position: seconds(u.Time), Duration: seconds(u.Duration)}
		switch *u.State {
		case 0:
		case 1:
			p.State = Playing
		case 2:
			p.State = Paused
		default:
			return nil
		}
		if u.Speed != nil {
			p.Speed = speed(*u.Speed)
		}
		return p
	case OpVolumeUpdate:
		var v volumeJSON
		if decode(body, &v) && v.Volume != nil {
			return Volume{level(*v.Volume)}
		}
	case OpPlaybackError:
		var e errorJSON
		decode(body, &e)
		return Failed{TheMedia, e.Message}
	case OpPlayUpdate:
		var u playUpdateJSON
		if decode(body, &u) {
			if u.PlayData == nil {
				return Stopped{}
			}
			return Given{u.PlayData.URL}
		}
	case OpEvent:
		var e eventJSON
		if decode(body, &e) && e.Event.Type == itemEnd {
			return Finished{e.Event.Item.URL}
		}
	}
	return nil
}

// kind is the type of a message in version 4.
type kind = byte

const (
	flatLoad                 kind = 1
	flatProgressChanged      kind = 2
	flatVolumeChanged        kind = 3
	flatPlaybackStateChanged kind = 4
	flatSpeedChanged         kind = 5
	flatSenderIntroduction   kind = 6
	flatReceiverIntroduction kind = 7
	flatStopPlayback         kind = 8
	flatAddSubtitleSource    kind = 16
	flatError                kind = 23
)

// The states of version 4, by their numbers.
var flatStates = [...]State{Idle, Buffering, Playing, Paused, Ended}

const (
	sourceSingle  = 1 // of what to load, as opposed to a queue
	metadataAudio = 2
)

// flatErrors are what errors in version 4 mean, by their numbers.
var flatErrors = [...]string{
	"it doesn't know how to do that", "it can't find the media", "that's outside of what it's playing", "it can't be that loud",
	"it can't play at that speed", "it can't play this format", "it didn't understand", "it can't do that just now",
	"there's no such place in its queue", "it's playing that", "its queue is full", "it doesn't know how to do that", "something went wrong in it",
}

// envelope puts a message of version 4 in what goes in a packet.
func envelope(k kind, fields flat.Fields) []byte {
	return flat.Write(flat.Fields{0: k, 1: fields})
}

func open(body []byte) (kind, flat.Table, bool) {
	packet, ok := flat.Root(body)
	if !ok {
		return 0, flat.Table{}, false
	}
	message, ok := packet.Table(1)
	return packet.Byte(0), message, ok
}

// failure is an error of version 4, with the number of the packet that it's
// about, or -1.
type failure struct {
	reason string
	about  int64
}

// readFlat returns what a message of version 4 says, or nil if that's nothing
// that we use. It can also be a failure or a Peer.
func readFlat(body []byte) any {
	k, m, ok := open(body)
	if !ok {
		return nil
	}
	switch k {
	case flatLoad:
		var g Given
		if source, ok := m.Table(1); ok && m.Byte(0) == sourceSingle {
			g.URL = source.Text(1)
		}
		return g
	case flatProgressChanged:
		at, _ := m.Uint64(0)
		length, _ := m.Uint64(1)
		return Playback{Timed: true, Position: micros(at), Duration: micros(length)}
	case flatVolumeChanged:
		n, _ := m.Float(0)
		return Volume{level(n)}
	case flatPlaybackStateChanged:
		if n := int(m.Byte(0)); n < len(flatStates) {
			return Playback{State: flatStates[n]}
		}
	case flatSpeedChanged:
		n, _ := m.Float(0)
		return Playback{Speed: speed(n)}
	case flatStopPlayback:
		return Stopped{}
	case flatReceiverIntroduction:
		p := Peer{Version: 4}
		if d, ok := m.Table(0); ok {
			p.Name, p.App, p.Software = d.Text(0), d.Text(1), d.Text(2)
		}
		if c, ok := m.Table(1); ok {
			if c, ok = c.Table(0); ok {
				p.Media = &Media{
					Containers: c.Texts(1), Video: c.Texts(2), Audio: c.Texts(3), Subtitles: c.Texts(4), HDR: c.Texts(5), Images: c.Texts(6),
					Beside: c.Byte(7) == 1,
				}
			}
		}
		return p
	case flatError:
		f := failure{about: -1}
		if n := int(m.Byte(0)); n < len(flatErrors) {
			f.reason = flatErrors[n]
		}
		if n, ok := m.Uint32(1); ok {
			f.about = int64(n)
		}
		return f
	}
	return nil
}

// playMessage is an item for version 2 or 3.
func playMessage(version int, item Item) playJSON {
	p := playJSON{Container: item.Type, URL: item.URL}
	at := item.Start.Seconds()
	p.Time = &at
	if version >= 3 {
		if item.Volume >= 0 {
			v := level(item.Volume)
			p.Volume = &v
		}
		title := item.Title
		if item.Artist != "" {
			title = item.Artist + " – " + title // there's no other place for it
		}
		p.Metadata = &metadataJSON{Title: title, ThumbnailURL: item.Picture}
	}
	return p
}

func flatItem(item Item) []byte {
	fields := flat.Fields{0: item.Type, 1: item.URL, 2: uint64(max(0, item.Start).Microseconds()), 6: item.Title, 7: item.Picture}
	if item.Volume >= 0 {
		fields[3] = float32(level(item.Volume))
	}
	if item.Audio {
		fields[8], fields[9] = byte(metadataAudio), flat.Fields{0: item.Artist, 1: item.Album}
	}
	return envelope(flatLoad, flat.Fields{0: byte(sourceSingle), 1: fields})
}

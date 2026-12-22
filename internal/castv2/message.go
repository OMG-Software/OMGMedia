// Package castv2 is how programs talk to a Chromecast: messages over TLS, most
// of which are JSON. It knows nothing about what they're for.
package castv2

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// MaxMessage is the most that a message may take, by the rules of the protocol.
const MaxMessage = 64 << 10

// Message is a CastMessage, as in Chromium's cast_channel.proto. The payload is
// always text here. Only device authentication uses the other kind.
type Message struct {
	Source, Destination string
	Namespace           string
	Payload             string
}

// The numbers of a CastMessage's fields, and how protocol buffers mark what
// follows one.
const (
	fieldVersion     = 1
	fieldSource      = 2
	fieldDestination = 3
	fieldNamespace   = 4
	fieldPayloadType = 5
	fieldText        = 6

	wireVarint = 0
	wire64     = 1
	wireBytes  = 2
	wire32     = 5

	payloadText = 0
)

var (
	errTooLong = errors.New("the message is too long")
	errBroken  = errors.New("the message is broken")
	// errBinary is for something that we have no use for.
	errBinary = errors.New("the message isn't text")
)

// Write sends one message.
func Write(w io.Writer, m Message) error {
	b := make([]byte, 4, 64+len(m.Source)+len(m.Destination)+len(m.Namespace)+len(m.Payload))
	b = append(b, fieldVersion<<3|wireVarint, 0) // CASTV2_1_0, which has to be there though it's 0
	for _, f := range []struct {
		number byte
		text   string
	}{{fieldSource, m.Source}, {fieldDestination, m.Destination}, {fieldNamespace, m.Namespace}} {
		b = appendText(b, f.number, f.text)
	}
	b = append(b, fieldPayloadType<<3|wireVarint, payloadText)
	b = appendText(b, fieldText, m.Payload)
	if len(b)-4 > MaxMessage {
		return errTooLong
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)-4))
	_, err := w.Write(b)
	return err
}

func appendText(b []byte, field byte, text string) []byte {
	b = append(b, field<<3|wireBytes)
	b = binary.AppendUvarint(b, uint64(len(text)))
	return append(b, text...)
}

// Read receives one message. It skips any that aren't text.
func Read(r io.Reader) (Message, error) {
	for {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return Message{}, err
		}
		n := binary.BigEndian.Uint32(head[:])
		if n > MaxMessage {
			return Message{}, errTooLong
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			return Message{}, noEOF(err)
		}
		m, err := parse(data)
		if errors.Is(err, errBinary) {
			continue
		}
		return m, err
	}
}

// noEOF is for when there should have been more.
func noEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// parse reads the protocol buffer. Fields that it doesn't know are skipped, as
// newer versions have more.
func parse(data []byte) (Message, error) {
	var m Message
	binaryPayload := false
	for len(data) > 0 {
		key, n := binary.Uvarint(data)
		if n <= 0 {
			return Message{}, errBroken
		}
		data = data[n:]
		var number uint64
		var value []byte
		switch key & 7 {
		case wireVarint:
			if number, n = binary.Uvarint(data); n <= 0 {
				return Message{}, errBroken
			}
			data = data[n:]
		case wireBytes:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) {
				return Message{}, errBroken
			}
			value, data = data[n:n+int(size)], data[n+int(size):]
		case wire64, wire32:
			size := 8
			if key&7 == wire32 {
				size = 4
			}
			if len(data) < size {
				return Message{}, errBroken
			}
			data = data[size:]
		default:
			return Message{}, errBroken
		}
		switch key {
		case fieldPayloadType<<3 | wireVarint:
			binaryPayload = number != payloadText
		case fieldSource<<3 | wireBytes:
			m.Source = string(value)
		case fieldDestination<<3 | wireBytes:
			m.Destination = string(value)
		case fieldNamespace<<3 | wireBytes:
			m.Namespace = string(value)
		case fieldText<<3 | wireBytes:
			m.Payload = string(value)
		}
	}
	if binaryPayload {
		return Message{}, errBinary
	}
	if m.Namespace == "" || !utf8.ValidString(m.Payload) {
		return Message{}, fmt.Errorf("%w: it lacks something", errBroken)
	}
	return m, nil
}

package fcast

import (
	"bytes"
	"testing"
)

func FuzzReadPacket(f *testing.F) {
	f.Add([]byte("\x01\x00\x00\x00\x0c"), 3)
	f.Add([]byte("\xff\xff\xff\xff\x01"), 4)
	f.Add([]byte("\x00\x00\x00\x00"), 2)
	f.Fuzz(func(t *testing.T, data []byte, version int) {
		op, body, err := ReadPacket(bytes.NewReader(data), version)
		if err == nil && (len(data) < 5+len(body) || data[4] != byte(op) || !bytes.Equal(data[5:5+len(body)], body)) {
			t.Errorf("%x was read as %d, %x", data, op, body)
		}
	})
}

func FuzzReadKey(f *testing.F) {
	f.Add("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	f.Fuzz(func(t *testing.T, s string) {
		if k, ok := ReadKey(s); ok && len(k) != 32 {
			t.Errorf("%q is a key of %d bytes", s, len(k))
		}
	})
}

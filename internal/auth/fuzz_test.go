package auth

import (
	"encoding/base64"
	"testing"
	"time"
)

func FuzzVerify(f *testing.F) {
	s := NewSigner([]byte("key"))
	// Always the same one, as each process that tries things makes its own.
	b := make([]byte, nonceEnd)
	b[itemEnd-1] = 7
	good := base64.RawURLEncoding.EncodeToString(append(b, s.sum(b)...))
	f.Add(good)
	f.Add(good + "\n")
	f.Add(good[:len(good)-1])
	f.Add(NewSigner([]byte("another")).Sign(7, time.Unix(1e9, 0)))
	f.Fuzz(func(t *testing.T, token string) {
		if _, _, ok := s.Verify(token); ok != (token == good) {
			t.Errorf("%q: %v", token, ok)
		}
	})
}

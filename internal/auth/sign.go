package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"time"
)

// Signer makes tokens that let a device, which can't log in, fetch one item.
type Signer struct{ key []byte }

// NewSigner returns a signer with a secret key.
func NewSigner(key []byte) *Signer { return &Signer{key} }

const (
	itemEnd    = 8
	expiryEnd  = itemEnd + 8
	nonceEnd   = expiryEnd + 8
	tokenBytes = nonceEnd + 16
)

// Sign returns a token for an item. Each is different, and only has
// characters that need no escaping in a URL.
func (s *Signer) Sign(itemID int64, expires time.Time) string {
	b := make([]byte, nonceEnd, tokenBytes)
	binary.BigEndian.PutUint64(b, uint64(itemID))
	binary.BigEndian.PutUint64(b[itemEnd:], uint64(expires.Unix()))
	rand.Read(b[expiryEnd:]) // never fails
	return base64.RawURLEncoding.EncodeToString(append(b, s.sum(b)...))
}

func (s *Signer) sum(b []byte) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("cast\x00")) // so that a signature for anything else can't be used here
	mac.Write(b)
	return mac.Sum(nil)[:tokenBytes-nonceEnd]
}

// Verify returns what a token is for, and when it expires, which the caller
// must check. ok is false if we didn't make it.
func (s *Signer) Verify(token string) (itemID int64, expires time.Time, ok bool) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	// The decoder skips line breaks, so check that there's nothing extra.
	if err != nil || len(b) != tokenBytes || len(token) != base64.RawURLEncoding.EncodedLen(tokenBytes) || !hmac.Equal(b[nonceEnd:], s.sum(b[:nonceEnd])) {
		return 0, time.Time{}, false
	}
	return int64(binary.BigEndian.Uint64(b)), time.Unix(int64(binary.BigEndian.Uint64(b[itemEnd:])), 0), true
}

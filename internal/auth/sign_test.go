package auth

import (
	"strings"
	"testing"
	"time"
)

func TestSigner(t *testing.T) {
	s := NewSigner([]byte("a key"))
	expires := time.Unix(1_900_000_000, 0)
	token := s.Sign(42, expires)
	if id, at, ok := s.Verify(token); !ok || id != 42 || !at.Equal(expires) {
		t.Errorf("got %d, %s, %v", id, at, ok)
	}
	if again := s.Sign(42, expires); again == token {
		t.Error("two tokens are the same")
	}
	if strings.Trim(token, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Errorf("%s needs escaping", token)
	}
	// Changing any character has to break it.
	for i := range token {
		for _, c := range []string{"A", "_"} {
			if changed := token[:i] + c + token[i+1:]; changed != token {
				if _, _, ok := s.Verify(changed); ok {
					t.Errorf("accepted with character %d changed", i)
				}
			}
		}
	}
	for _, bad := range []string{"", "x", token[1:], token + "A", token + "=", token + "\n", token[:20], strings.Repeat("A", 1000)} {
		if _, _, ok := s.Verify(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, _, ok := NewSigner([]byte("another key")).Verify(token); ok {
		t.Error("accepted by another server")
	}
}

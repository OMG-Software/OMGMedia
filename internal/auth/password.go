package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id settings, from OWASP's recommendations. They're stored with each
// hash, so changing them here doesn't break existing passwords.
const (
	hashTime    = 2
	hashMemory  = 19 << 10 // KiB
	hashThreads = 1
	hashLength  = 32
	saltLength  = 16
)

// hashing limits how many passwords are worked on at once, since each takes
// 19 MiB and anyone can ask.
var hashing = make(chan struct{}, 4)

func derive(password string, salt []byte, time, memory uint32, threads uint8, length uint32) []byte {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return argon2.IDKey([]byte(password), salt, time, memory, threads, length)
}

func hashPassword(password string) string {
	salt := make([]byte, saltLength)
	rand.Read(salt) // never fails
	key := derive(password, salt, hashTime, hashMemory, hashThreads, hashLength)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, hashMemory, hashTime, hashThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

// checkPassword reports whether password matches hash. The error means the
// stored hash is unusable.
func checkPassword(hash, password string) (bool, error) {
	var version int
	var memory, time uint32
	var threads uint8
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("unknown password hash")
	}
	if _, err := fmt.Sscanf(parts[2]+" "+parts[3], "v=%d m=%d,t=%d,p=%d", &version, &memory, &time, &threads); err != nil || version != argon2.Version {
		return false, errors.New("unknown password hash settings")
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err := errors.Join(err1, err2); err != nil {
		return false, fmt.Errorf("password hash: %w", err)
	}
	got := derive(password, salt, time, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// InvalidError explains what's wrong with a name or password, to the person
// choosing it.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

func validateName(name string) error {
	switch {
	case name == "" || name != strings.TrimSpace(name):
		return InvalidError("The name can't be empty, or start or end with a space.")
	case utf8.RuneCountInString(name) > 64:
		return InvalidError("The name can't be longer than 64 characters.")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return InvalidError("The name contains characters that can't be used.")
	}
	return nil
}

func validatePassword(password string) error {
	switch {
	case utf8.RuneCountInString(password) < 8:
		return InvalidError("The password must have at least 8 characters.")
	case len(password) > 256:
		return InvalidError("The password is too long.")
	}
	return nil
}

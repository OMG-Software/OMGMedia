package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Music apps log in with passwords of their own, which this server makes up.
// Many send md5(password + salt) instead of the password, which can only be
// checked by someone who knows the password. So these can't be kept as a hash
// alone, like the passwords of users are, which never work here.
//
// They're encrypted with a key that's in a file of its own. Someone with only
// the database, such as a copy of it, learns nothing that lets them in. Someone
// who can read both files can read the passwords, which open the music and
// playlists of the user, and nothing else.

var (
	// ErrAppLogin means that an app's name or password is wrong. It doesn't say
	// which.
	ErrAppLogin = errors.New("wrong name or app password")
	// ErrAppKey means that an app sent a wrong key. That's what an app password
	// is called when it's sent without a name.
	ErrAppKey = errors.New("wrong API key")
)

const (
	appPasswordLength = 20 // of 32 different characters each, so 100 bits
	// The characters that are left once those that look alike are gone.
	appPasswordLetters = "abcdefghijkmnpqrstuvwxyz23456789"
	appKeySize         = 32
	maxLoginText       = 256       // more than any app sends
	usedEvery          = time.Hour // saves writing to the database on every request
)

// Apps manages the passwords of music apps.
type Apps struct {
	store  *store.Store
	limit  limiter // apart from that of the web interface, so an app can't lock anyone out of it
	finder []byte
	seal   cipher.AEAD
}

// NewApps returns an Apps that uses a key from LoadAppKey.
func NewApps(s *store.Store, key []byte) (*Apps, error) {
	finder, err := hkdf.Key(sha256.New, key, nil, "omgmedia: find app passwords", 32)
	if err != nil {
		return nil, err
	}
	sealer, err := hkdf.Key(sha256.New, key, nil, "omgmedia: seal app passwords", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(sealer)
	if err != nil {
		return nil, err
	}
	a := &Apps{store: s, finder: finder}
	a.seal, err = cipher.NewGCM(block)
	return a, err
}

// LoadAppKey reads the key for app passwords, or makes one if there's no such
// file yet.
func LoadAppKey(path string) (key []byte, made bool, err error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(data)))
		if err != nil || len(key) != appKeySize {
			// The reason would quote what's in the file.
			return nil, false, fmt.Errorf("%s isn't a key; delete it to start again, and music apps will need new passwords", path)
		}
		return key, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	key = make([]byte, appKeySize)
	rand.Read(key) // never fails
	// Under its real name only once it's all there, so that a crash can't leave
	// half a key.
	part := path + ".new"
	if err := writeSecret(part, hex.EncodeToString(key)+"\n"); err != nil {
		return nil, false, err
	}
	return key, true, os.Rename(part, path)
}

func writeSecret(path, text string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Sync(), f.Close())
}

// Add makes a new app password for a user. This is the only time that anyone
// gets to see it.
func (a *Apps) Add(ctx context.Context, userID int64, name string) (string, store.AppPassword, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 64 || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", store.AppPassword{}, InvalidError("Give the app password a name of up to 64 characters.")
	}
	raw := make([]byte, appPasswordLength)
	rand.Read(raw) // never fails
	for i, b := range raw {
		raw[i] = appPasswordLetters[b%32]
	}
	password := string(raw)
	nonce := make([]byte, a.seal.NonceSize())
	rand.Read(nonce)
	p, err := a.store.AddAppPassword(ctx, store.AppPassword{
		UserID: userID, Name: name, Hash: a.hash(password), Sealed: a.seal.Seal(nonce, nonce, raw, owner(userID)),
	})
	if errors.Is(err, store.ErrTooMany) {
		return "", p, InvalidError(fmt.Sprintf("You can have up to %d app passwords. Remove one that you don't use any more.", store.MaxAppPasswords))
	}
	return password, p, err
}

// hash is what a password is found by. Without the key, nobody can tell if
// they've guessed one.
func (a *Apps) hash(password string) []byte {
	mac := hmac.New(sha256.New, a.finder)
	mac.Write([]byte(password))
	return mac.Sum(nil)
}

// owner ties an encrypted password to its user, so that someone who can change
// the database can't give it to another.
func owner(userID int64) []byte { return fmt.Appendf(nil, "user %d", userID) }

func (a *Apps) open(p store.AppPassword) ([]byte, error) {
	size := a.seal.NonceSize()
	if len(p.Sealed) < size {
		return nil, errors.New("not encrypted")
	}
	return a.seal.Open(nil, p.Sealed[:size], p.Sealed[size:], owner(p.UserID))
}

// Works reports whether an app password can still be used. It can't if the key
// was lost.
func (a *Apps) Works(p store.AppPassword) bool {
	password, err := a.open(p)
	return err == nil && hmac.Equal(a.hash(string(password)), p.Hash)
}

// AppLogin is what an app sends to log in. It's a name with a password, a name
// with a salt and md5(password + salt), or a key.
type AppLogin struct {
	Name, Password string
	Token, Salt    string
	Key            string
	App            string // what it calls itself, which may be untrue
}

// App is an app that has logged in.
type App struct {
	User       store.User // without the hash of their password
	PasswordID int64
	New        bool // whether there's something new to show about the password
}

// Login lets an app in. It counts failures against from.
func (a *Apps) Login(ctx context.Context, from netip.Addr, l AppLogin) (App, error) {
	// Apps send many requests at once, so only charge for those that fail. A
	// password that's right always works, or an app with an old one could lock
	// out another. Nobody guesses 100 bits, however many tries they get.
	u, p, err := a.find(ctx, l)
	if errors.Is(err, ErrAppLogin) || errors.Is(err, ErrAppKey) {
		if wait := a.limit.try(from); wait > 0 {
			err = WaitError{wait}
		}
	}
	if err != nil {
		return App{}, err
	}
	app := App{User: u, PasswordID: p.ID}
	if now := time.Now(); now.Sub(p.Used) >= usedEvery {
		app.New = true
		err = a.store.UseAppPassword(ctx, p.ID, Printable(l.App), now)
	}
	return app, err
}

func (a *Apps) find(ctx context.Context, l AppLogin) (store.User, store.AppPassword, error) {
	for _, text := range []string{l.Name, l.Password, l.Token, l.Salt, l.Key} {
		if len(text) > maxLoginText {
			return store.User{}, store.AppPassword{}, ErrAppLogin // so don't spend time on it
		}
	}
	if l.Key != "" {
		u, p, err := a.store.AppPasswordByHash(ctx, a.hash(l.Key))
		if errors.Is(err, store.ErrNotFound) || (err == nil && !a.Works(p)) {
			err = ErrAppKey
		}
		return u, p, err
	}
	u, all, err := a.store.AppPasswordsOf(ctx, l.Name)
	if err != nil {
		return u, store.AppPassword{}, err
	}
	token, _ := hex.DecodeString(l.Token) // if it isn't one, it matches nothing
	var found store.AppPassword
	for _, p := range all { // always all of them, to take as long whichever it is
		password, err := a.open(p)
		if err != nil {
			continue // the key was lost, which was in the log at the start
		}
		var same int
		if l.Token != "" {
			sum := md5.Sum(append(password, l.Salt...)) // NOSONAR: Subsonic's logins need MD5, and nothing is stored that way
			same = subtle.ConstantTimeCompare(sum[:], token)
		} else {
			same = subtle.ConstantTimeCompare(password, []byte(l.Password))
		}
		if same == 1 {
			found = p
		}
	}
	if found.ID == 0 {
		return store.User{}, found, ErrAppLogin
	}
	return u, found, nil
}

// Printable makes what an app calls itself fit to store and show.
func Printable(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	return name
}

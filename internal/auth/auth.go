// Package auth manages accounts, and logins for the web interface and for music
// apps.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

const (
	// SessionLength is how long a login lasts without being used.
	SessionLength = 30 * 24 * time.Hour
	// extendAfter saves writing to the database on every request.
	extendAfter = 24 * time.Hour
)

var (
	// ErrLogin means the name or password is wrong. It doesn't say which.
	ErrLogin = errors.New("wrong name or password")
	// ErrNoSession means the token isn't valid, or no longer is.
	ErrNoSession = errors.New("not logged in")
	// ErrSetupCode means the setup code is wrong or missing.
	ErrSetupCode = errors.New("wrong setup code")
)

// WaitError means there have been too many wrong passwords.
type WaitError struct{ Wait time.Duration }

func (e WaitError) Error() string { return fmt.Sprintf("too many attempts; wait %s", e.Wait) }

// Service manages accounts.
type Service struct {
	store     *store.Store
	limit     limiter
	setupCode string
	decoy     string // hash checked when there's no such user
}

// New returns a Service.
func New(s *store.Store) *Service {
	return &Service{store: s, setupCode: rand.Text()[:8], decoy: hashPassword(rand.Text())}
}

// SetupCode returns a code that proves someone can see the server's log. It
// stops anyone else on the network from claiming a new server first.
func (s *Service) SetupCode() string { return s.setupCode }

// NeedsSetup reports whether there are no accounts yet.
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	has, err := s.store.HasUsers(ctx)
	return !has, err
}

// Setup creates the first account, an admin. trusted means the request came
// from this machine, so it needs no code.
func (s *Service) Setup(ctx context.Context, from netip.Addr, trusted bool, code, name, password string) (store.User, error) {
	if needed, err := s.NeedsSetup(ctx); err != nil {
		return store.User{}, err
	} else if !needed {
		return store.User{}, store.ErrSetUp
	}
	if !trusted {
		if wait := s.limit.try(from); wait > 0 {
			return store.User{}, WaitError{wait}
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(s.setupCode)) != 1 {
			return store.User{}, ErrSetupCode
		}
		s.limit.refund(from)
	}
	return s.add(ctx, name, password, store.Admin, true)
}

// AddUser creates an account.
func (s *Service) AddUser(ctx context.Context, name, password string, role store.Role) (store.User, error) {
	return s.add(ctx, name, password, role, false)
}

func (s *Service) add(ctx context.Context, name, password string, role store.Role, first bool) (store.User, error) {
	if err := validateName(name); err != nil {
		return store.User{}, err
	}
	if err := validatePassword(password); err != nil {
		return store.User{}, err
	}
	if err := validateRole(role); err != nil {
		return store.User{}, err
	}
	return s.store.AddUser(ctx, store.User{Name: name, PasswordHash: hashPassword(password), Role: role}, first)
}

func validateRole(role store.Role) error {
	if role != store.Admin && role != store.Viewer {
		return InvalidError("The role must be admin or viewer.")
	}
	return nil
}

// UpdateUser changes a role, a password, or both, as an admin. Empty values
// leave them alone. A new password logs the user out everywhere, and their
// music apps too.
func (s *Service) UpdateUser(ctx context.Context, id int64, role store.Role, password string) error {
	hash := ""
	if password != "" {
		if err := validatePassword(password); err != nil {
			return err
		}
		hash = hashPassword(password)
	}
	if role != "" {
		if err := validateRole(role); err != nil {
			return err
		}
	}
	return s.store.UpdateUser(ctx, id, role, hash)
}

// ChangePassword lets a user change their own password. Their other sessions
// end.
func (s *Service) ChangePassword(ctx context.Context, from netip.Addr, session Session, current, password string) error {
	if err := s.check(ctx, from, session.User, current); err != nil {
		return err
	}
	if err := validatePassword(password); err != nil {
		return err
	}
	// Checking took a while. If an admin has set another password meanwhile,
	// that one counts.
	err := s.store.ChangePassword(ctx, session.User.ID, session.User.PasswordHash, hashPassword(password), session.hash)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNoSession
	}
	return err
}

// check verifies a password, counting failures against from.
func (s *Service) check(ctx context.Context, from netip.Addr, u store.User, password string) error {
	if wait := s.limit.try(from); wait > 0 {
		return WaitError{wait}
	}
	hash := u.PasswordHash
	if hash == "" {
		hash = s.decoy // so that a missing user takes as long to refuse
	}
	ok, err := checkPassword(hash, password)
	if err != nil {
		return err
	}
	if !ok || u.PasswordHash == "" {
		return ErrLogin
	}
	s.limit.refund(from)
	return ctx.Err()
}

// Session is a valid login.
type Session struct {
	User store.User
	// Extended means the browser's copy should be given a new expiry.
	Extended bool

	hash []byte
}

// Login checks a password and returns a token for a new session.
func (s *Service) Login(ctx context.Context, from netip.Addr, name, password string) (string, store.User, error) {
	u, err := s.store.UserByName(ctx, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", store.User{}, err
	}
	if len(password) > 256 {
		password = "" // can't be right, so don't spend time on it
	}
	if err := s.check(ctx, from, u, password); err != nil {
		return "", store.User{}, err
	}
	token, err := s.StartSession(ctx, u)
	if errors.Is(err, store.ErrNotFound) {
		err = ErrLogin // the password was changed while it was being checked
	}
	return token, u, err
}

// StartSession returns a token for a new session. It fails with
// store.ErrNotFound if the user's password isn't that of u any more.
func (s *Service) StartSession(ctx context.Context, u store.User) (string, error) {
	raw := make([]byte, 32)
	rand.Read(raw) // never fails
	token := base64.RawURLEncoding.EncodeToString(raw)
	return token, s.store.AddSession(ctx, hashToken(token), u, time.Now().Add(SessionLength))
}

// Session returns the login a token stands for, or ErrNoSession.
func (s *Service) Session(ctx context.Context, token string) (Session, error) {
	hash := hashToken(token)
	u, expires, err := s.store.Session(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, err
	}
	session := Session{User: u, hash: hash}
	if time.Until(expires) < SessionLength-extendAfter {
		session.Extended = true
		err = s.store.ExtendSession(ctx, hash, time.Now().Add(SessionLength))
	}
	return session, err
}

// Logout ends a session.
func (s *Service) Logout(ctx context.Context, session Session) error {
	return s.store.DeleteSession(ctx, session.hash)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

package auth

import (
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

var home = netip.MustParseAddr("192.168.1.10")

func newService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db), db
}

func TestPasswordHash(t *testing.T) {
	hash := hashPassword("correct horse")
	if ok, err := checkPassword(hash, "correct horse"); !ok || err != nil {
		t.Errorf("right password: %v, %v", ok, err)
	}
	if ok, err := checkPassword(hash, "correct horsf"); ok || err != nil {
		t.Errorf("wrong password: %v, %v", ok, err)
	}
	if hash == hashPassword("correct horse") {
		t.Error("the same password hashes the same twice")
	}
	for _, bad := range []string{"", "plain", "$argon2id$v=1$m=1,t=1,p=1$AA$AA", strings.Replace(hash, "argon2id", "md5", 1)} {
		if ok, err := checkPassword(bad, "x"); ok || err == nil {
			t.Errorf("%q: %v, %v", bad, ok, err)
		}
	}
}

func TestSetup(t *testing.T) {
	s, _ := newService(t)
	if _, err := s.Setup(t.Context(), home, false, "nope", "jo", "password1"); !errors.Is(err, ErrSetupCode) {
		t.Errorf("wrong code: %v", err)
	}
	if _, err := s.Setup(t.Context(), home, false, s.SetupCode(), "jo", "short"); err == nil {
		t.Error("a short password was accepted")
	}
	u, err := s.Setup(t.Context(), home, false, s.SetupCode(), "jo", "password1")
	if err != nil || u.Role != store.Admin {
		t.Errorf("got %+v, %v", u, err)
	}
	if _, err := s.Setup(t.Context(), home, true, "", "eve", "password1"); !errors.Is(err, store.ErrSetUp) {
		t.Errorf("second setup: %v", err)
	}
}

func TestSessions(t *testing.T) {
	s, db := newService(t)
	ctx := t.Context()
	u, err := s.Setup(ctx, home, true, "", "Jo", "password1")
	if err != nil {
		t.Fatal(err)
	}
	for _, try := range [][2]string{{"jo", "password2"}, {"nobody", "password1"}, {"jo", ""}, {"jo", strings.Repeat("x", 9999)}} {
		if _, _, err := s.Login(ctx, home, try[0], try[1]); !errors.Is(err, ErrLogin) {
			t.Errorf("%.20q: got %v", try, err)
		}
	}
	first, _, err := s.Login(ctx, home, "JO", "password1")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.Login(ctx, home, "jo", "password1")
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.Session(ctx, first)
	if err != nil || session.User.ID != u.ID || session.Extended {
		t.Errorf("got %+v, %v", session, err)
	}
	if _, err := s.Session(ctx, "made up"); !errors.Is(err, ErrNoSession) {
		t.Errorf("got %v", err)
	}

	if err := s.ChangePassword(ctx, home, session, "wrong", "password3"); !errors.Is(err, ErrLogin) {
		t.Errorf("got %v", err)
	}
	if err := s.ChangePassword(ctx, home, session, "password1", "password3"); err != nil {
		t.Error(err)
	}
	if _, err := s.Session(ctx, first); err != nil {
		t.Errorf("changing my password logged me out: %v", err)
	}
	if _, err := s.Session(ctx, second); !errors.Is(err, ErrNoSession) {
		t.Errorf("my other session survived: %v", err)
	}

	// Used after a while, a session lasts longer. Unused, it ends.
	if err := db.ExtendSession(ctx, session.hash, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if session, err := s.Session(ctx, first); err != nil || !session.Extended {
		t.Errorf("got %+v, %v", session, err)
	}
	if session, err := s.Session(ctx, first); err != nil || session.Extended {
		t.Errorf("extended again: %+v, %v", session, err)
	}
	if err := db.ExtendSession(ctx, session.hash, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, first); !errors.Is(err, ErrNoSession) {
		t.Errorf("an expired session works: %v", err)
	}
}

func TestLastAdminStays(t *testing.T) {
	s, db := newService(t)
	ctx := t.Context()
	jo, err := s.Setup(ctx, home, true, "", "jo", "password1")
	if err != nil {
		t.Fatal(err)
	}
	sam, err := s.AddUser(ctx, "sam", "password1", store.Viewer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddUser(ctx, "SAM", "password1", store.Viewer); !errors.Is(err, store.ErrExists) {
		t.Errorf("a name was used twice: %v", err)
	}
	if err := db.DeleteUser(ctx, jo.ID); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("delete: %v", err)
	}
	if err := s.UpdateUser(ctx, jo.ID, store.Viewer, ""); !errors.Is(err, store.ErrLastAdmin) {
		t.Errorf("demote: %v", err)
	}
	if err := s.UpdateUser(ctx, sam.ID, store.Admin, ""); err != nil {
		t.Error(err)
	}
	if err := db.DeleteUser(ctx, jo.ID); err != nil {
		t.Errorf("with another admin: %v", err)
	}
	if err := s.UpdateUser(ctx, 999, store.Admin, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l limiter
		for i := range freeFailures {
			if wait := l.try(home); wait != 0 {
				t.Fatalf("attempt %d must wait %s", i, wait)
			}
		}
		if wait := l.try(home); wait != failureRecover {
			t.Errorf("must wait %s", wait)
		}
		if wait := l.try(netip.MustParseAddr("192.168.1.11")); wait != 0 {
			t.Error("someone else was locked out")
		}
		time.Sleep(failureRecover)
		if l.try(home) != 0 || l.try(home) == 0 {
			t.Error("one attempt should have been earned back")
		}

		// Successes are free, however many there are.
		ok := netip.MustParseAddr("192.168.1.12")
		for range 100 {
			if l.try(ok) != 0 {
				t.Fatal("a successful user was limited")
			}
			l.refund(ok)
		}

		// With IPv6, everyone at home is in the same network, and one of them
		// can't lock out the others.
		a, b := netip.MustParseAddr("fd00::bad"), netip.MustParseAddr("fd00::600d")
		for range 2 * freeFailures {
			l.try(a)
		}
		if l.try(a) == 0 || l.try(b) != 0 {
			t.Error("the wrong one was locked out")
		}
		l.refund(b)
		// But one device can't dodge the limit for ever with new addresses.
		tries := 0
		for addr := netip.MustParseAddr("fd00::1:0"); l.try(addr) == 0; addr = addr.Next() {
			tries++
		}
		if tries != 9*freeFailures {
			t.Errorf("could try %d times", tries)
		}
	})
}

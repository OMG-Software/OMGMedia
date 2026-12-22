package auth

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

func newApps(t *testing.T, s *store.Store, path string) *Apps {
	t.Helper()
	key, _, err := LoadAppKey(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewApps(s, key)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func token(password, salt string) string {
	sum := md5.Sum([]byte(password + salt))
	return hex.EncodeToString(sum[:])
}

func TestAppPasswords(t *testing.T) {
	dir, ctx := t.TempDir(), t.Context()
	s, err := store.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	users := New(s)
	jo, err := users.AddUser(ctx, "jo", "correct horse", store.Admin)
	if err != nil {
		t.Fatal(err)
	}
	sam, err := users.AddUser(ctx, "sam", "battery staple", store.Viewer)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "app.key")
	a := newApps(t, s, key)
	first, p, err := a.Add(ctx, jo.ID, " Phone ")
	if err != nil || p.Name != "Phone" || len(first) != 20 {
		t.Fatalf("got %+v, %v", p, err)
	}
	second, _, err := a.Add(ctx, jo.ID, "Computer")
	if err != nil || first == second {
		t.Fatal(err)
	}
	sams, _, err := a.Add(ctx, sam.ID, "Phone")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "  ", strings.Repeat("x", 65), "a\nb"} {
		if _, _, err := a.Add(ctx, jo.ID, bad); err == nil {
			t.Errorf("a password can be called %q", bad)
		}
	}

	for name, tt := range map[string]struct {
		login AppLogin
		user  string
		want  error
	}{
		"password":          {AppLogin{Name: "jo", Password: first}, "jo", nil},
		"another":           {AppLogin{Name: "jo", Password: second}, "jo", nil},
		"token":             {AppLogin{Name: "jo", Token: token(first, "salty"), Salt: "salty"}, "jo", nil},
		"another's token":   {AppLogin{Name: "jo", Token: strings.ToUpper(token(second, "x")), Salt: "x"}, "jo", nil},
		"key":               {AppLogin{Key: sams}, "sam", nil},
		"their own":         {AppLogin{Name: "jo", Password: "correct horse"}, "", ErrAppLogin},
		"token of own":      {AppLogin{Name: "jo", Token: token("correct horse", "salty"), Salt: "salty"}, "", ErrAppLogin},
		"key of own":        {AppLogin{Key: "correct horse"}, "", ErrAppKey},
		"someone else's":    {AppLogin{Name: "jo", Password: sams}, "", ErrAppLogin},
		"wrong salt":        {AppLogin{Name: "jo", Token: token(first, "salty"), Salt: "sweet"}, "", ErrAppLogin},
		"token isn't hex":   {AppLogin{Name: "jo", Token: "zz", Salt: "zz"}, "", ErrAppLogin},
		"endless salt":      {AppLogin{Name: "jo", Token: token(first, strings.Repeat("s", 300)), Salt: strings.Repeat("s", 300)}, "", ErrAppLogin},
		"nobody":            {AppLogin{Name: "nobody", Password: first}, "", ErrAppLogin},
		"nothing":           {AppLogin{}, "", ErrAppLogin},
		"name only":         {AppLogin{Name: "jo"}, "", ErrAppLogin},
		"name isn't enough": {AppLogin{Name: "jo", Token: token("", "s"), Salt: "s"}, "", ErrAppLogin},
	} {
		from := netip.AddrFrom4([4]byte{192, 0, 2, byte(len(name))})
		app, err := a.Login(ctx, from, tt.login)
		if !errors.Is(err, tt.want) || app.User.Name != tt.user || app.User.PasswordHash != "" {
			t.Errorf("%s: got %+v, %v", name, app, err)
		}
	}

	// It isn't readable in the database, and a new key can't open it.
	all, err := s.AppPasswords(ctx, jo.ID)
	if err != nil || len(all) != 2 || !a.Works(all[0]) || all[1].Used.IsZero() {
		t.Fatalf("got %+v, %v", all, err)
	}
	if strings.Contains(string(all[1].Sealed)+string(all[1].Hash), first) {
		t.Error("the password is in the database")
	}
	moved := all[1]
	moved.UserID = sam.ID
	if a.Works(moved) {
		t.Error("a password can be given to someone else in the database")
	}
	b := newApps(t, s, filepath.Join(dir, "other.key"))
	if b.Works(all[0]) {
		t.Error("another key opens it")
	}
	from := netip.MustParseAddr("192.0.2.200")
	for _, l := range []AppLogin{{Name: "jo", Password: first}, {Key: first}, {Name: "jo", Token: token(first, "s"), Salt: "s"}} {
		if _, err := b.Login(ctx, from, l); err == nil {
			t.Error("logged in after the key was lost")
		}
	}

	// Revoked, or without a user, it's no use at once.
	if err := s.DeleteAppPassword(ctx, sam.ID, p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("sam removed jo's password: %v", err)
	}
	if err := s.DeleteAppPassword(ctx, jo.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Login(ctx, from, AppLogin{Name: "jo", Password: first}); !errors.Is(err, ErrAppLogin) {
		t.Errorf("got %v", err)
	}
	if err := s.DeleteUser(ctx, sam.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Login(ctx, from, AppLogin{Key: sams}); !errors.Is(err, ErrAppKey) {
		t.Errorf("got %v", err)
	}
}

func TestAppKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.key")
	key, made, err := LoadAppKey(path)
	if err != nil || !made || len(key) != 32 {
		t.Fatalf("made is %v, %v", made, err)
	}
	if again, made, err := LoadAppKey(path); err != nil || made || string(again) != string(key) {
		t.Errorf("reading it again: made is %v, %v", made, err)
	}
	if stat, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && stat.Mode().Perm() != 0o600) {
		t.Errorf("got %v, %v", stat, err)
	}
	if err := os.WriteFile(path, []byte("c0ffee zz"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAppKey(path); err == nil || strings.Contains(err.Error(), "c0ffee") {
		t.Errorf("got %v", err)
	}
}

func TestAppLoginLimit(t *testing.T) {
	var l limiter
	synctest.Test(t, func(t *testing.T) {
		here, there := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
		for i := range freeFailures {
			if wait := l.wait(here); wait > 0 {
				t.Fatalf("has to wait %s after %d", wait, i)
			}
			l.try(here)
		}
		if wait := l.wait(here); wait != failureRecover {
			t.Errorf("has to wait %s", wait)
		}
		if wait := l.wait(there); wait > 0 {
			t.Errorf("someone else has to wait %s", wait)
		}
	})
}

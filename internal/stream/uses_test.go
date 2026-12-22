package stream

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestUses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := &Uses{}
		check := func(when, want string) {
			t.Helper()
			if got := fmt.Sprint(u.Of("/films/a")); got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
		}
		check("at first", "[]")
		first, second := u.Begin("/films/a", "played by Jo"), u.Begin("/films/a", "played by Jo")
		other := u.Begin("/films/a", "played by a device")
		time.Sleep(time.Hour)
		check("while reading", "[played by Jo played by a device]")
		first()
		first() // only counts once
		other()
		time.Sleep(linger + time.Second)
		check("one of two left", "[played by Jo]")
		second()
		time.Sleep(linger - time.Second)
		check("a moment later", "[played by Jo]")
		time.Sleep(time.Second)
		check("soon after", "[]")

		u.Playing("/films/a", "played by Jo", time.Minute)
		u.Begin("/films/a", "played by Jo")()
		time.Sleep(30 * time.Second)
		check("while it says so", "[played by Jo]")
		u.Playing("/films/a", "played by Jo", 0)
		check("when it says it stopped", "[]")
		end := u.Begin("/films/a", "played by Jo")
		u.Playing("/films/a", "played by Jo", 0)
		check("while it's still being sent", "[played by Jo]")
		end()
		check("when that ends too", "[]")
		if len(u.files) != 0 {
			t.Errorf("%d are remembered for ever", len(u.files))
		}
	})
	var none *Uses
	none.Begin("a", "b")()
	none.Playing("a", "b", 1)
	if none.Of("a") != nil {
		t.Error("nil knows something")
	}
}

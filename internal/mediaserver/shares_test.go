package mediaserver

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// A device that asks for many things at once must not keep others waiting.
func TestTakingTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		greedy, other := netip.MustParseAddr("192.168.1.66"), netip.MustParseAddr("192.168.1.20")
		ctx, cancel := context.WithCancel(t.Context())
		for range 40 {
			go s.limited(ctx, greedy, func(ctx context.Context) error {
				<-ctx.Done() // it takes for ever
				return ctx.Err()
			})
		}
		synctest.Wait()
		start := time.Now()
		if err := s.limited(t.Context(), other, func(context.Context) error { return nil }); err != nil || time.Since(start) > 0 {
			t.Errorf("another device waited %s, %v", time.Since(start), err)
		}
		if err := s.limited(t.Context(), other, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > queryTimeout {
			t.Errorf("a slow query ended after %s, %v", time.Since(start), err)
		}
		cancel()
		synctest.Wait()
		if n := len(s.turns.taken); n != 0 {
			t.Errorf("it still remembers %d devices", n)
		}
	})
}

func TestLongAnswersAreCut(t *testing.T) {
	var all []upnp.Object
	for range 1000 {
		all = append(all, upnp.Object{ID: "i1", ParentID: "0", Title: strings.Repeat("x", 20_000), Class: "object.item"})
	}
	text, sent := fitting(all, upnp.ParseFilter("*"))
	if len(text) > maxAnswer || len(text) < maxAnswer/4 || strings.Count(text, "<dc:title>") != len(sent) {
		t.Errorf("%d bytes for %d objects", len(text), len(sent))
	}
	if _, sent := fitting(all[:1], upnp.ParseFilter("*")); len(sent) != 1 {
		t.Error("nothing was sent")
	}
}

package auth

import (
	"maps"
	"net/netip"
	"sync"
	"time"
)

const (
	freeFailures   = 10               // wrong passwords allowed in a row
	failureRecover = 30 * time.Second // time to earn back each one
	maxTracked     = 10_000
)

// limiter slows down password guessing. Each address may fail a few times,
// then only as often as failures are forgiven. Counting by address, not by
// user, means a guesser can't lock anyone else out.
//
// With IPv6, one device can use any number of addresses, but a home's devices
// all share the same /64. So that has a limit of its own, which is ten times as
// high: enough to stop guessing, without one app that has an old password
// locking out everyone else.
type limiter struct {
	mu   sync.Mutex
	full map[netip.Prefix]time.Time // when each address has nothing left to forgive
}

// try charges for an attempt before it's made, so many at once can't slip
// through. It returns how long to wait if the address has none left.
func (l *limiter) try(addr netip.Addr) (wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.full == nil || len(l.full) >= maxTracked {
		l.forget(now)
	}
	charged := map[netip.Prefix]time.Time{}
	for key, cost := range costs(addr) {
		full := l.full[key]
		if full.Before(now) {
			full = now
		}
		charged[key] = full.Add(cost)
		wait = max(wait, charged[key].Sub(now)-freeFailures*failureRecover)
	}
	if wait > 0 {
		return wait
	}
	maps.Copy(l.full, charged)
	return 0
}

// refund takes back the charge for an attempt that succeeded.
func (l *limiter) refund(addr netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, cost := range costs(addr) {
		l.full[key] = l.full[key].Add(-cost)
	}
}

func (l *limiter) forget(now time.Time) {
	kept := map[netip.Prefix]time.Time{}
	for k, full := range l.full {
		if full.After(now) && len(kept) < maxTracked/2 {
			kept[k] = full
		}
	}
	l.full = kept
}

// costs returns what a failure costs an address, and the network that it's in.
func costs(addr netip.Addr) map[netip.Prefix]time.Duration {
	addr = addr.Unmap().WithZone("")
	own, _ := addr.Prefix(addr.BitLen()) // an invalid address shares one entry
	all := map[netip.Prefix]time.Duration{own: failureRecover}
	if addr.Is6() {
		home, _ := addr.Prefix(64)
		all[home] = failureRecover / 10
	}
	return all
}

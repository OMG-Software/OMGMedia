package auth

import (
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
	key := network(addr)
	full := l.full[key]
	if full.Before(now) {
		full = now
	}
	full = full.Add(failureRecover)
	if over := full.Sub(now) - freeFailures*failureRecover; over > 0 {
		return over
	}
	l.full[key] = full
	return 0
}

// refund takes back the charge for an attempt that succeeded.
func (l *limiter) refund(addr netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := network(addr)
	l.full[key] = l.full[key].Add(-failureRecover)
}

// wait returns how long an address has to wait before its next attempt.
func (l *limiter) wait(addr netip.Addr) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	full, ok := l.full[network(addr)]
	if !ok {
		return 0
	}
	return max(0, time.Until(full)-(freeFailures-1)*failureRecover)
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

// network groups IPv6 addresses by /64, since one device can use any number
// of addresses in its own.
func network(addr netip.Addr) netip.Prefix {
	addr = addr.Unmap().WithZone("")
	bits := 32
	if addr.Is6() {
		bits = 64
	}
	p, _ := addr.Prefix(bits) // an invalid address shares one entry
	return p
}

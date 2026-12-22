package stream

import (
	"slices"
	"sync"
	"time"
)

// Uses knows which files are being played as they are, so that nobody moves or
// deletes one of them meanwhile. A nil one knows nothing.
type Uses struct {
	mu    sync.Mutex
	files map[string]map[string]*use // by full path, and then by who
}

type use struct {
	open    int       // requests being answered
	until   time.Time // when it stops counting, once there are none
	stopped bool      // they said so, and haven't asked for more since
}

// linger is how long a file still counts after it was last read. Players often
// stop reading for a moment, and then ask for more. But closing one shouldn't
// make anybody wait for long.
const linger = 10 * time.Second

// Begin records that a file is being sent to someone. who completes "it's
// being …". Call the result when that's done.
func (u *Uses) Begin(file, who string) (end func()) {
	if u == nil {
		return func() {}
	}
	u.change(file, who, func(use *use) { use.open, use.stopped = use.open+1, false })
	return sync.OnceFunc(func() {
		u.change(file, who, func(use *use) {
			if use.open--; !use.stopped {
				use.until = later(use.until, time.Now().Add(linger))
			}
		})
	})
}

// Playing records that someone says they'll go on playing a file for a while,
// even if they don't read it. If d is 0, they've stopped.
func (u *Uses) Playing(file, who string, d time.Duration) {
	if u == nil {
		return
	}
	u.change(file, who, func(use *use) { use.until, use.stopped = time.Now().Add(d), d == 0 })
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (u *Uses) change(file, who string, f func(*use)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.files == nil {
		u.files = map[string]map[string]*use{}
	}
	if u.files[file] == nil {
		u.files[file] = map[string]*use{}
	}
	if u.files[file][who] == nil {
		u.files[file][who] = &use{}
	}
	f(u.files[file][who])
	// Forget those that are over. There are never many.
	now := time.Now()
	for file, by := range u.files {
		for who, use := range by {
			if use.over(now) {
				delete(by, who)
			}
		}
		if len(by) == 0 {
			delete(u.files, file)
		}
	}
}

func (u *use) over(now time.Time) bool { return u.open <= 0 && !now.Before(u.until) }

// Of says who is playing a file, in words that complete "it's being …".
func (u *Uses) Of(file string) []string {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var all []string
	for who, use := range u.files[file] {
		if !use.over(time.Now()) {
			all = append(all, who)
		}
	}
	slices.Sort(all)
	return all
}

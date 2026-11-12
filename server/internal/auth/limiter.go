package auth

import (
	"sync"
	"time"
)

const (
	loginWindow      = 5 * time.Minute
	loginMaxFailures = 5
)

// loginLimiter counts failed logins per username in memory. After loginMaxFailures failures it
// refuses that username until loginWindow has passed since the first failure. Unknown usernames
// are counted too, so a refusal does not reveal whether the account exists. Expired entries are
// dropped lazily on each failure; usernames are length-limited before they get here, which
// bounds the size of the entries.
type loginLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]limiterEntry
}

type limiterEntry struct {
	failures int
	since    time.Time // first failure of the current window
}

func newLoginLimiter(now func() time.Time) *loginLimiter {
	return &loginLimiter{now: now, entries: map[string]limiterEntry{}}
}

func (l *loginLimiter) blocked(username string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[username]
	return ok && e.failures >= loginMaxFailures && l.now().Sub(e.since) < loginWindow
}

func (l *loginLimiter) fail(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for name, e := range l.entries {
		if now.Sub(e.since) >= loginWindow {
			delete(l.entries, name)
		}
	}
	e := l.entries[username]
	if e.failures == 0 {
		e.since = now
	}
	e.failures++
	l.entries[username] = e
}

func (l *loginLimiter) reset(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, username)
}

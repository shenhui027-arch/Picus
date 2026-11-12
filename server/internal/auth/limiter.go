package auth

import (
	"sync"
	"time"
)

const (
	loginWindow      = 5 * time.Minute
	loginMaxAttempts = 5
)

// loginLimiter bounds how fast one source can guess at one username: loginMaxAttempts tries per
// loginWindow, counted in memory. The key is the username together with the caller's address, so
// someone guessing from elsewhere cannot lock the real user out. An attempt is counted before the
// password is checked, which is what makes the limit hold for requests sent at the same time.
// Usernames are length-limited before they get here, and expired entries are dropped on every
// attempt, which bounds the map.
type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]limiterEntry
}

type limiterEntry struct {
	attempts int
	since    time.Time // first attempt of the current window
}

// attempt counts one try for key and reports whether it may go ahead.
func (l *loginLimiter) attempt(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for other, e := range l.entries {
		if now.Sub(e.since) >= loginWindow {
			delete(l.entries, other)
		}
	}
	e := l.entries[key]
	if e.attempts >= loginMaxAttempts {
		return false
	}
	if e.attempts == 0 {
		e.since = now
	}
	e.attempts++
	l.entries[key] = e
	return true
}

// reset forgets key after a successful login.
func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

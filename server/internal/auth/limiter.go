package auth

import (
	"container/list"
	"sync"
	"time"
)

const (
	loginWindow            = 5 * time.Minute
	loginMaxAttempts       = 5
	loginMaxSourceAttempts = 20 // cross-user brute-force cap per client IP within loginWindow
	maxLimiterEntries      = 10000
)

// loginLimiter bounds how fast one source can guess at one username (or across usernames for one IP):
// attempts are counted in memory with TTL expiry and bounded LRU eviction.
type loginLimiter struct {
	mu          sync.Mutex
	maxAttempts int
	maxEntries  int
	window      time.Duration
	entries     map[string]*list.Element
	order       *list.List // front = most recently touched
}

type limiterEntry struct {
	key      string
	attempts int
	since    time.Time // first attempt of the current window
}

func (l *loginLimiter) config() (int, int, time.Duration) {
	maxAttempts := l.maxAttempts
	if maxAttempts <= 0 {
		maxAttempts = loginMaxAttempts
	}
	maxEntries := l.maxEntries
	if maxEntries <= 0 {
		maxEntries = maxLimiterEntries
	}
	window := l.window
	if window <= 0 {
		window = loginWindow
	}
	return maxAttempts, maxEntries, window
}

func (l *loginLimiter) initLocked() {
	if l.entries == nil {
		l.entries = make(map[string]*list.Element)
		l.order = list.New()
	}
}

func (l *loginLimiter) evictExpiredLocked(now time.Time, window time.Duration) {
	for el := l.order.Back(); el != nil; {
		prev := el.Prev()
		entry := el.Value.(*limiterEntry)
		if now.Sub(entry.since) >= window {
			l.order.Remove(el)
			delete(l.entries, entry.key)
		}
		el = prev
	}
}

// attempt counts one try for key and reports whether it may go ahead.
func (l *loginLimiter) attempt(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.initLocked()
	maxAttempts, maxEntries, window := l.config()
	now := time.Now()
	l.evictExpiredLocked(now, window)

	if el, ok := l.entries[key]; ok {
		entry := el.Value.(*limiterEntry)
		l.order.MoveToFront(el)
		if entry.attempts >= maxAttempts {
			return false
		}
		entry.attempts++
		return true
	}
	for len(l.entries) >= maxEntries {
		oldest := l.order.Back()
		if oldest == nil {
			break
		}
		l.order.Remove(oldest)
		delete(l.entries, oldest.Value.(*limiterEntry).key)
	}
	entry := &limiterEntry{key: key, attempts: 1, since: now}
	l.entries[key] = l.order.PushFront(entry)
	return true
}

// reset forgets key after a successful login.
func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.entries[key]; ok {
		l.order.Remove(el)
		delete(l.entries, key)
	}
}

// refund returns one attempt slot (used when a valid login completes for a shared source IP).
func (l *loginLimiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.entries[key]
	if !ok {
		return
	}
	entry := el.Value.(*limiterEntry)
	entry.attempts--
	if entry.attempts <= 0 {
		l.order.Remove(el)
		delete(l.entries, key)
	}
}

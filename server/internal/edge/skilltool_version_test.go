package edge

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSkillVersionCacheTTL(t *testing.T) {
	now := time.Now()
	var cache skillVersionCache
	for _, tc := range []struct {
		raw string
		ttl time.Duration
	}{
		{"8.4.3", 10 * time.Minute},
		{"", time.Minute},
	} {
		key := newSkillVersionKey("mysql", "db", "db:3306")
		cache.put(key, skillVersion{raw: tc.raw, at: now})
		if entry, ok := cache.get(key, now.Add(tc.ttl-time.Nanosecond)); !ok || entry.raw != tc.raw {
			t.Fatalf("expired before %s: %+v", tc.ttl, entry)
		}
		if _, ok := cache.get(key, now.Add(tc.ttl)); ok {
			t.Fatalf("still cached after %s", tc.ttl)
		}
	}
	for _, key := range []skillVersionKey{
		newSkillVersionKey("mysql", "other", "db:3306"),
		newSkillVersionKey("mysql", "db", "other:3306"),
		newSkillVersionKey("tidb", "db", "db:3306"),
	} {
		if _, ok := cache.get(key, now); ok {
			t.Fatalf("used the wrong cache entry: %+v", key)
		}
	}
}

func TestSkillVersionCacheFailure(t *testing.T) {
	var cache skillVersionCache
	key := newSkillVersionKey("redis", "", "127.0.0.1:6379")
	if raw := cache.version(context.Background(), key, func(context.Context) (string, error) {
		return "partial", errors.New("query failed")
	}); raw != "" {
		t.Fatalf("cached a failed query as %q", raw)
	}
	if entry, ok := cache.get(key, time.Now()); !ok || entry.raw != "" {
		t.Fatalf("failure was not cached: %+v", entry)
	}
	cache.version(context.Background(), key, func(context.Context) (string, error) {
		t.Fatal("retried during failure TTL")
		return "", nil
	})
}

func TestSkillVersionCacheConcurrent(t *testing.T) {
	var cache skillVersionCache
	var calls atomic.Int32
	var done sync.WaitGroup
	started, release := make(chan struct{}), make(chan struct{})
	key := newSkillVersionKey("redis", "a", "cache:6379")
	query := func(ctx context.Context) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return "7.2.4", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	for range 12 {
		done.Add(1)
		go func() {
			defer done.Done()
			if raw := cache.version(context.Background(), key, query); raw != "7.2.4" {
				t.Errorf("got %q", raw)
			}
		}()
	}
	<-started
	if _, ok := cache.get(key, time.Now()); ok {
		t.Error("in-flight result exposed in cache")
	}
	close(release)
	done.Wait()
	if calls.Load() != 1 {
		t.Fatalf("queries = %d, want 1", calls.Load())
	}
}

package telemetry

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"picus/internal/config"
)

// sourceProbe keeps a probe result across requests and across shallow copies of a Module.
type sourceProbe[T any] struct {
	mu      sync.Mutex
	key     string
	expires time.Time
	value   T
	flight  singleflight.Group
}

func (p *sourceProbe[T]) get(ctx context.Context, base config.Component, directory *dialectCatalog, fallback T, probe func(context.Context) (T, time.Duration)) T {
	key := fmt.Sprintf("%p\x00%s\x00%s", directory, base.URL, base.AuthHeader)
	read := func() (T, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.value, p.key == key && time.Now().Before(p.expires)
	}
	if value, ok := read(); ok {
		return value
	}
	result := p.flight.DoChan(key, func() (any, error) {
		if value, ok := read(); ok {
			return value, nil
		}
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		value, ttl := probe(probeCtx)
		if ctx.Err() == nil {
			p.mu.Lock()
			p.key, p.expires, p.value = key, time.Now().Add(ttl), value
			p.mu.Unlock()
		}
		return value, nil
	})
	select {
	case item := <-result:
		return item.Val.(T)
	case <-ctx.Done():
		return fallback
	}
}

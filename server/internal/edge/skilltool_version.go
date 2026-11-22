package edge

import (
	"context"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/skilltool"
)

type skillVersionKey struct{ component, connection, address string }

func newSkillVersionKey(component, connection, address string) skillVersionKey {
	info, _ := skilltool.LookupComponent(component)
	if info.Protocol != skilltool.ProtocolKafka {
		address, _, _ = strings.Cut(address, ",")
	}
	return skillVersionKey{component, connection, address}
}

type skillVersion struct {
	raw   string
	at    time.Time
	ready chan struct{} // non-nil while the first caller is querying the component
}

func (v skillVersion) fresh(now time.Time) bool {
	ttl := 10 * time.Minute
	if v.raw == "" {
		ttl = time.Minute
	}
	return v.ready == nil && now.Before(v.at.Add(ttl))
}

type skillVersionCache struct {
	mu      sync.Mutex
	entries map[skillVersionKey]skillVersion
}

func (c *skillVersionCache) get(key skillVersionKey, now time.Time) (skillVersion, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	if !ok || !v.fresh(now) {
		return skillVersion{}, false
	}
	return v, true
}

func (c *skillVersionCache) put(key skillVersionKey, value skillVersion) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[skillVersionKey]skillVersion)
	}
	c.entries[key] = value
}

func (c *skillVersionCache) version(ctx context.Context, key skillVersionKey, query func(context.Context) (string, error)) string {
	timeout := 5 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline)/2)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c.mu.Lock()
	v := c.entries[key]
	if v.fresh(time.Now()) {
		c.mu.Unlock()
		return v.raw
	}
	if v.ready != nil {
		c.mu.Unlock()
		select {
		case <-v.ready:
			value, _ := c.get(key, time.Now())
			return value.raw
		case <-ctx.Done():
			return ""
		}
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return ""
	}

	ready := make(chan struct{})
	if c.entries == nil {
		c.entries = make(map[skillVersionKey]skillVersion)
	}
	c.entries[key] = skillVersion{ready: ready}
	c.mu.Unlock()

	raw, err := query(ctx)
	if err != nil || ctx.Err() != nil {
		raw = ""
	}
	c.mu.Lock()
	if c.entries[key].ready == ready {
		c.entries[key] = skillVersion{raw: raw, at: time.Now()}
	}
	close(ready)
	c.mu.Unlock()
	return raw
}

func (a *Agent) skillToolScope() *edgeproto.SkillToolScope {
	if a.skillRunner != nil {
		return a.skillRunner.scope()
	}
	return (&skillToolRunner{cfg: a.SkillTools}).scope()
}

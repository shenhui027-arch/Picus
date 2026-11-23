package edge

import (
	"context"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/skillclient"
	"picus/internal/skilltool"
)

type skillVersionKey struct{ component, connection, address, setting string }

func newSkillVersionKey(component, connection, address string) skillVersionKey {
	info, _ := skilltool.LookupComponent(component)
	if info.Protocol != skilltool.ProtocolKafka {
		address, _, _ = strings.Cut(address, ",")
	}
	return skillVersionKey{component: component, connection: connection, address: address}
}

func (conn connection) versionKey() skillVersionKey {
	key := newSkillVersionKey(conn.Component, conn.Name, conn.Address)
	switch conn.Component {
	case "clickhouse":
		key.setting = conn.Username
	case "nginx":
		key.setting = conn.StatusPath
	case "haproxy":
		key.setting = conn.StatsURI
	case "nacos", "eureka", "dolphinscheduler":
		key.setting = conn.ContextPath
	}
	return key
}

type skillVersion struct {
	skillclient.Detected
	at    time.Time
	ready chan struct{} // non-nil while the first caller is querying the component
}

func (v skillVersion) fresh(now time.Time) bool {
	ttl := 10 * time.Minute
	if v.Raw == "" {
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

func (c *skillVersionCache) version(ctx context.Context, key skillVersionKey, query func(context.Context) (skillclient.Detected, error)) skillclient.Detected {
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
		return v.Detected
	}
	if v.ready != nil {
		c.mu.Unlock()
		select {
		case <-v.ready:
			value, _ := c.get(key, time.Now())
			return value.Detected
		case <-ctx.Done():
			return skillclient.Detected{}
		}
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return skillclient.Detected{}
	}

	ready := make(chan struct{})
	if c.entries == nil {
		c.entries = make(map[skillVersionKey]skillVersion)
	}
	c.entries[key] = skillVersion{ready: ready}
	c.mu.Unlock()

	detected, err := query(ctx)
	if err != nil {
		detected = skillclient.Detected{}
	}
	c.mu.Lock()
	if c.entries[key].ready == ready {
		c.entries[key] = skillVersion{Detected: detected, at: time.Now()}
	}
	close(ready)
	c.mu.Unlock()
	return detected
}

func (a *Agent) skillToolScope() *edgeproto.SkillToolScope {
	if a.skillRunner != nil {
		return a.skillRunner.scope()
	}
	return (&skillToolRunner{cfg: a.SkillTools}).scope()
}

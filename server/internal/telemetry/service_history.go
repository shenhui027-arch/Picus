package telemetry

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/singleflight"

	"picus/internal/config"
)

const (
	historyBucket        = time.Hour
	historySeconds       = int(knownLookback / time.Second)
	historyEdgeSeconds   = int(historyBucket / time.Second)
	historyMiddleSeconds = historySeconds - historyEdgeSeconds
	serviceHistoryTTL    = 5 * time.Minute // recently backfilled samples must eventually surface
	serviceHistoryLimit  = 4
)

func serviceDiscovery(trace traceMetrics, seconds int) string {
	// Scan each series once. The left side wins for mixed services. Unknown or
	// absent span kinds still count as evidence of a service on the right.
	inbound := serviceSeen(trace, traceInboundKinds, seconds, 0)
	other := serviceSeen(trace, "span_kind!~"+traceInboundValues, seconds, 0)
	return fmt.Sprintf("%s or %g * %s", inbound, outboundOnly, other)
}

func serviceSeen(trace traceMetrics, selector string, seconds, offset int) string {
	shift := ""
	if offset > 0 {
		shift = " offset " + promDuration(offset)
	}
	return fmt.Sprintf(`group by (%s) (last_over_time(%s{%s}[%ds]%s))`, trace.serviceDims(), trace.span.requests, selector, seconds, shift)
}

// For end E in the hour starting at H, (H-167h, H] is always inside (E-168h, E].
// Re-read the first and last hour relative to E, skipping any part already scanned by
// the selected range. Overlap with the fixed middle keeps the boundary exact even at
// fractional seconds. A zero value denotes history, irrespective of span kind.
func serviceHistoryEdges(trace traceMetrics, seconds int) string {
	offset := max(historyMiddleSeconds, seconds)
	edges := serviceSeen(trace, "", historySeconds-offset, offset)
	if seconds < historyEdgeSeconds {
		edges += " or " + serviceSeen(trace, "", historyEdgeSeconds-seconds, seconds)
	}
	return "0 * (" + edges + ")"
}

type serviceHistoryEntry struct {
	key     [sha256.Size]byte
	expires time.Time
	rows    model.Vector // immutable, including all metric label maps
}

type serviceHistoryCache struct {
	mu      sync.Mutex
	entries []serviceHistoryEntry
	flight  singleflight.Group
}

func (c *serviceHistoryCache) read(key [sha256.Size]byte) (model.Vector, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.entries = slices.DeleteFunc(c.entries, func(e serviceHistoryEntry) bool { return !now.Before(e.expires) })
	for _, e := range c.entries {
		if e.key == key {
			return e.rows, true
		}
	}
	return nil, false
}

func (m *Module) fixedServiceHistory(ctx context.Context, prom v1.API, base config.Component, dialects traceMetricSet, end time.Time, cacheable bool) (model.Vector, error) {
	at := end.Truncate(historyBucket)
	query := func(trace traceMetrics) string {
		return "0 * (" + serviceSeen(trace, "", historyMiddleSeconds, 0) + ")"
	}
	primary, other := query(dialects.traceMetrics), ""
	if dialects.alt != nil {
		other = query(*dialects.alt)
	}
	load := func(ctx context.Context) (model.Vector, error) {
		read := func(q string) (model.Vector, error) {
			v, warnings, err := m.instantVector(ctx, prom, q, at)
			if err == nil && len(warnings) > 0 {
				return nil, &statusError{http.StatusBadGateway, "Prometheus returned a partial service metrics response"}
			}
			return v, err
		}
		v, err := read(primary)
		if err != nil || other == "" {
			return v, err
		}
		alt, err := read(other)
		if err != nil {
			return nil, err
		}
		return dialects.mergeVectors(v, *dialects.alt, alt), nil
	}
	cache := m.serviceHistory
	if cache == nil || !cacheable {
		return load(ctx)
	}
	// Fingerprint the exact queries as well as the source. A label, metric or dialect change
	// must not reuse a differently shaped result, even with the same URL.
	key := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q %q", base.URL, base.AuthHeader, at.Unix(), primary, other))
	if rows, ok := cache.read(key); ok {
		return rows, nil
	}
	result := cache.flight.DoChan(string(key[:]), func() (any, error) {
		if rows, ok := cache.read(key); ok {
			return rows, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.timeout)
		defer cancel()
		rows, err := load(loadCtx)
		if err != nil {
			return nil, err
		}
		if err := loadCtx.Err(); err != nil {
			return nil, err
		}
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if len(cache.entries) == serviceHistoryLimit {
			cache.entries = slices.Delete(cache.entries, 0, 1)
		}
		cache.entries = append(cache.entries, serviceHistoryEntry{key, time.Now().Add(serviceHistoryTTL), rows})
		return rows, nil
	})
	select {
	case got := <-result:
		if got.Err != nil {
			return nil, got.Err
		}
		return got.Val.(model.Vector), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

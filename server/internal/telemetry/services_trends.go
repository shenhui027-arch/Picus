package telemetry

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/singleflight"
)

func serviceErrorRate(trace traceMetrics, selector, window string) string {
	return spanErrorRate(trace.serviceRate(selector, window),
		trace.serviceRate(selector+","+trace.statusCode+traceErrors, window),
		trace.serviceRate(selector+","+trace.statusCode+`=""`, window))
}

// Group by exact scope so a page never selects the cross product of names and scopes.
// A nil selection is reserved for the unpaginated response.
func serviceTrendQuery(trace traceMetrics, window string, ids []serviceIdentity) string {
	if ids == nil {
		return serviceErrorRate(trace, traceInboundKinds, window)
	}
	groups := make(map[string][]string)
	for _, id := range ids {
		scope := fmt.Sprintf(`service_namespace=%q,deployment_environment=%q`, id.namespace, id.environment)
		groups[scope] = append(groups[scope], id.name)
	}
	parts := make([]string, 0, len(groups))
	for _, scope := range slices.Sorted(maps.Keys(groups)) {
		names := groups[scope]
		var selector string
		if len(names) == 1 {
			selector = fmt.Sprintf(`%s,%s,%s=%q`, traceInboundKinds, scope, trace.service, names[0])
		} else {
			for i, name := range names {
				names[i] = regexp.QuoteMeta(name)
			}
			selector = fmt.Sprintf(`%s,%s,%s=~%q`, traceInboundKinds, scope, trace.service, strings.Join(names, "|"))
		}
		parts = append(parts, serviceErrorRate(trace, selector, window))
	}
	return strings.Join(parts, " or ")
}

func serviceTrendStep(tr timeRange) int {
	return max(60, (tr.seconds()+29)/30)
}

func (m *Module) serviceTrends(ctx context.Context, prom v1.API, tr timeRange, dialects traceMetricSet, ids []serviceIdentity) (map[serviceIdentity][]point, error) {
	step := serviceTrendStep(tr)
	window := promDuration(max(step, 120))
	read := func(trace traceMetrics) (model.Matrix, error) {
		matrix, warnings, err := m.rangeMatrix(ctx, prom, serviceTrendQuery(trace, window, ids), tr, step)
		if err == nil && len(warnings) > 0 {
			return nil, fmt.Errorf("partial service trend response")
		}
		return matrix, err
	}
	matrix, err := read(dialects.traceMetrics)
	if err != nil {
		return nil, err
	}
	if alt := dialects.alt; alt != nil {
		other, err := read(*alt)
		if err != nil {
			return nil, err
		}
		for _, row := range other {
			alt.alignServiceLabel(row.Metric, dialects.service)
		}
		matrix = mergeTraceRows(matrix, other, func(row *model.SampleStream) serviceIdentity {
			return dialects.identity(row.Metric)
		})
	}
	return trendPoints(dialects.traceMetrics, matrix), nil
}

// The snapshot owns this cache, so its lifetime, time range, sources and dialects
// all match the verdicts. A present nil slice is a successful empty result.
type serviceTrendCache struct {
	mu     sync.Mutex
	points map[serviceIdentity][]point
	flight singleflight.Group
}

func (m *Module) pageTrends(ctx context.Context, prom v1.API, tr timeRange, snapshot *serviceSnapshot, page []serviceItem) (*time.Duration, bool) {
	ids := make([]serviceIdentity, len(page))
	for i, item := range page {
		ids[i] = serviceIdentity{item.Namespace, item.Environment, item.Name}
	}
	cache := &snapshot.trends
	result := cache.flight.DoChan(fmt.Sprintf("%q", ids), func() (any, error) {
		cache.mu.Lock()
		var missing []serviceIdentity
		for _, id := range ids {
			if _, ok := cache.points[id]; !ok {
				missing = append(missing, id)
			}
		}
		cache.mu.Unlock()
		if len(missing) == 0 {
			return nil, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.timeout)
		defer cancel()
		start := time.Now()
		points, err := m.serviceTrends(loadCtx, prom, tr, snapshot.trace, missing)
		elapsed := time.Since(start)
		if err != nil {
			return &elapsed, err
		}
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if cache.points == nil {
			cache.points = make(map[serviceIdentity][]point)
		}
		for _, id := range missing {
			if _, ok := cache.points[id]; !ok {
				cache.points[id] = points[id]
			}
		}
		return &elapsed, nil
	})
	select {
	case got := <-result:
		elapsed, _ := got.Val.(*time.Duration)
		if got.Err != nil {
			return elapsed, false
		}
		cache.mu.Lock()
		defer cache.mu.Unlock()
		for i, id := range ids {
			if trend := cache.points[id]; trend != nil {
				page[i].Trend = trend
			}
		}
		return elapsed, true
	case <-ctx.Done():
		return nil, false
	}
}

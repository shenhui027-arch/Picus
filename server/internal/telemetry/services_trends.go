package telemetry

import (
	"context"
	"fmt"
	"maps"
	"math"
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

func serviceTrendQuery(trace traceMetrics, window string, ids []serviceIdentity) string {
	return scopedServiceQuery(trace, ids, func(selector string) string {
		return serviceErrorRate(trace, selector, window)
	})
}

// Keep the percentile and its supporting traffic in the same dialect. In a
// mixed store a missing operation sample must not fall back to another source.
func (data *fetched) readServiceLatency(dialects traceMetricSet, window string, read func(string) (model.Vector, error)) error {
	data.p99 = make(map[serviceIdentity]float64)
	data.slowOperationRPS = make(map[serviceIdentity]float64)
	sources := [...]*traceMetrics{&dialects.traceMetrics, dialects.alt}
	var candidates [len(sources)][]serviceIdentity
	for i, source := range sources {
		if source == nil {
			continue
		}
		query := fmt.Sprintf(`histogram_quantile(0.99, sum by (%s, le) (rate(%s{%s}[%s])))`, source.serviceDims(), source.span.duration, traceInboundKinds, window)
		if source.span.durationMillis {
			query += " / 1000"
		}
		rows, err := read(query)
		if err != nil {
			return err
		}
		for _, row := range rows {
			id := source.identity(row.Metric)
			if _, seen := data.p99[id]; seen || id.name == "" || !dialects.accepts(id, i == 1) {
				continue
			}
			value := float64(row.Value)
			data.p99[id] = value
			if value >= p99DegradedSecs && !math.IsInf(value, 0) {
				candidates[i] = append(candidates[i], id)
			}
		}
	}
	// Read both service percentiles before spending any of the remaining
	// query budget on optional corroboration.
	for i, ids := range candidates {
		if len(ids) == 0 {
			continue
		}
		source := sources[i]
		// Bound selector size and the number of requests even in a widespread incident.
		filter := ids
		if len(ids) > maxServicePageSize {
			filter = nil
		}
		rows, err := read(slowOperationRate(*source, window, filter))
		if err != nil {
			data.slowRatesUnavailable = true
			continue // keep the measured P99, with no positive evidence of degradation
		}
		rates := make(map[serviceIdentity]float64, len(rows))
		for _, row := range rows {
			rates[source.identity(row.Metric)] = float64(row.Value)
		}
		for _, id := range ids {
			if rate, ok := rates[id]; ok {
				data.slowOperationRPS[id] = rate
			}
		}
	}
	return nil
}

// Measure the population behind slow operation histograms, in the same units
// and time window as the service percentile.
func slowOperationRate(trace traceMetrics, window string, ids []serviceIdentity) string {
	threshold := p99DegradedSecs
	if trace.span.durationMillis {
		threshold *= 1000
	}
	dims := trace.serviceDims()
	op := dims + ", span_kind, span_name"
	return scopedServiceQuery(trace, ids, func(selector string) string {
		rate := fmt.Sprintf(`sum by (%s) (rate(%s{%s,le="+Inf"}[%s]))`, op, trace.span.duration, selector, window)
		p99 := fmt.Sprintf(`histogram_quantile(0.99, sum by (%s, le) (rate(%s{%s}[%s])))`, op, trace.span.duration, selector, window)
		return fmt.Sprintf("max by (%s) (%s and %s >= %g)", dims, rate, p99, threshold)
	})
}

// Group by exact scope to avoid a cross product of names and scopes.
// A nil selection queries all identities, still grouped by scope.
func scopedServiceQuery(trace traceMetrics, ids []serviceIdentity, query func(string) string) string {
	if ids == nil {
		return query(traceInboundKinds)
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
		parts = append(parts, query(selector))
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
		matrix = slices.DeleteFunc(matrix, func(row *model.SampleStream) bool { return !dialects.accepts(dialects.identity(row.Metric), false) })
		other = slices.DeleteFunc(other, func(row *model.SampleStream) bool { return !dialects.accepts(alt.identity(row.Metric), true) })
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

package telemetry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/config"
)

const (
	objectSpan         = "span"
	objectServiceGraph = "service_graph"
	traceDialectWindow = time.Hour
	traceDialectTTL    = 10 * time.Minute
	traceHistoryLimit  = 64
	traceProbePrefix   = "group by (__name__) (last_over_time("
	traceServiceDims   = "service_namespace, deployment_environment"
	traceEdgeDims      = "client, client_service_namespace, client_deployment_environment, server, server_service_namespace, server_deployment_environment"
	traceErrors        = `=~"STATUS_CODE_ERROR|Error|ERROR|error"`
)

type traceMetricGroup struct {
	requests, failed, duration string
	durationMillis             bool
	clientDuration             string
	clientDurationMillis       bool
}

type traceMetrics struct {
	span, graph         traceMetricGroup
	service, statusCode string
}

// traceMetricSet carries the primary dialects and a second span dialect observed in the window.
type traceMetricSet struct {
	traceMetrics
	alt *traceMetrics
	// Set only on a request-local copy. A missing percentile or status label must
	// never switch the service to the other collector.
	alternate map[serviceIdentity]bool
}

type traceProbeResult struct {
	metrics traceMetricSet
	err     error
}

type traceHistoryKey struct {
	directory *dialectCatalog
	url, auth string
	end       time.Time
	lookback  time.Duration
}

type traceProbeCache struct {
	sourceProbe[traceProbeResult]
	historyMu sync.Mutex
	history   map[traceHistoryKey]*sourceProbe[traceProbeResult]
	order     []traceHistoryKey
}

func (p *traceProbeCache) historical(key traceHistoryKey) *sourceProbe[traceProbeResult] {
	p.historyMu.Lock()
	defer p.historyMu.Unlock()
	if entry := p.history[key]; entry != nil {
		return entry
	}
	if p.history == nil {
		p.history = make(map[traceHistoryKey]*sourceProbe[traceProbeResult], traceHistoryLimit)
	}
	if len(p.order) == traceHistoryLimit {
		delete(p.history, p.order[0])
		p.order = p.order[1:]
	}
	entry := &sourceProbe[traceProbeResult]{}
	p.history[key] = entry
	p.order = append(p.order, key)
	return entry
}

func (t traceMetrics) labelsAndMetrics() map[string]string {
	unit := "s"
	if t.span.durationMillis {
		unit = "ms"
	}
	return map[string]string{
		"span_requests": t.span.requests, "span_duration": t.span.duration, "duration_unit": unit,
		"graph_requests": t.graph.requests, "service_label": t.service, "status_label": t.statusCode,
		"inbound_matcher": traceInboundKinds, "error_matcher": t.statusCode + traceErrors,
	}
}

func (t traceMetrics) serviceDims() string { return t.service + ", " + traceServiceDims }

func (t traceMetrics) serviceRate(selector, window string) string {
	return fmt.Sprintf(`sum by (%s) (rate(%s{%s}[%s]))`, t.serviceDims(), t.span.requests, selector, window)
}

// The page-wide Explore link must include secondary-only identities too.
// Match by the normalized service label and both scope labels, never by name alone.
func (s traceMetricSet) requestsQuery(window string) string {
	primary := s.serviceRate(traceInboundKinds, window)
	if s.alt == nil {
		return primary
	}
	other := s.alt.serviceRate(traceInboundKinds, window)
	if s.service != s.alt.service {
		other = fmt.Sprintf(`label_replace(%s, %q, "$1", %q, "(.*)")`, other, s.service, s.alt.service)
	}
	return fmt.Sprintf(`%s or on (%s) %s`, primary, s.serviceDims(), other)
}

func (t traceMetrics) identity(metric model.Metric) serviceIdentity {
	if t.service == "" {
		t.service = "service"
	}
	return serviceIdentity{string(metric["service_namespace"]), string(metric["deployment_environment"]), string(metric[model.LabelName(t.service)])}
}

// mergeDialects keeps all primary series and appends every series of an alternate-only identity.
func mergeDialects(primary, other model.Matrix, identity func(model.Metric) string) model.Matrix {
	return mergeTraceRows(primary, other, func(row *model.SampleStream) string { return identity(row.Metric) })
}

func mergeTraceRows[T any, K comparable](primary, other []T, identity func(T) K) []T {
	seen := make(map[K]bool, len(primary))
	for _, row := range primary {
		seen[identity(row)] = true
	}
	for _, row := range other {
		if !seen[identity(row)] {
			primary = append(primary, row)
		}
	}
	return primary
}

func (t traceMetrics) alignServiceLabel(metric model.Metric, label string) {
	if t.service != label {
		if value := metric[model.LabelName(t.service)]; value != "" {
			metric[model.LabelName(label)] = value
			delete(metric, model.LabelName(t.service))
		}
	}
}

func (t traceMetrics) mergeVectors(primary model.Vector, alt traceMetrics, other model.Vector) model.Vector {
	for _, row := range other {
		alt.alignServiceLabel(row.Metric, t.service)
	}
	return mergeTraceRows(primary, other, func(row *model.Sample) serviceIdentity { return t.identity(row.Metric) })
}

// Select once by inbound counter presence, including flat counters. Outbound-only
// discovery cannot displace an inbound service in the other dialect.
func (s *traceMetricSet) selectServices(primary, other model.Vector) {
	s.alternate = make(map[serviceIdentity]bool, len(primary)+len(other))
	for _, row := range other {
		if row.Value == 1 {
			s.alternate[s.alt.identity(row.Metric)] = true
		}
	}
	for _, row := range primary {
		if row.Value == 1 {
			s.alternate[s.identity(row.Metric)] = false
		}
	}
}

func (s traceMetricSet) accepts(id serviceIdentity, alternate bool) bool {
	chosen, ok := s.alternate[id]
	return !ok || chosen == alternate
}

func (s traceMetricSet) mergeServiceVectors(primary, other model.Vector) model.Vector {
	primary = slices.DeleteFunc(primary, func(row *model.Sample) bool { return !s.accepts(s.identity(row.Metric), false) })
	other = slices.DeleteFunc(other, func(row *model.Sample) bool { return !s.accepts(s.alt.identity(row.Metric), true) })
	return s.mergeVectors(primary, *s.alt, other)
}

// traceMetricProbe keeps the current-window behavior for callers without a query window.
func (m *Module) traceMetricProbe(ctx context.Context, prom v1.API, base config.Component) traceMetrics {
	now := m.now()
	set, _ := m.traceMetricProbeAt(ctx, prom, base, timeRange{now.Add(-traceDialectWindow), now})
	return set.traceMetrics
}

// traceMetricProbeAt picks the dialects the store holds inside window.
func (m *Module) traceMetricProbeAt(ctx context.Context, prom v1.API, base config.Component, window timeRange) (traceMetricSet, error) {
	directory := activeDialects.Load()
	spans, graphs := directory.byObject[objectSpan], directory.byObject[objectServiceGraph]
	actual := func(name string) string { return directory.metrics[name].actual }
	selectGroup := func(dialects []*Dialect, present model.LabelValues) *Dialect {
		for _, d := range dialects {
			if slices.Contains(present, model.LabelValue(actual(d.Trace.Requests))) {
				return d
			}
		}
		return dialects[0]
	}
	metricGroup := func(d *Dialect, present model.LabelValues) traceMetricGroup {
		t := d.Trace
		out := traceMetricGroup{requests: actual(t.Requests), failed: actual(t.Failed)}
		duration := func(metrics []TraceDuration) (string, bool) {
			for _, h := range metrics {
				if slices.Contains(present, model.LabelValue(actual(h.Metric))) {
					return actual(h.Metric), h.Unit == "ms"
				}
			}
			if len(metrics) > 0 {
				return actual(metrics[0].Metric), metrics[0].Unit == "ms"
			}
			return "", false
		}
		out.duration, out.durationMillis = duration(t.Duration)
		out.clientDuration, out.clientDurationMillis = duration(t.ClientDuration)
		return out
	}
	selectMetrics := func(d *Dialect, graph traceMetricGroup, present model.LabelValues, labels []string) traceMetrics {
		seen := make(map[string]bool, len(labels))
		for _, label := range labels {
			seen[label] = true
		}
		// Label roles use the span counter's observed labels, with declared defaults for missing data.
		service, status := d.Labels["service"], d.Labels["status"]
		service.From, status.From = "", ""
		return traceMetrics{span: metricGroup(d, present), graph: graph, service: resolveLabelRole(service, nil, seen),
			statusCode: resolveLabelRole(status, nil, seen)}
	}
	fallback := traceProbeResult{metrics: traceMetricSet{traceMetrics: selectMetrics(spans[0], metricGroup(graphs[0], nil), nil, nil)}}
	if m.traceProbe == nil || prom == nil {
		return fallback.metrics, nil
	}
	lookback := min(max(window.end.Sub(window.start), traceDialectWindow), 6*time.Hour)
	lookback = (lookback + time.Millisecond - 1).Truncate(time.Millisecond)
	cache := &m.traceProbe.sourceProbe
	ttl := traceDialectTTL
	if m.now().Sub(window.end) > traceDialectTTL {
		cache = m.traceProbe.historical(traceHistoryKey{directory, base.URL, base.AuthHeader, window.end.Truncate(traceDialectTTL).UTC(), lookback})
		// The history cache evicts completed windows by capacity. Probe failures still expire quickly.
		ttl = 1<<63 - 1
	}
	result := cache.get(ctx, base, directory, fallback, func(ctx context.Context) (traceProbeResult, time.Duration) {
		var names []string
		for _, d := range slices.Concat(spans, graphs) {
			for _, series := range d.Series {
				names = append(names, actual(series.Name))
			}
		}
		start := window.end.Add(-lookback)
		query := fmt.Sprintf(traceProbePrefix+"{__name__=~%q}[%s]))", strings.Join(names, "|"), model.Duration(lookback))
		vector, warnings, err := m.instantVector(ctx, prom, query, window.end)
		if err != nil || len(warnings) != 0 {
			if err == nil {
				err = fmt.Errorf("trace metric probe: %s", strings.Join(warnings, ", "))
			}
			return traceProbeResult{metrics: fallback.metrics, err: err}, time.Minute
		}
		values := make(model.LabelValues, 0, len(vector))
		for _, sample := range vector {
			if name := sample.Metric[model.MetricNameLabel]; name != "" {
				values = append(values, name)
			}
		}
		if len(values) == 0 {
			return fallback, ttl
		}
		primary := selectGroup(spans, values)
		graph := metricGroup(selectGroup(graphs, values), values)
		var labelErr error
		read := func(d *Dialect) traceMetrics {
			var labels []string
			requests := actual(d.Trace.Requests)
			if slices.Contains(values, model.LabelValue(requests)) {
				found, warnings, err := prom.LabelNames(ctx, []string{requests}, start, window.end)
				if err == nil && len(warnings) == 0 {
					labels = found
				} else {
					ttl = time.Minute
					if err == nil {
						err = fmt.Errorf("trace label probe: %s", strings.Join(warnings, ", "))
					}
					if labelErr == nil {
						labelErr = err
					}
				}
			}
			return selectMetrics(d, graph, values, labels)
		}
		set := traceMetricSet{traceMetrics: read(primary)}
		for _, d := range spans {
			if d != primary && slices.Contains(values, model.LabelValue(actual(d.Trace.Requests))) {
				alt := read(d)
				set.alt = &alt
				break
			}
		}
		return traceProbeResult{metrics: set, err: labelErr}, ttl
	})
	if ctx.Err() != nil {
		return result.metrics, ctx.Err()
	}
	return result.metrics, result.err
}

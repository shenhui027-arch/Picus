package telemetry

import (
	"context"
	"fmt"
	"slices"
	"strings"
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

func (t traceMetrics) identity(metric model.Metric) serviceIdentity {
	if t.service == "" {
		t.service = "service"
	}
	return serviceIdentity{string(metric["service_namespace"]), string(metric["deployment_environment"]), string(metric[model.LabelName(t.service)])}
}

// traceMetricProbe selects span and graph dialects independently. A missing or unsupported metadata
// API falls back to the original Tempo queries, including their historical discovery and warnings.
func (m *Module) traceMetricProbe(ctx context.Context, prom v1.API, base config.Component) traceMetrics {
	directory := activeDialects.Load()
	spans, graphs := directory.byObject[objectSpan], directory.byObject[objectServiceGraph]
	actual := func(name string) string { return directory.metrics[name].actual }
	selectGroup := func(dialects []*Dialect, present model.LabelValues) (*Dialect, traceMetricGroup) {
		selected := dialects[0]
		for _, d := range dialects {
			if slices.Contains(present, model.LabelValue(actual(d.Trace.Requests))) {
				selected = d
				break
			}
		}
		t := selected.Trace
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
		return selected, out
	}
	selectMetrics := func(present model.LabelValues, labels []string) traceMetrics {
		d, span := selectGroup(spans, present)
		_, graph := selectGroup(graphs, present)
		seen := make(map[string]bool, len(labels))
		for _, label := range labels {
			seen[label] = true
		}
		// Label roles use the span counter's observed labels, with declared defaults for missing data.
		service, status := d.Labels["service"], d.Labels["status"]
		service.From, status.From = "", ""
		return traceMetrics{span: span, graph: graph, service: resolveLabelRole(service, nil, seen),
			statusCode: resolveLabelRole(status, nil, seen)}
	}
	fallback := selectMetrics(nil, nil)
	if m.traceProbe == nil || prom == nil {
		return fallback
	}
	return m.traceProbe.get(ctx, base, directory, fallback, func(ctx context.Context) (traceMetrics, time.Duration) {
		var names []string
		for _, d := range slices.Concat(spans, graphs) {
			for _, series := range d.Series {
				names = append(names, actual(series.Name))
			}
		}
		now := m.now()
		start := now.Add(-traceDialectWindow)
		query := fmt.Sprintf(traceProbePrefix+"{__name__=~%q}[1h]))", strings.Join(names, "|"))
		vector, warnings, err := m.instantVector(ctx, prom, query, now)
		if err != nil || len(warnings) != 0 {
			return fallback, time.Minute
		}
		values := make(model.LabelValues, 0, len(vector))
		for _, sample := range vector {
			if name := sample.Metric[model.MetricNameLabel]; name != "" {
				values = append(values, name)
			}
		}
		if len(values) == 0 {
			return fallback, traceDialectTTL
		}
		_, span := selectGroup(spans, values)
		var labels []string
		ttl := traceDialectTTL
		if slices.Contains(values, model.LabelValue(span.requests)) {
			found, warnings, err := prom.LabelNames(ctx, []string{span.requests}, start, now)
			if err == nil && len(warnings) == 0 {
				labels = found
			} else {
				ttl = time.Minute
			}
		}
		return selectMetrics(values, labels), ttl
	})
}

package telemetry

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	apmEdgeLabels = "client,server,client_service_namespace,server_service_namespace,client_deployment_environment,server_deployment_environment,connection_type,virtual_node,client_db_system,client_server_address,client_server_port"
	apmServerKind = `span_kind=~"SPAN_KIND_SERVER|SERVER|Server|server"`
)

// APMMetricRole classifies metric names declared by the service and edge dialects.
func APMMetricRole(name string) string {
	directory := activeDialects.Load()
	for _, d := range slices.Concat(directory.byObject[objectSpan], directory.byObject[objectServiceGraph]) {
		if name == directory.metrics[d.Trace.Requests].actual {
			return "requests"
		}
		for _, h := range slices.Concat(d.Trace.Duration, d.Trace.ClientDuration) {
			actual := directory.metrics[h.Metric].actual
			if name == actual || name == strings.TrimSuffix(actual, "_bucket") {
				return "latency"
			}
		}
	}
	return ""
}

func IsAPMLatencyMetric(name string) bool { return APMMetricRole(name) == "latency" }

// APMErrorMatcher recognizes the declared span status labels and exact error values.
func APMErrorMatcher(metric, label, value string, alternatives bool) bool {
	directory := activeDialects.Load()
	for _, d := range directory.byObject[objectSpan] {
		role := d.Labels["status"]
		if directory.metrics[d.Trace.Requests].actual != metric || (label != role.Default && !slices.Contains(role.Candidates, label)) {
			continue
		}
		values := []string{value}
		if alternatives {
			values = strings.Split(value, "|")
		}
		for _, v := range values {
			if !slices.Contains([]string{"STATUS_CODE_ERROR", "Error", "ERROR", "error"}, v) {
				return false
			}
		}
		return true
	}
	return false
}

type apmSelector struct {
	match []string
	// For edges of a service, select both directions before ranking or limiting.
	peer  [2][]string
	group string
	edges bool
	trace traceMetrics
}

func (s *apmSelector) bindTrace(trace traceMetrics) {
	s.trace = trace
	if !s.edges {
		for i, matcher := range s.match {
			if value, ok := strings.CutPrefix(matcher, "service="); ok {
				s.match[i] = trace.service + "=" + value
			}
		}
	}
}

func (s apmSelector) metricGroup() traceMetricGroup {
	if s.edges {
		return s.trace.graph
	}
	return s.trace.span
}

func apmSelect(q url.Values, mode string) (apmSelector, error) {
	edgeFilter := q.Has("client") || q.Has("server")
	s := apmSelector{edges: mode == "edges" || edgeFilter}
	if edgeFilter && mode != "edges" && mode != "latency" && mode != "baseline" {
		return s, badRequest("telemetry.apm_scope_conflict", "这个查询需要服务筛选")
	}
	fields := [][2]string{
		{"service", "service"}, {"endpoint", "span_name"}, {"instance", "service_instance_id"},
		{"namespace", "service_namespace"}, {"environment", "deployment_environment"},
	}
	if s.edges {
		bothSides := mode == "edges" && !edgeFilter && strings.TrimSpace(q.Get("service")) != ""
		for _, pair := range fields {
			if !q.Has(pair[0]) {
				continue
			}
			if !bothSides || pair[0] == "endpoint" || pair[0] == "instance" {
				return s, badRequest("telemetry.apm_scope_conflict", "服务筛选与调用边筛选只能选一种")
			}
			for i, side := range []string{"client", "server"} {
				label := side
				if pair[0] != "service" {
					label += "_" + pair[1]
				}
				s.peer[i] = append(s.peer[i], label+"="+strconv.Quote(q.Get(pair[0])))
			}
		}
		fields = nil
		for _, label := range strings.Split(apmEdgeLabels, ",") {
			fields = append(fields, [2]string{label, label})
		}
		if mode != "edges" && (q.Get("client") == "" || q.Get("server") == "") {
			return s, badRequest("telemetry.apm_edge_required", "请同时指定 client 和 server")
		}
	} else {
		if strings.TrimSpace(q.Get("service")) == "" {
			return s, badRequest("telemetry.apm_service_required", "请指定 service")
		}
		s.match = append(s.match, apmServerKind)
	}
	for _, pair := range fields {
		if q.Has(pair[0]) {
			s.match = append(s.match, pair[1]+"="+strconv.Quote(q.Get(pair[0])))
		}
	}
	switch mode {
	case "endpoints":
		s.group = "span_name"
	case "instances":
		s.group = "service_instance_id"
	case "edges":
		s.group = apmEdgeLabels
	}
	if mode == "endpoints" || mode == "instances" {
		s.match = append(s.match, s.group+`!=""`)
	}
	return s, nil
}

// Apply the counter function before grouping so resets on different replicas are handled separately.
func (s apmSelector) aggregate(metric, extra, fn string, seconds, days int, buckets bool) string {
	match := slices.Clone(s.match)
	match = append(match, extra)
	match = slices.DeleteFunc(match, func(v string) bool { return v == "" })
	group := s.group
	if buckets {
		group = strings.TrimPrefix(group+",le", ",")
	}
	offset := ""
	if days > 0 {
		offset = fmt.Sprintf(" offset %dd", days)
	}
	series := func(side []string) string {
		return fmt.Sprintf("%s(%s{%s}[%ds]%s)", fn, metric, strings.Join(slices.Concat(match, side), ","), seconds, offset)
	}
	expr := series(s.peer[0])
	if len(s.peer[1]) > 0 {
		// Vector union keeps self-calls once, including each distinct histogram bucket.
		expr += " or " + series(s.peer[1])
	}
	return fmt.Sprintf("sum by (%s) (%s)", group, expr)
}

func (s apmSelector) histogram(fn string, seconds, days int) string {
	return s.aggregate(s.metricGroup().duration, "", fn, seconds, days, true)
}

func (s apmSelector) red(fn string, seconds, days int) (calls, errorRate, histogram string) {
	metric := s.metricGroup().requests
	calls = s.aggregate(metric, "", fn, seconds, days, false)
	if s.edges {
		failed := s.aggregate(s.trace.graph.failed, "", fn, seconds, days, false)
		errorRate = "(" + failed + " / (" + calls + " > 0))"
	} else {
		failed := s.aggregate(metric, s.trace.statusCode+traceErrors, fn, seconds, days, false)
		unlabelled := s.aggregate(metric, s.trace.statusCode+`=""`, fn, seconds, days, false)
		errorRate = spanErrorRate(calls, failed, unlabelled)
	}
	return calls, errorRate, s.histogram(fn, seconds, days)
}

// Fill absent failure counters only for identities with traffic and complete status labels.
func spanErrorRate(calls, failed, unlabelled string) string {
	return "((" + failed + " or (" + calls + " * 0)) / (" + calls + " > 0) unless " + unlabelled + ")"
}

func (s apmSelector) quantile(q, histogram string) string {
	expr := "histogram_quantile(" + q + ", " + histogram + ")"
	if !s.metricGroup().durationMillis {
		expr += " * 1000"
	}
	return expr
}

type apmRow struct {
	Labels    map[string]string `json:"labels"`
	Requests  *float64          `json:"requests"`
	RPS       *float64          `json:"rps"`
	ErrorRate *float64          `json:"error_rate"`
	P50       *float64          `json:"p50_ms"`
	P95       *float64          `json:"p95_ms"`
	P99       *float64          `json:"p99_ms"`
}

func finiteMetric(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

const (
	apmBaselineUnavailable      = "baseline_unavailable"
	apmProfileLabelsUnavailable = "profile_labels_unavailable"
)

// APMWarningCodes lists the platform's APM warnings for the console translations.
func APMWarningCodes() []string { return []string{apmBaselineUnavailable, apmProfileLabelsUnavailable} }

func apmWarnings(warnings []v1.Warnings) []string {
	out := []string{}
	for _, batch := range warnings {
		for _, warning := range batch {
			if !slices.Contains(out, warning) {
				out = append(out, warning)
			}
		}
	}
	return out
}

func (m *Module) apmBreakdown(w http.ResponseWriter, r *http.Request, _ auth.User) {
	mode := strings.TrimPrefix(r.URL.Path, apiPrefix+"/apm/")
	q := r.URL.Query()
	selector, err := apmSelect(q, mode)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	limit, err := parseLimit(r, 30, 100)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	order := q.Get("sort")
	if order == "" {
		order = "requests"
		if mode == "endpoints" {
			order = "p99"
		}
	}
	if !slices.Contains([]string{"requests", "error_rate", "p50", "p95", "p99"}, order) {
		m.fail(w, r, prometheusSource, badRequest("telemetry.apm_sort_invalid", "sort 可用 requests、error_rate、p50、p95 或 p99"))
		return
	}
	prom, base, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	dialects, _ := m.traceMetricProbeAt(ctx, prom, base, tr)
	selector.bindTrace(dialects.traceMetrics)
	calls, errorRate, histogram := selector.red("increase", tr.seconds(), 0)
	queries := []string{calls, errorRate, selector.quantile("0.50", histogram), selector.quantile("0.95", histogram), selector.quantile("0.99", histogram)}
	vectors := make([]model.Vector, len(queries))
	warnings := make([]v1.Warnings, len(queries))
	g, ctx := errgroup.WithContext(ctx)
	for i, query := range queries {
		g.Go(func() error {
			var err error
			vectors[i], warnings[i], err = m.instantVector(ctx, prom, query, tr.end)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items := map[model.Fingerprint]*apmRow{}
	for i, vector := range vectors {
		for _, sample := range vector {
			key := sample.Metric.Fingerprint()
			item := items[key]
			if item == nil {
				item = &apmRow{Labels: labelMap(sample.Metric)}
				items[key] = item
			}
			value := finiteMetric(float64(sample.Value))
			switch i {
			case 0:
				item.Requests = value
				if value != nil {
					item.RPS = finiteMetric(*value / float64(tr.seconds()))
				}
			case 1:
				item.ErrorRate = value
			case 2:
				item.P50 = value
			case 3:
				item.P95 = value
			case 4:
				item.P99 = value
			}
		}
	}
	ranked := make([]*apmRow, 0, len(items))
	for _, item := range items {
		ranked = append(ranked, item)
	}
	valueOf := func(item *apmRow) float64 {
		value := item.Requests
		switch order {
		case "error_rate":
			value = item.ErrorRate
		case "p50":
			value = item.P50
		case "p95":
			value = item.P95
		case "p99":
			value = item.P99
		}
		if value == nil {
			return math.Inf(-1)
		}
		return *value
	}
	edgeLabels := strings.Split(apmEdgeLabels, ",")
	slices.SortFunc(ranked, func(a, b *apmRow) int {
		if c := cmp.Compare(valueOf(b), valueOf(a)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Labels[selector.group], b.Labels[selector.group]); c != 0 {
			return c
		}
		for _, label := range edgeLabels {
			if c := cmp.Compare(a.Labels[label], b.Labels[label]); c != 0 {
				return c
			}
		}
		return 0
	})
	body := list(ranked[:min(limit, len(ranked))])
	body["source"], body["warnings"], body["matched"] = base.Label, apmWarnings(warnings), len(ranked)
	body["truncated"], body["sort"], body["window"] = len(ranked) > limit, order, apmWindow(tr)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func apmWindow(tr timeRange) [2]int64 { return [2]int64{tr.start.UnixMilli(), tr.end.UnixMilli()} }

func (m *Module) apmCapabilities(w http.ResponseWriter, r *http.Request, _ auth.User) {
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	lokiConfigured := m.source(lokiSource.name).URL != ""
	esConfigured := m.source(elasticsearchSource.name).URL != ""
	osConfigured := m.source(opensearchSource.name).URL != ""
	body := map[string]any{"profiling": m.apm.Profiles.Provider, "tempo_configured": m.source(tempoSource.name).URL != "",
		"loki_configured": lokiConfigured, "elasticsearch_configured": esConfigured,
		"opensearch_configured": osConfigured, "logs_configured": lokiConfigured || esConfigured || osConfigured,
		"apdex_threshold_ms": m.apm.ApdexThreshold.Seconds() * 1000,
		"window":             apmWindow(tr)}
	if m.source(prometheusSource.name).URL == "" {
		body["metrics_status"] = "unconfigured"
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	prom, base, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	trace, _ := m.traceMetricProbeAt(ctx, prom, base, tr)
	metrics := map[string]string{"requests": trace.span.requests + "{" + apmServerKind + "}", "errors": trace.span.requests + "{" + apmServerKind + "," + trace.statusCode + `!=""}`,
		"endpoints": trace.span.requests + "{" + apmServerKind + `,span_name!=""}`, "instances": trace.span.requests + "{" + apmServerKind + `,service_instance_id!=""}`,
		"latency": trace.span.duration + "{" + apmServerKind + "}", "edges": trace.graph.requests, "edge_errors": trace.graph.failed, "edge_latency": trace.graph.duration}
	if service := r.URL.Query().Get("service"); service != "" {
		for name, metric := range metrics {
			if strings.HasPrefix(metric, trace.span.requests+"{") || strings.HasPrefix(metric, trace.span.duration+"{") {
				metrics[name] = strings.TrimSuffix(metric, "}") + "," + trace.service + "=" + strconv.Quote(service) + "}"
			}
		}
	}
	var terms []string
	for name, metric := range metrics {
		terms = append(terms, fmt.Sprintf(`label_replace(count(present_over_time(%s[%ds])), "capability", %q, "", "")`, metric, tr.seconds(), name))
	}
	slices.Sort(terms)
	vector, warnings, err := m.instantVector(ctx, prom, strings.Join(terms, " or "), tr.end)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	available := make(map[string]bool, len(metrics))
	for name := range metrics {
		available[name] = false
	}
	for _, sample := range vector {
		if name := string(sample.Metric["capability"]); metrics[name] != "" {
			available[name] = sample.Value > 0
		}
	}
	body["source"], body["metrics_status"], body["metrics"], body["warnings"] = base.Label, "ok", available, nonNil(warnings)
	if len(warnings) != 0 {
		body["metrics_status"] = "partial"
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

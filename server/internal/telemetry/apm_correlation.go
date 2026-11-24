package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const logTraceField = `(?i)(?:^|[\s{,])["']?trace[_-]?id["']?\s*[:=]\s*["']?`

var logTracePattern = regexp.MustCompile(logTraceField + `([0-9a-f]{16,32})(?:[^\w]|$)`)
var logTraceLabels = []string{"trace_id", "traceid", "traceID", "traceId"}

func logTraceID(labels, metadata map[string]string, line string) string {
	for _, fields := range []map[string]string{metadata, labels} {
		for _, key := range logTraceLabels {
			if id := fields[key]; traceIDPattern.MatchString(id) && strings.Trim(id, "0") != "" {
				return strings.ToLower(id)
			}
		}
	}
	if match := logTracePattern.FindStringSubmatch(line); len(match) == 2 && strings.Trim(match[1], "0") != "" {
		return strings.ToLower(match[1])
	}
	return ""
}

func (m *Module) traceLogs(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	if !traceIDPattern.MatchString(id) || strings.Trim(id, "0") == "" {
		m.failTrace(w, r, badRequest("telemetry.invalid_trace_id", "Trace ID 格式不对"))
		return
	}
	limit, err := parseLimit(r, 30, 100)
	if m.failTrace(w, r, err) {
		return
	}
	base, err := m.baseURL(tempoSource)
	if m.failTrace(w, r, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	trace, err := m.loadTraceView(ctx, base, id)
	if m.failTrace(w, r, err) {
		return
	}
	q := r.URL.Query()
	service, spanID := q.Get("service"), q.Get("span_id")
	start, end := trace.Start, trace.Start+trace.DurationMs
	found := service == "" && spanID == ""
	for _, span := range trace.Spans {
		if (service == "" || span.Service == service) && (spanID == "" || span.SpanID == strings.ToLower(spanID)) {
			found = true
			if spanID != "" {
				service, start, end = span.Service, span.Start, span.Start+span.DurationMs
			}
			break
		}
	}
	if !found {
		m.failTrace(w, r, badRequest("telemetry.trace_log_scope", "调用链中找不到指定的服务或 span"))
		return
	}
	if start <= 0 || end-start > float64(maxRangeSpan.Milliseconds()) {
		m.failTrace(w, r, badRequest("telemetry.trace_log_window", "调用链时间范围无效"))
		return
	}
	tr := timeRange{time.UnixMicro(int64(start * 1000)), time.UnixMicro(int64(end * 1000)).Add(time.Millisecond)}
	selector := `{service_name=~".+"}`
	if service != "" {
		selector = "{service_name=" + strconv.Quote(service) + "}"
	}
	// Match the same ID across legacy shorter IDs and padded OTLP hex IDs.
	id = strings.TrimLeft(strings.ToLower(id), "0")
	pattern := "(?i)0*" + id
	matchers := make([]string, len(logTraceLabels))
	for i, label := range logTraceLabels {
		matchers[i] = label + "=~" + strconv.Quote(pattern)
	}
	queries := [2]string{selector + " | " + strings.Join(matchers, " or "),
		selector + " |~ " + strconv.Quote(logTraceField+"0*"+id+`(?:[^\w]|$)`)}
	group, ctx := errgroup.WithContext(ctx)
	var logs [2][]logItem
	var sources [2]string
	for i, query := range queries {
		group.Go(func() error {
			var err error
			logs[i], sources[i], err = m.readLogItems(ctx, query, tr, limit)
			return err
		})
	}
	var errorCount *int64
	if service != "" {
		group.Go(func() error {
			query := fmt.Sprintf("sum(count_over_time((%s%s | keep service_name)[%dms]))", selector, overviewLevelFilter(map[string]bool{"error": true, "fatal": true}), max(1, tr.end.Sub(tr.start).Milliseconds()))
			kind, raw, _, err := m.lokiGet(ctx, "/loki/api/v1/query", url.Values{"query": {query}, "time": {nanos(tr.end)}})
			if err != nil {
				return err
			}
			var vec []lokiVectorSample
			if kind != "vector" || json.Unmarshal(raw, &vec) != nil || len(vec) > 1 {
				return &badResponseError{errors.New("invalid Loki error log count")}
			}
			n := int64(0)
			if len(vec) != 0 {
				v, err := lokiCountValue(vec[0].Value)
				if err != nil {
					return err
				}
				n = int64(v.value)
			}
			errorCount = &n
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	type logKey struct {
		time         int64
		line, labels string
	}
	first := map[logKey]int{}
	var rows []logItem
	for i, batch := range logs {
		for _, row := range batch {
			if strings.TrimLeft(row.TraceID, "0") != id {
				continue
			}
			labels, _ := json.Marshal(row.Labels)
			key := logKey{row.ns, row.Line, string(labels)}
			if i == 0 {
				first[key]++
			} else if first[key] > 0 {
				first[key]--
				continue
			}
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(a, b logItem) int { return cmp.Compare(b.ns, a.ns) })
	body := list(rows[:min(limit, len(rows))])
	body["source"], body["window"], body["trace_id"], body["service"] = sources[0], apmWindow(tr), trace.TraceID, service
	body["service_error_log_count"], body["instrumentation"] = errorCount, trace.Instrumentation
	body["partial"], body["truncated"] = trace.Partial, len(logs[0]) >= limit || len(logs[1]) >= limit || len(rows) > limit
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) apmCoverage(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	s, err := apmSelect(q, "coverage")
	if m.failTrace(w, r, err) {
		return
	}
	tr, err := m.parseRange(r)
	if m.failTrace(w, r, err) {
		return
	}
	base, err := m.baseURL(tempoSource)
	if m.failTrace(w, r, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	filters := url.Values{"service": {q.Get("service")}, "namespace": {q.Get("namespace")},
		"environment": {q.Get("environment")}, "endpoint": {q.Get("endpoint")}, "instance": {q.Get("instance")}}
	query, err := traceSearchQuery(filters, "", 0)
	if m.failTrace(w, r, err) {
		return
	}
	if q.Get("endpoint") == "" {
		query = strings.TrimSuffix(query, " }") + " && kind = server }"
	}
	refs, err := m.searchTraces(ctx, base, query, "", tr, maxTraceLimit)
	if m.failTrace(w, r, err) {
		return
	}
	idSet := make(map[string]bool, len(refs))
	sample := make([]string, 0, 5)
	for _, ref := range refs {
		if idSet[ref.TraceID] || !traceIDPattern.MatchString(ref.TraceID) || strings.Trim(ref.TraceID, "0") == "" {
			continue
		}
		idSet[ref.TraceID] = true
		if len(sample) < cap(sample) {
			sample = append(sample, ref.TraceID)
		}
	}
	group, ctx := errgroup.WithContext(ctx)
	sampled := make([]traceView, len(sample))
	sampleErrors := make([]string, len(sample))
	for i, id := range sample {
		group.Go(func() error {
			trace, err := m.loadTraceView(ctx, base, id)
			switch {
			case errors.Is(err, errTraceNotFound):
				sampleErrors[i] = "telemetry.trace_not_found"
			case err != nil:
				_, sampleErrors[i], _, _ = m.classify(tempoSource, err)
			default:
				sampled[i] = trace
			}
			return nil
		})
	}
	var requests *float64
	var metricWarnings []string
	var metricsSource, metricsError string
	group.Go(func() error {
		prom, source, err := m.promAPI()
		metricsSource = source.Label
		if err == nil {
			query := s.aggregate(apmCalls, "", "increase", tr.seconds(), 0, false)
			vector, warnings, queryErr := m.instantVector(ctx, prom, query, tr.end)
			err, metricWarnings = queryErr, warnings
			if err == nil && len(vector) == 1 {
				requests = finiteMetric(float64(vector[0].Value))
			}
		}
		if err != nil {
			_, metricsError, _, _ = m.classify(prometheusSource, err)
		}
		return nil
	})
	_ = group.Wait()
	sources := []string{}
	type downstream struct {
		Service        string `json:"service"`
		ConnectionType string `json:"connection_type"`
		Traces         int    `json:"traces"`
	}
	dependencies := map[[2]string]int{}
	partial := 0
	checked, unresolved := 0, 0
	for i, trace := range sampled {
		if sampleErrors[i] != "" {
			unresolved++
			continue
		}
		checked++
		if trace.Partial {
			partial++
		}
		var roots []*spanView
		for i := range trace.Spans {
			span := &trace.Spans[i]
			if !matchesCoverageSpan(span, q) {
				continue
			}
			roots = append(roots, span)
			value := cmp.Or(span.Instrumentation, "unknown")
			if !slices.Contains(sources, value) {
				sources = append(sources, value)
			}
		}
		if endpoint := q.Get("endpoint"); endpoint != "" {
			children := traceChildren(trace)
			seen := map[*spanView]bool{}
			subtree := traceView{TraceID: trace.TraceID, Partial: trace.Partial}
			for _, root := range roots {
				seen[root] = true
			}
			for i := 0; i < len(roots) && i < rcaTraceSpanLimit; i++ {
				span := roots[i]
				subtree.Spans = append(subtree.Spans, *span)
				if span.SpanID == "" {
					continue
				}
				for _, child := range children[span.SpanID] {
					if !seen[child] {
						roots = append(roots, child)
						seen[child] = true
					}
				}
			}
			if len(roots) > rcaTraceSpanLimit && !trace.Partial {
				partial++
			}
			calls, _ := rcaTraceTopology(map[string]rcaTraceSample{trace.TraceID: {trace: rcaTraceFromView(subtree)}})
			for _, call := range calls {
				if call.Client == q.Get("service") {
					dependencies[[2]string{call.Server, call.ConnectionType}]++
				}
			}
		}
	}
	slices.Sort(sources)
	downstreams := make([]downstream, 0, len(dependencies))
	for key, count := range dependencies {
		downstreams = append(downstreams, downstream{key[0], key[1], count})
	}
	slices.SortFunc(downstreams, func(a, b downstream) int {
		return cmp.Or(cmp.Compare(b.Traces, a.Traces), cmp.Compare(a.Service, b.Service), cmp.Compare(a.ConnectionType, b.ConnectionType))
	})
	var observedRatio *float64
	capped := len(refs) >= maxTraceLimit
	if requests != nil && *requests > 0 && !capped && len(metricWarnings) == 0 {
		observedRatio = finiteMetric(float64(len(idSet)) / *requests)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"source": base.Label, "metrics_source": metricsSource, "metrics_error": metricsError, "warnings": nonNil(metricWarnings),
		"window": apmWindow(tr), "traces_found": len(idSet), "search_limit_reached": capped,
		"requests": requests, "observed_trace_to_request_ratio": observedRatio,
		"instrumentation": sources, "traces_inspected": checked, "traces_unavailable": unresolved,
		"partial_traces": partial, "downstream": downstreams[:min(30, len(downstreams))], "downstream_truncated": len(downstreams) > 30,
		"note": "Tempo 搜索去重后的调用链数与 Prometheus 入口 span 增量口径不同。采样、保留期、上报延迟和重复入口 span 均会影响比值。",
	})
}

func matchesCoverageSpan(span *spanView, q url.Values) bool {
	return span.Kind == "server" && span.Service == q.Get("service") &&
		(q.Get("endpoint") == "" || span.Name == q.Get("endpoint")) &&
		(q.Get("namespace") == "" || span.namespace == q.Get("namespace")) &&
		(q.Get("environment") == "" || span.environment == q.Get("environment")) &&
		(q.Get("instance") == "" || span.instance == q.Get("instance"))
}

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
	"picus/internal/rca"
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
	m.logAdapter(r).trace(w, r.WithContext(ctx), trace, service, id, tr, limit)
}

func (l lokiLogs) trace(w http.ResponseWriter, r *http.Request, trace traceView, service, id string, tr timeRange, limit int) {
	m := l.Module
	ctx := r.Context()
	serviceLabel := m.lokiServiceLabel(ctx)
	selector := "{" + serviceLabel + `=~".+"}`
	if service != "" {
		selector = "{" + serviceLabel + "=" + strconv.Quote(service) + "}"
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
			query := fmt.Sprintf("sum(count_over_time((%s%s | keep %s)[%dms]))", selector, overviewLevelFilter(map[string]bool{"error": true, "fatal": true}), serviceLabel, max(1, tr.end.Sub(tr.start).Milliseconds()))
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
	_, err := apmSelect(q, "coverage")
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
	refs, _, err := m.searchTraces(ctx, base, query, "", tr, maxTraceLimit)
	if m.failTrace(w, r, err) {
		return
	}
	slices.SortFunc(refs, func(a, b traceSummary) int {
		return cmp.Or(cmp.Compare(b.startNS, a.startNS), cmp.Compare(a.TraceID, b.TraceID))
	})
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
	_ = group.Wait()
	sources := []string{}
	type downstream struct {
		Service        string `json:"service"`
		ConnectionType string `json:"connection_type"`
		Traces         int    `json:"traces"`
	}
	dependencies := map[[2]string]int{}
	const pathLimit = 30
	paths := make([]coveragePath, 0, pathLimit)
	pathsIncomplete := false
	partial := 0
	checked, unresolved := 0, 0
	matched, failed, unknown := 0, 0, 0
	startMS, endMS := float64(tr.start.UnixMicro())/1000, float64(tr.end.UnixMicro())/1000
	for i, trace := range sampled {
		if sampleErrors[i] != "" {
			unresolved++
			pathsIncomplete = pathsIncomplete || q.Get("endpoint") != ""
			continue
		}
		checked++
		if trace.Partial {
			partial++
		}
		var roots []*spanView
		hasError := false
		uncertain := trace.Partial
		for i := range trace.Spans {
			span := &trace.Spans[i]
			if !matchesCoverageSpan(span, q) || span.Start < startMS || span.Start >= endMS {
				continue
			}
			roots = append(roots, span)
			status := classifyRCASpan(*span)
			hasError = hasError || status == rca.SpanFailed
			uncertain = uncertain || status == rca.SpanUnknown
			value := cmp.Or(span.Instrumentation, "unknown")
			if !slices.Contains(sources, value) {
				sources = append(sources, value)
			}
		}
		if len(roots) > 0 {
			matched++
		}
		if hasError {
			failed++
		} else if len(roots) > 0 && uncertain {
			unknown++
		}
		if endpoint := q.Get("endpoint"); endpoint != "" {
			children := traceChildren(trace)
			found, incomplete := coveragePaths(trace, children, roots, pathLimit)
			paths = append(paths, found...)
			pathsIncomplete = pathsIncomplete || incomplete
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
	slices.SortFunc(paths, compareCoveragePaths)
	if len(paths) > pathLimit {
		paths = paths[:pathLimit]
		pathsIncomplete = true
	}
	markSharedDependencies(paths)
	slices.Sort(sources)
	downstreams := make([]downstream, 0, len(dependencies))
	for key, count := range dependencies {
		downstreams = append(downstreams, downstream{key[0], key[1], count})
	}
	slices.SortFunc(downstreams, func(a, b downstream) int {
		return cmp.Or(cmp.Compare(b.Traces, a.Traces), cmp.Compare(a.Service, b.Service), cmp.Compare(a.ConnectionType, b.ConnectionType))
	})
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"source": base.Label, "window": apmWindow(tr), "traces_found": len(idSet),
		"search_limit_reached": len(refs) >= maxTraceLimit, "sampling": "unknown",
		"instrumentation": sources, "traces_inspected": checked, "traces_unavailable": unresolved,
		"matched_traces": matched, "error_traces": failed, "unknown_entry_traces": unknown,
		"paths": paths, "paths_incomplete": pathsIncomplete,
		"partial_traces": partial, "downstream": downstreams[:min(30, len(downstreams))], "downstream_truncated": len(downstreams) > 30,
	})
}

func matchesCoverageSpan(span *spanView, q url.Values) bool {
	return span.Kind == "server" && span.Service == q.Get("service") &&
		(q.Get("endpoint") == "" || span.Name == q.Get("endpoint")) &&
		(q.Get("namespace") == "" || span.namespace == q.Get("namespace")) &&
		(q.Get("environment") == "" || span.environment == q.Get("environment")) &&
		(q.Get("instance") == "" || span.instance == q.Get("instance"))
}

type coverageHop struct {
	Service       string   `json:"service"`
	Namespace     string   `json:"namespace,omitempty"`
	Environment   string   `json:"environment,omitempty"`
	Failed        bool     `json:"failed,omitempty"`
	ErrorPair     string   `json:"error_pair,omitempty"`
	SharedCallers int      `json:"shared_callers,omitempty"`
	StartOffsetMS *float64 `json:"start_offset_ms,omitempty"`
	ClockConflict bool     `json:"clock_conflict,omitempty"`
}

type coveragePath struct {
	Hops     []coverageHop `json:"hops"`
	TraceID  string        `json:"trace_id"`
	Inferred bool          `json:"inferred,omitempty"`
}

func compareCoveragePaths(a, b coveragePath) int {
	hops := slices.CompareFunc(a.Hops, b.Hops, func(a, b coverageHop) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Environment, b.Environment))
	})
	return cmp.Or(hops, cmp.Compare(a.TraceID, b.TraceID))
}

// coveragePaths follows actual parent IDs within one trace. A peer hint may
// terminate a path, but must never be used to join disconnected branches.
// The ordered roots and child groups are also used to bound the topology walk.
func coveragePaths(trace traceView, children map[string][]*spanView, roots []*spanView, limit int) ([]coveragePath, bool) {
	const hopLimit = 8
	paths := []coveragePath{}
	if len(roots) == 0 {
		return paths, true
	}

	compareSpans := func(a, b *spanView) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.SpanID, b.SpanID))
	}
	slices.SortFunc(roots, compareSpans)
	for _, childSpans := range children {
		slices.SortFunc(childSpans, compareSpans)
	}

	incomplete := trace.Partial
	byID := make(map[string]*spanView, len(trace.Spans))
	for i := range trace.Spans {
		span := &trace.Spans[i]
		if _, duplicate := byID[span.SpanID]; strings.Trim(span.SpanID, "0") == "" || duplicate {
			byID[span.SpanID] = nil
			incomplete = true
			continue
		}
		byID[span.SpanID] = span
	}
	for i := range trace.Spans {
		if parent := trace.Spans[i].ParentID; parent != "" && byID[parent] == nil {
			incomplete = true
		}
	}

	identity := func(hop coverageHop) ServiceID {
		return ServiceID{Name: hop.Service, Namespace: hop.Namespace, Environment: hop.Environment}
	}
	type pathKey [hopLimit]ServiceID
	index := map[pathKey]int{}
	prefixes := map[pathKey]bool{}
	keys := []pathKey{}
	record := func(hops []coverageHop, inferred bool) {
		if len(hops) < 2 {
			return
		}
		var key pathKey
		for i, hop := range hops {
			if i > 1 {
				prefixes[key] = true
			}
			key[i] = identity(hop)
		}
		// Keep one actual occurrence. Combining failures from separate calls
		// would make unrelated errors look like a single propagation chain.
		if i, ok := index[key]; ok {
			path := &paths[i]
			failed := func(hop coverageHop) bool { return hop.Failed }
			if path.Inferred && !inferred || path.Inferred == inferred &&
				!slices.ContainsFunc(path.Hops, failed) && slices.ContainsFunc(hops, failed) {
				*path = coveragePath{Hops: slices.Clone(hops), TraceID: trace.TraceID, Inferred: inferred}
			}
			return
		}
		index[key] = len(paths)
		keys = append(keys, key)
		paths = append(paths, coveragePath{Hops: slices.Clone(hops), TraceID: trace.TraceID, Inferred: inferred})
	}

	type frame struct {
		span            *spanView
		hops            []coverageHop
		nextChild       int
		hasInboundChild bool
	}
	work := 0
	active := map[*spanView]bool{}
	stack := []frame{}
	cut := func(parent *frame) {
		incomplete = true
		if parent != nil {
			record(parent.hops, false)
		}
	}
	enter := func(span *spanView, parent *frame) {
		work++
		if active[span] {
			incomplete = true
			return
		}
		if byID[span.SpanID] != span || span.Service == "" || span.Service == "unknown_service" {
			cut(parent)
			return
		}
		hop := coverageHop{
			Service: span.Service, Namespace: span.namespace, Environment: span.environment,
			Failed: classifyRCASpan(*span) == rca.SpanFailed,
		}
		var hops []coverageHop
		if parent != nil {
			hops = slices.Clone(parent.hops)
			if identity(hops[len(hops)-1]) == identity(hop) {
				hops[len(hops)-1].Failed = hops[len(hops)-1].Failed || hop.Failed
				active[span] = true
				stack = append(stack, frame{span: span, hops: hops})
				return
			}
			if span.Kind != "server" && span.Kind != "consumer" || len(hops) == hopLimit {
				cut(parent)
				return
			}
			// Use this occurrence's inbound span. A failed local child does
			// not tell us when the service first failed.
			entry := stack[0].span
			if !trace.Partial {
				hop.ErrorPair = coverageErrorPair(hops, hop, entry, span)
			}
			if span.Start > 0 && entry.Start > 0 {
				offset := span.Start - entry.Start
				if entry.ClockSkewMs != 0 || span.ClockSkewMs != 0 || offset < 0 || span.Start < parent.span.Start {
					hop.ClockConflict = true
				} else {
					hop.StartOffsetMS = &offset
				}
			}
		}
		active[span] = true
		stack = append(stack, frame{span: span, hops: append(hops, hop)})
	}

walk:
	for _, root := range roots {
		if work == rcaTraceSpanLimit {
			incomplete = true
			break
		}
		enter(root, nil)
		for len(stack) != 0 {
			current := &stack[len(stack)-1]
			span := current.span
			childSpans := children[span.SpanID]
			if current.nextChild < len(childSpans) {
				if work == rcaTraceSpanLimit {
					cut(current)
					break walk
				}
				child := childSpans[current.nextChild]
				current.nextChild++
				current.hasInboundChild = current.hasInboundChild || child.Kind == "server" || child.Kind == "consumer"
				enter(child, current)
				continue
			}

			if (span.Kind == "client" || span.Kind == "producer") && !current.hasInboundChild {
				attrs := span.Attributes
				peer := cmp.Or(attrs["peer.service"], attrs["db.name"], attrs["db.namespace"],
					attrs["messaging.destination.name"], attrs["server.address"])
				if peer == "" || peer == span.Service || len(current.hops) == hopLimit {
					cut(current)
				} else {
					record(append(current.hops, coverageHop{Service: peer}), true)
				}
			} else if len(childSpans) == 0 {
				record(current.hops, false)
			}
			delete(active, span)
			stack = stack[:len(stack)-1]
		}
	}

	kept := paths[:0]
	for i, path := range paths {
		if prefixes[keys[i]] {
			continue
		}
		kept = append(kept, path)
	}
	slices.SortFunc(kept, compareCoveragePaths)
	return kept[:min(limit, len(kept))], incomplete || len(kept) > limit
}

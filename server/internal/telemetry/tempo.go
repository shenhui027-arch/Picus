package telemetry

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

const (
	defaultTraceLimit  = 20
	maxTraceLimit      = 100
	clockSkewTolerance = time.Second
)

var traceIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{16,32}$`)

func unixSeconds(tr timeRange) (string, string) {
	end := tr.end.Unix()
	if tr.end.Nanosecond() > 0 {
		end++
	}
	return strconv.FormatInt(tr.start.Unix(), 10), strconv.FormatInt(end, 10)
}

func (m *Module) traceServices(w http.ResponseWriter, r *http.Request, _ auth.User) {
	tr, err := m.parseRange(r)
	var base config.Component
	if err == nil {
		base, err = m.baseURL(tempoSource)
	}
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	start, end := unixSeconds(tr)
	var resp struct {
		TagValues []struct {
			Value string `json:"value"`
		} `json:"tagValues"`
	}
	err = m.getJSON(ctx, base, "/api/v2/search/tag/resource.service.name/values", url.Values{"start": {start}, "end": {end}}, &resp)
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	names := make([]string, 0, len(resp.TagValues))
	seen := map[string]bool{}
	for _, tag := range resp.TagValues {
		if tag.Value != "" && !seen[tag.Value] {
			seen[tag.Value] = true
			names = append(names, tag.Value)
		}
	}
	sort.Strings(names)
	httpapi.WriteJSON(w, http.StatusOK, list(names))
}

var traceQLEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)

type traceResourceFilter struct {
	attribute, value string
}

// buildTraceQL assembles the query from the search filters; "ok" is not a TraceQL condition
// (see traceSearch) and adds nothing here.
func buildTraceQL(service, status string, minDurationMs int, filters ...traceResourceFilter) string {
	var conditions []string
	if service != "" {
		conditions = append(conditions, `resource.service.name = "`+traceQLEscaper.Replace(service)+`"`)
	}
	if status == "error" {
		conditions = append(conditions, "status = error")
	}
	if minDurationMs > 0 {
		conditions = append(conditions, fmt.Sprintf("duration > %dms", minDurationMs))
	}
	for _, filter := range filters {
		conditions = append(conditions, `resource.`+filter.attribute+` = "`+traceQLEscaper.Replace(filter.value)+`"`)
	}
	if len(conditions) == 0 {
		return "{}"
	}
	return "{ " + strings.Join(conditions, " && ") + " }"
}

type traceSummary struct {
	TraceID     string   `json:"trace_id"`
	RootService string   `json:"root_service"`
	RootName    string   `json:"root_name"`
	Start       int64    `json:"start"`
	DurationMs  float64  `json:"duration_ms"`
	SpanCount   int      `json:"span_count"`
	ErrorCount  int      `json:"error_count"`
	Services    []string `json:"services"`
	startNS     int64
}

func (m *Module) traceSearch(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	tr, err := m.parseRange(r)
	var limit int
	var minDuration time.Duration
	if err == nil {
		limit, err = parseLimit(r, defaultTraceLimit, maxTraceLimit)
	}
	status := q.Get("status")
	if err == nil && status != "" && status != "error" && status != "ok" {
		err = badRequest("telemetry.invalid_status", "status 只能是 error 或 ok")
	}
	if err == nil && q.Get("min_duration_ms") != "" {
		minDuration, err = parseTraceDuration(q.Get("min_duration_ms"))
		if err != nil {
			err = badRequest("telemetry.invalid_min_duration", "min_duration_ms 需要是非负数")
		}
	}
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	query, err := traceSearchQuery(q, status, minDuration)
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	cursor, err := readPageCursor[traceCursor](r, &tr, tempoSource, query, status)
	if err == nil && q.Get("cursor") != "" {
		end := cursor.Position.EndSec
		if end < tr.start.Unix() || end > tr.end.Unix() {
			err = invalidCursor()
		} else {
			tr.end = time.Unix(end+1, 0)
		}
	}
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	base, err := m.baseURL(tempoSource)
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	items, position, truncated, err := m.searchTracePage(ctx, base, query, status, tr, limit, cursor.Position)
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	next := ""
	if position != nil {
		cursor.Position = *position
		next = encodeCursor(cursor)
	}
	body := list(items)
	body["truncated"] = truncated
	body["source"] = base.Label
	body["query"] = query
	body["next_cursor"] = next
	httpapi.WriteJSON(w, http.StatusOK, body)
}

const (
	firstSearchSlice     = 60 * time.Second
	maxTracePageRequests = 40
	// Tempo reports this as rootServiceName until the root span has been received.
	rootSpanPending = "<root span not yet received>"
)

// searchSlices cuts the range into consecutive, non-overlapping slices from newest to oldest:
// 60s, 120s, 240s, ... The last slice is cut off at the range start.
func searchSlices(tr timeRange) []timeRange {
	var out []timeRange
	hi := tr.end
	for size := firstSearchSlice; ; size *= 2 {
		lo := hi.Add(-size)
		if !lo.After(tr.start) {
			lo = tr.start
		}
		out = append(out, timeRange{start: lo, end: hi})
		if lo.Equal(tr.start) {
			return out
		}
		hi = lo
	}
}

func (m *Module) searchTracePage(ctx context.Context, base config.Component, query, status string, tr timeRange, limit int, cursor traceCursor) ([]traceSummary, *traceCursor, bool, error) {
	tr.start = tr.start.Truncate(time.Second)
	if tr.end.Nanosecond() != 0 {
		tr.end = tr.end.Truncate(time.Second).Add(time.Second)
	}
	windows := searchSlices(tr)
	items := make([]traceSummary, 0, limit+1)
	seen := make(map[string]bool, len(cursor.Seen))
	for _, id := range cursor.Seen {
		seen[id] = true
	}
	truncated := false
	for requests := 0; requests < maxTracePageRequests && len(windows) > 0 && len(items) <= limit; requests++ {
		window := windows[0]
		windows = windows[1:]
		width := window.end.Unix() - window.start.Unix()
		fetchLimit := limit + 1
		if width == 1 {
			// Use the same sample size when revisiting a dense second, even if the page size changes.
			fetchLimit = maxTraceLimit + 1
		}
		found, full, err := m.searchTraces(ctx, base, query, status, window, fetchLimit)
		if err != nil {
			return nil, nil, false, err
		}
		if full && width > 1 {
			// A full Tempo window may have returned arbitrary matches. Resolve the newer half first.
			mid := time.Unix(window.start.Unix()+width/2, 0)
			windows = append([]timeRange{{mid, window.end}, {window.start, mid}}, windows...)
			continue
		}
		truncated = truncated || full
		slices.SortStableFunc(found, func(a, b traceSummary) int { return cmp.Compare(b.startNS, a.startNS) })
		startNS, endNS := window.start.UnixNano(), window.end.UnixNano()
		for _, item := range found {
			// Tempo may return traces that overlap the window. Assign each trace to its start window.
			if item.startNS < startNS || item.startNS >= endNS || seen[item.TraceID] {
				continue
			}
			seen[item.TraceID] = true
			items = append(items, item)
			if len(items) > limit {
				break
			}
		}
	}
	if len(items) > limit {
		items = items[:limit]
		end := items[len(items)-1].startNS / int64(time.Second)
		next := traceCursor{EndSec: end}
		if end == cursor.EndSec {
			next.Seen = cursor.Seen
		}
		for _, item := range items {
			if item.startNS/int64(time.Second) == end {
				next.Seen = append(next.Seen, item.TraceID)
			}
		}
		return items, &next, truncated, nil
	}
	if len(windows) > 0 {
		// Resume at the newest unresolved second, even if the confirmed windows yielded no items.
		return items, &traceCursor{EndSec: windows[0].end.Unix() - 1}, true, nil
	}
	return items, nil, truncated, nil
}

// searchTraces runs one Tempo search over tr and returns the summaries that pass the status filter.
// full says Tempo returned as many traces as were asked for, so tr may hold more.
func (m *Module) searchTraces(ctx context.Context, base config.Component, query, status string, tr timeRange, limit int) (items []traceSummary, full bool, err error) {
	start, end := unixSeconds(tr)
	var resp struct {
		Traces []struct {
			TraceID           string  `json:"traceID"`
			RootServiceName   string  `json:"rootServiceName"`
			RootTraceName     string  `json:"rootTraceName"`
			StartTimeUnixNano flexStr `json:"startTimeUnixNano"`
			DurationMs        float64 `json:"durationMs"`
			ServiceStats      map[string]struct {
				SpanCount  int `json:"spanCount"`
				ErrorCount int `json:"errorCount"`
			} `json:"serviceStats"`
		} `json:"traces"`
	}
	err = m.getJSON(ctx, base, "/api/search", url.Values{
		"q": {query}, "start": {start}, "end": {end}, "limit": {strconv.Itoa(limit)},
	}, &resp)
	if err != nil {
		return nil, false, err
	}
	items = make([]traceSummary, 0, len(resp.Traces))
	for _, t := range resp.Traces {
		item := traceSummary{
			// Tempo drops leading zeros from the trace ID.
			TraceID:     strings.ToLower(strings.Repeat("0", max(0, 32-len(t.TraceID))) + t.TraceID),
			RootService: t.RootServiceName, RootName: t.RootTraceName,
			DurationMs: t.DurationMs, Services: []string{},
		}
		if item.RootService == rootSpanPending {
			item.RootService, item.RootName = "", ""
		}
		if ns, err := strconv.ParseInt(string(t.StartTimeUnixNano), 10, 64); err == nil {
			item.Start = ns / 1e6
			item.startNS = ns
		}
		for name, stats := range t.ServiceStats {
			item.Services = append(item.Services, name)
			item.SpanCount += stats.SpanCount
			item.ErrorCount += stats.ErrorCount
		}
		sort.Strings(item.Services)
		// TraceQL cannot say "no span failed", so the ok filter is applied here.
		if status == "ok" && item.ErrorCount > 0 {
			continue
		}
		items = append(items, item)
	}
	return items, len(resp.Traces) >= limit, nil
}

// flexStr reads a JSON string or number as its text; OTLP JSON uses both for 64-bit integers and enums.
type flexStr string

func (f *flexStr) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*f = flexStr(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*f = flexStr(n.String())
	return nil
}

type otlpValue struct {
	StringValue *string  `json:"stringValue"`
	IntValue    *flexStr `json:"intValue"`
	DoubleValue *float64 `json:"doubleValue"`
	BoolValue   *bool    `json:"boolValue"`
	BytesValue  *string  `json:"bytesValue"`
	ArrayValue  *struct {
		Values []otlpValue `json:"values"`
	} `json:"arrayValue"`
	KvlistValue *struct {
		Values []otlpAttr `json:"values"`
	} `json:"kvlistValue"`
}

type otlpAttr struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

func (v otlpValue) text() string {
	switch {
	case v.StringValue != nil:
		return *v.StringValue
	case v.IntValue != nil:
		return string(*v.IntValue)
	case v.DoubleValue != nil:
		return strconv.FormatFloat(*v.DoubleValue, 'g', -1, 64)
	case v.BoolValue != nil:
		return strconv.FormatBool(*v.BoolValue)
	case v.BytesValue != nil:
		return *v.BytesValue
	case v.ArrayValue != nil:
		parts := make([]string, len(v.ArrayValue.Values))
		for i, item := range v.ArrayValue.Values {
			parts[i] = item.text()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case v.KvlistValue != nil:
		parts := make([]string, len(v.KvlistValue.Values))
		for i, item := range v.KvlistValue.Values {
			parts[i] = item.Key + "=" + item.Value.text()
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return ""
}

type otlpSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId"`
	Name              string     `json:"name"`
	Kind              flexStr    `json:"kind"`
	StartTimeUnixNano flexStr    `json:"startTimeUnixNano"`
	EndTimeUnixNano   flexStr    `json:"endTimeUnixNano"`
	Attributes        []otlpAttr `json:"attributes"`
	Status            struct {
		Code    flexStr `json:"code"`
		Message string  `json:"message"`
	} `json:"status"`
	scopeName string
}

type otlpScopeSpans = struct {
	Spans []otlpSpan `json:"spans"`
}

type otlpResourceSpans struct {
	Resource struct {
		Attributes []otlpAttr `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

func (s *otlpResourceSpans) UnmarshalJSON(data []byte) error {
	type resourceSpans otlpResourceSpans
	raw := struct {
		*resourceSpans
		ScopeSpans []struct {
			otlpScopeSpans
			Scope struct {
				Name string `json:"name"`
			} `json:"scope"`
		} `json:"scopeSpans"`
	}{resourceSpans: (*resourceSpans)(s)}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	s.ScopeSpans = make([]otlpScopeSpans, 0, len(raw.ScopeSpans))
	for _, scoped := range raw.ScopeSpans {
		for i := range scoped.Spans {
			scoped.Spans[i].scopeName = scoped.Scope.Name
		}
		s.ScopeSpans = append(s.ScopeSpans, scoped.otlpScopeSpans)
	}
	return nil
}

// otlpTrace accepts both shapes Tempo has used: {"trace": {"resourceSpans"}} and {"batches"}.
type otlpTrace struct {
	Trace struct {
		ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
	} `json:"trace"`
	Batches []otlpResourceSpans `json:"batches"`
	Status  flexStr             `json:"status"` // "PARTIAL" when Tempo could only assemble part of the trace
}

type spanView struct {
	SpanID                           string            `json:"span_id"`
	ParentID                         string            `json:"parent_id"`
	Service                          string            `json:"service"`
	Name                             string            `json:"name"`
	Kind                             string            `json:"kind"`
	Start                            float64           `json:"start"`
	DurationMs                       float64           `json:"duration_ms"`
	ClockSkewMs                      float64           `json:"clock_skew_ms,omitempty"`
	Status                           string            `json:"status"`
	StatusMessage                    string            `json:"status_message"`
	Attributes                       map[string]string `json:"attributes"`
	Instrumentation                  string            `json:"instrumentation,omitempty"`
	namespace, environment, instance string
}

type traceView struct {
	TraceID         string     `json:"trace_id"`
	Start           float64    `json:"start"`
	DurationMs      float64    `json:"duration_ms"`
	SpanCount       int        `json:"span_count"`
	ServiceCount    int        `json:"service_count"`
	ErrorCount      int        `json:"error_count"`
	SkewedSpans     int        `json:"skewed_spans,omitempty"`
	Partial         bool       `json:"partial"`
	Environment     string     `json:"environment"`
	Spans           []spanView `json:"spans"`
	Instrumentation []string   `json:"instrumentation"`
}

var errTraceNotFound = errors.New("trace not found")

func (m *Module) traceByID(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id := r.PathValue("id")
	var base config.Component
	var err error
	if !traceIDPattern.MatchString(id) {
		err = badRequest("telemetry.invalid_trace_id", "Trace ID 格式不对")
	} else {
		base, err = m.baseURL(tempoSource)
	}
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	view, err := m.loadTraceView(ctx, base, id)
	if m.failTrace(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		Source string `json:"source"`
		traceView
	}{Source: base.Label, traceView: view})
}

func (m *Module) loadTraceView(ctx context.Context, base config.Component, id string) (traceView, error) {
	var raw otlpTrace
	err := m.getJSON(ctx, base, "/api/v2/traces/"+strings.ToLower(id), nil, &raw)
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusNotFound {
		err = errTraceNotFound
	}
	var view traceView
	if err == nil {
		view = buildTraceView(strings.ToLower(id), raw)
		if view.SpanCount == 0 {
			err = errTraceNotFound
		}
	}
	return view, err
}

func (m *Module) failTrace(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, errTraceNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "telemetry.trace_not_found", "找不到这条调用链，可能已超过保留时间")
	} else if err != nil {
		m.fail(w, r, tempoSource, err)
	}
	return err != nil
}

func buildTraceView(requestedID string, raw otlpTrace) traceView {
	batches := raw.Trace.ResourceSpans
	if len(batches) == 0 {
		batches = raw.Batches
	}
	view := traceView{TraceID: requestedID, Spans: []spanView{}, Instrumentation: []string{}, Partial: strings.EqualFold(string(raw.Status), "PARTIAL")}
	services := map[string]bool{}
	var starts []int64 // nanoseconds, parallel to view.Spans; integers keep 1 ns apart spans in order
	var ends []int64
	var traceStart, traceEnd int64
	var rootEnv, firstEnv string
	for _, batch := range batches {
		service, env, envName, namespace, instance, sdk, library := "unknown_service", "", "", "", "", "", ""
		for _, attr := range batch.Resource.Attributes {
			switch attr.Key {
			case "service.name":
				if attr.Value.text() != "" {
					service = attr.Value.text()
				}
			case "deployment.environment":
				env = attr.Value.text()
			case "deployment.environment.name":
				envName = attr.Value.text()
			case "service.namespace":
				namespace = attr.Value.text()
			case "service.instance.id":
				instance = attr.Value.text()
			case "telemetry.sdk.name":
				sdk = attr.Value.text()
			case "otel.library.name", "otel.scope.name":
				library = attr.Value.text()
			}
		}
		env = cmp.Or(env, envName)
		if firstEnv == "" {
			firstEnv = env
		}
		for _, scope := range batch.ScopeSpans {
			for _, span := range scope.Spans {
				start, _ := strconv.ParseInt(string(span.StartTimeUnixNano), 10, 64)
				end, _ := strconv.ParseInt(string(span.EndTimeUnixNano), 10, 64)
				duration := max(end-start, 0)
				end = start + duration
				if len(view.Spans) == 0 || start < traceStart {
					traceStart = start
				}
				traceEnd = max(traceEnd, end)
				attrs := make(map[string]string, len(span.Attributes))
				for _, attr := range span.Attributes {
					attrs[attr.Key] = attr.Value.text()
				}
				item := spanView{
					SpanID:          normalizeID(span.SpanID, 8),
					ParentID:        normalizeID(span.ParentSpanID, 8),
					Service:         service,
					Name:            span.Name,
					Kind:            spanKind(string(span.Kind)),
					Start:           nsToMs(start),
					DurationMs:      nsToMs(duration),
					Status:          spanStatus(string(span.Status.Code)),
					StatusMessage:   span.Status.Message,
					Attributes:      attrs,
					Instrumentation: instrumentation(span.scopeName, sdk, library, attrs["otel.library.name"], attrs["otel.scope.name"]),
					namespace:       namespace, environment: env, instance: instance,
				}
				if item.Instrumentation != "" && !slices.Contains(view.Instrumentation, item.Instrumentation) {
					view.Instrumentation = append(view.Instrumentation, item.Instrumentation)
				}
				if strings.Trim(item.ParentID, "0") == "" {
					item.ParentID = ""
					if rootEnv == "" {
						rootEnv = env
					}
				}
				if id := normalizeID(span.TraceID, 16); id != "" && view.SpanCount == 0 {
					view.TraceID = id
				}
				if item.Status == "error" {
					view.ErrorCount++
				}
				services[service] = true
				view.Spans = append(view.Spans, item)
				starts = append(starts, start)
				ends = append(ends, end)
				view.SpanCount++
			}
		}
	}
	// A minority of skewed spans is set aside when computing the displayed trace bounds.
	clockSkews := traceClockSkews(view.Spans, starts, ends, clockSkewTolerance)
	skewedSpans := 0
	for _, skew := range clockSkews {
		if skew != 0 {
			skewedSpans++
		}
	}
	if skewedSpans > 0 && skewedSpans < len(view.Spans)-skewedSpans {
		view.SkewedSpans = skewedSpans
		traceStart, traceEnd = math.MaxInt64, math.MinInt64
		for i, skew := range clockSkews {
			if skew != 0 {
				view.Spans[i].ClockSkewMs = nsToMs(-int64(skew))
				continue
			}
			traceStart = min(traceStart, starts[i])
			traceEnd = max(traceEnd, ends[i])
		}
	}
	sort.Stable(&spansByStart{view.Spans, starts})
	view.ServiceCount = len(services)
	view.Start = nsToMs(traceStart)
	view.DurationMs = nsToMs(traceEnd - traceStart)
	// The root's resource decides; without one (partial traces) fall back to the first resource that has the attribute.
	view.Environment = cmp.Or(rootEnv, firstEnv)
	slices.Sort(view.Instrumentation)
	return view
}

// clockSkew estimates how far a child span's clock runs ahead of its parent's. Callers use it
// for spans in different processes. A child starting after the parent ends is treated as async.
// A child that fits is centered if either boundary exceeds the tolerance. A longer child
// can outlive a timed-out parent, so only an early start triggers alignment of the starts.
func clockSkew(parentStart time.Time, parentDur time.Duration, childStart time.Time, childDur time.Duration, tolerance time.Duration) time.Duration {
	parentEnd := parentStart.Add(parentDur)
	if childStart.After(parentEnd) {
		return 0
	}
	delta := childStart.Sub(parentStart)
	if delta >= -tolerance && (childDur > parentDur || childStart.Add(childDur).Sub(parentEnd) <= tolerance) {
		return 0
	}
	return delta - max(0, parentDur-childDur)/2
}

// traceClockSkews visits parents first so each child can be placed on the corrected timeline.
func traceClockSkews(spans []spanView, starts, ends []int64, synchronousTolerance time.Duration) []time.Duration {
	byID := make(map[string]int, len(spans))
	for i, span := range spans {
		byID[span.SpanID] = i
	}
	children := make([][]int, len(spans))
	order := make([]int, 0, len(spans))
	for i, span := range spans {
		if parent, ok := byID[span.ParentID]; ok && span.ParentID != "" {
			children[parent] = append(children[parent], i)
		} else {
			order = append(order, i)
		}
	}
	clockSkews := make([]time.Duration, len(spans))
	for next := 0; next < len(order); next++ {
		parent := order[next]
		parentSpan := spans[parent]
		parentStart := time.Unix(0, starts[parent]).Add(-clockSkews[parent])
		parentDur := time.Duration(ends[parent] - starts[parent])
		for _, child := range children[parent] {
			childSpan := spans[child]
			if parentSpan.Service == childSpan.Service && parentSpan.instance == childSpan.instance {
				clockSkews[child] = clockSkews[parent]
				continue
			}
			if parentSpan.Kind == "producer" || childSpan.Kind == "consumer" {
				continue
			}
			tolerance := clockSkewTolerance
			if parentSpan.Kind == "client" && childSpan.Kind == "server" {
				tolerance = synchronousTolerance
			}
			childStart := time.Unix(0, starts[child])
			clockSkews[child] = clockSkew(parentStart, parentDur, childStart, time.Duration(ends[child]-starts[child]), tolerance)
		}
		order = append(order, children[parent]...)
	}
	return clockSkews
}

type spansByStart struct {
	spans []spanView
	ns    []int64
}

func (s *spansByStart) Len() int           { return len(s.spans) }
func (s *spansByStart) Less(i, j int) bool { return s.ns[i] < s.ns[j] }
func (s *spansByStart) Swap(i, j int) {
	s.spans[i], s.spans[j] = s.spans[j], s.spans[i]
	s.ns[i], s.ns[j] = s.ns[j], s.ns[i]
}

// normalizeID returns lower-case hex for an ID of byteLen bytes given as hex or base64 (OTLP JSON
// from protobuf-based encoders uses base64); anything else is passed through lower-cased.
func normalizeID(id string, byteLen int) string {
	if id == "" {
		return ""
	}
	if len(id) == 2*byteLen {
		return strings.ToLower(id)
	}
	if decoded, err := base64.StdEncoding.DecodeString(id); err == nil && len(decoded) == byteLen {
		return hex.EncodeToString(decoded)
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(id); err == nil && len(decoded) == byteLen {
		return hex.EncodeToString(decoded)
	}
	return strings.ToLower(id)
}

// spanKind accepts "SPAN_KIND_SERVER" or the enum number.
func spanKind(raw string) string {
	switch strings.ToLower(strings.TrimPrefix(raw, "SPAN_KIND_")) {
	case "1", "internal":
		return "internal"
	case "2", "server":
		return "server"
	case "3", "client":
		return "client"
	case "4", "producer":
		return "producer"
	case "5", "consumer":
		return "consumer"
	}
	return "unspecified"
}

// spanStatus accepts "STATUS_CODE_ERROR" or the enum number.
func spanStatus(raw string) string {
	switch strings.ToLower(strings.TrimPrefix(raw, "STATUS_CODE_")) {
	case "1", "ok":
		return "ok"
	case "2", "error":
		return "error"
	}
	return "unset"
}

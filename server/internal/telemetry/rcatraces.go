package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/rca"
)

const (
	// Keep failed evidence first while leaving room for latency attribution and controls.
	rcaFailedTraceLimit = 30
	rcaSlowTraceLimit   = 15
	rcaNormalTraceLimit = 15
	// Bound both decoded span work and physical upstream reads for a viewer request.
	rcaTraceSpanLimit = 2_000
	rcaTraceByteLimit = 8 << 20
	rcaTraceTimeout   = 25 * time.Second
	rcaTraceSearchCap = 24
	rcaTraceFetchCap  = rcaFailedTraceLimit + rcaSlowTraceLimit + rcaNormalTraceLimit
	// Allow sub-millisecond boundary error when attributing a synchronous call's wait.
	rcaClockSkewTolerance = time.Millisecond
	// Equal-width slices avoid Tempo's first-match search concentrating samples at one end.
	rcaTraceSliceCount = 6
	// A small distributed pilot estimates a high quantile without fetching whole traces.
	rcaTracePilotPerSlice = 30
	// The pre-fault pilot P90 defines slow traces against prior behavior, not the fault's own tail.
	rcaTraceSlowQuantile = 0.90
	// HTTP 5xx indicate a server failure; other valid HTTP statuses complete the call.
	rcaHTTPStatusEnd = 600
)

// RCATracesResponse is a bounded trace summary with explicit sampling gaps.
type RCATracesResponse struct {
	Failed       int             `json:"failed"`
	Slow         int             `json:"slow"`
	Normal       int             `json:"normal"`        // pre-fault controls, including failed requests
	FaultKnown   int             `json:"fault_known"`   // distinct fault-window requests with a known root outcome
	FaultUnknown int             `json:"fault_unknown"` // unclassified requests and failed reads, never inferred from search gaps
	Errors       []rca.ErrorStat `json:"errors"`
	Sides        []rca.ErrorStat `json:"sides"`
	Slows        []rca.SlowStat  `json:"slows"`
	Calls        []RCATraceCall  `json:"calls"`
	Services     []string        `json:"services"`
	FaultObjects []string        `json:"fault_objects"`
	FaultSamples int             `json:"fault_samples"`
	Baseline     RCAWindow       `json:"baseline"`
	Sampling     RCASampling     `json:"sampling"`
	Incomplete   []string        `json:"incomplete"`
	Missing      []string        `json:"missing"`

	Ambiguous       []RCAScopeConflict `json:"ambiguous,omitempty"`
	Scoped          *RCAScope          `json:"scoped,omitempty"`
	RequestedScope  *RCAScope          `json:"requested_scope,omitempty"`
	ScopeUnverified bool               `json:"scope_unverified,omitempty"`
	ScopeExcluded   bool               `json:"scope_excluded,omitempty"`
}

// RCATraceCall is an observed dependency, including peers without their own spans.
type RCATraceCall struct {
	Client         string `json:"client"`
	Server         string `json:"server"`
	ConnectionType string `json:"connection_type,omitempty"`
}

// RCASampling reports the selection policy and the physical work spent on it.
type RCASampling struct {
	Rule            string         `json:"rule"`
	SlowRule        string         `json:"slow_rule"`
	SlowThresholdMS *float64       `json:"slow_threshold_ms"`
	Slices          int            `json:"slices"`
	Searches        int            `json:"searches"`
	Fetched         int            `json:"fetched"`
	BytesRead       int64          `json:"bytes_read"`
	Limits          RCATraceLimits `json:"limits"`
}

// RCATraceLimits are fixed per-request ceilings, not caller-controlled settings.
type RCATraceLimits struct {
	Failed                int   `json:"failed"`
	Slow                  int   `json:"slow"`
	Normal                int   `json:"normal"`
	SpansPerTrace         int   `json:"spans_per_trace"`
	Searches              int   `json:"searches"`
	Fetches               int   `json:"fetches"`
	Slices                int   `json:"slices"`
	SearchResultsPerSlice int   `json:"search_results_per_slice"`
	Bytes                 int64 `json:"bytes"`
	TimeoutSeconds        int   `json:"timeout_seconds"`
}

var errRCATraceBudget = errors.New("RCA trace budget exhausted")

type rcaTempoBudget struct {
	read              int64
	searches, fetched int
}

// Accounting wraps the transport below sourceTransport, so even an error body that
// sourceTransport scrubs consumes the original physical byte budget.
type rcaTempoTransport struct {
	next   http.RoundTripper
	budget *rcaTempoBudget
}

func (t rcaTempoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.budget.read >= rcaTraceByteLimit {
		return nil, errRCATraceBudget
	}
	resp, err := t.next.RoundTrip(req)
	if err == nil {
		resp.Body = &rcaTempoBody{ReadCloser: resp.Body, budget: t.budget}
	}
	return resp, err
}

type rcaTempoBody struct {
	io.ReadCloser
	budget *rcaTempoBudget
}

func (b *rcaTempoBody) Read(p []byte) (int, error) {
	remaining := int64(rcaTraceByteLimit) - b.budget.read
	if remaining <= 0 {
		return 0, errRCATraceBudget
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.budget.read += int64(n)
	return n, err
}

func (b *rcaTempoBudget) getJSON(ctx context.Context, m *Module, base config.Component, path string, params url.Values, out any) error {
	if b.read >= rcaTraceByteLimit {
		return errRCATraceBudget
	}
	target := base.URL + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	client := m.httpClient(base, rcaTempoTransport{defaultTransport, b})
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		if b.read >= rcaTraceByteLimit {
			return errRCATraceBudget
		}
		return &statusError{resp.StatusCode, string(body)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, m.maxBody+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > m.maxBody {
		return errResponseTooLarge
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &badResponseError{err}
	}
	return nil
}

func (b *rcaTempoBudget) stopped(ctx context.Context) bool {
	return ctx.Err() != nil || b.read >= rcaTraceByteLimit
}

func rcaTraceNote(notes *[]string, text string) {
	if !slices.Contains(*notes, text) {
		*notes = append(*notes, text)
	}
}

func (body *RCATracesResponse) failure(ctx context.Context, m *Module, group string, err error) {
	switch {
	case ctx.Err() != nil:
		rcaTraceNote(&body.Incomplete, "调用链采样达到总超时或请求已取消，未完成的分组未被当作正常")
	case errors.Is(err, errRCATraceBudget):
		rcaTraceNote(&body.Incomplete, "调用链查询、读取次数或总读取量达到预算上限，仅汇总已读取的样本")
	default:
		_, _, message, _ := m.classify(tempoSource, err)
		rcaTraceNote(&body.Missing, group+"："+message)
		rcaTraceNote(&body.Incomplete, group+"有查询或读取失败，汇总仅来自成功读取的调用链")
	}
}

// scopeAttribute is the first attribute whose values in the range include value; "" when none does.
// failed tells that some lookup could not be answered, so the store might still have it.
func (b *rcaTempoBudget) scopeAttribute(ctx context.Context, m *Module, base config.Component, tr timeRange, attributes []string, value string) (attr string, failed bool) {
	start, end := unixSeconds(tr)
	params := url.Values{"start": {start}, "end": {end}}
	for _, attr := range attributes {
		var resp struct {
			TagValues []struct {
				Value string `json:"value"`
			} `json:"tagValues"`
		}
		if err := b.getJSON(ctx, m, base, "/api/v2/search/tag/resource."+attr+"/values", params, &resp); err != nil {
			failed = true
			continue
		}
		for _, tag := range resp.TagValues {
			if tag.Value == value {
				return attr, false
			}
		}
	}
	return "", failed
}

func (b *rcaTempoBudget) search(ctx context.Context, m *Module, base config.Component, query string, tr timeRange, limit int) ([]rca.TraceRef, bool, error) {
	if b.searches >= rcaTraceSearchCap {
		return nil, false, errRCATraceBudget
	}
	b.searches++
	start, end := unixSeconds(tr)
	var resp struct {
		Traces []struct {
			TraceID           string  `json:"traceID"`
			StartTimeUnixNano flexStr `json:"startTimeUnixNano"`
			DurationMS        float64 `json:"durationMs"`
			ServiceStats      map[string]struct {
				ErrorCount int `json:"errorCount"`
			} `json:"serviceStats"`
		} `json:"traces"`
	}
	err := b.getJSON(ctx, m, base, "/api/search", url.Values{
		"q": {query}, "start": {start}, "end": {end}, "limit": {strconv.Itoa(limit)},
	}, &resp)
	if err != nil {
		return nil, false, err
	}
	refs := make([]rca.TraceRef, 0, min(limit, len(resp.Traces)))
	for _, item := range resp.Traces[:min(limit, len(resp.Traces))] {
		ns, _ := strconv.ParseInt(string(item.StartTimeUnixNano), 10, 64)
		ref := rca.TraceRef{
			ID:    normalizeID(strings.Repeat("0", max(0, 32-len(item.TraceID)))+item.TraceID, 16),
			Start: time.Unix(0, ns), Duration: time.Duration(item.DurationMS * float64(time.Millisecond)),
		}
		for _, stats := range item.ServiceStats {
			ref.Errors += stats.ErrorCount
		}
		refs = append(refs, ref)
	}
	return refs, len(resp.Traces) >= limit, nil
}

// distributedRefs gives every time slice a turn before taking a second item from a slice.
// OrderTraces then determines which of the selected items deserves the next read.
func distributedRefs(slices [][]rca.TraceRef, limit int, alertAt time.Time, keep func(rca.TraceRef) bool) ([]rca.TraceRef, bool) {
	for i := range slices {
		slices[i] = rca.OrderTraces(slices[i], alertAt)
	}
	selected := make([]rca.TraceRef, 0, limit)
	seen := map[string]bool{}
	more := false
	for row := 0; ; row++ {
		found := false
		for _, refs := range slices {
			if row >= len(refs) {
				continue
			}
			found = true
			ref := refs[row]
			if seen[ref.ID] || !keep(ref) {
				continue
			}
			seen[ref.ID] = true
			if len(selected) == limit {
				more = true
				continue
			}
			selected = append(selected, ref)
		}
		if !found {
			return rca.OrderTraces(selected, alertAt), more
		}
	}
}

func rcaTraceFromView(view traceView) rca.Trace {
	spans := view.Spans[:min(len(view.Spans), rcaTraceSpanLimit)]
	trace := rca.Trace{ID: view.TraceID, Partial: view.Partial, Spans: make([]rca.Span, 0, len(spans))}
	starts, ends := make([]int64, len(spans)), make([]int64, len(spans))
	for i, span := range spans {
		peer := span.Attributes["peer.service"]
		if peer == "" {
			peer = span.Attributes["db.name"]
		}
		if peer == "" {
			peer = span.Attributes["db.namespace"]
		}
		if peer == "" {
			peer = span.Attributes["messaging.destination.name"]
		}
		if peer == "" {
			peer = span.Attributes["server.address"]
		}
		dbSystem := span.Attributes["db.system"]
		if dbSystem == "" {
			dbSystem = span.Attributes["db.system.name"]
		}
		starts[i] = int64(span.Start * float64(time.Millisecond))
		duration := time.Duration(span.DurationMs * float64(time.Millisecond))
		ends[i] = starts[i] + int64(duration)
		trace.Spans = append(trace.Spans, rca.Span{
			ID: span.SpanID, Parent: span.ParentID, Service: span.Service, Instance: span.instance, Name: span.Name, Kind: span.Kind,
			Duration: duration,
			Status:   classifyRCASpan(span),
			Message:  span.StatusMessage, Peer: peer, DBSystem: dbSystem,
			MessagingSystem: span.Attributes["messaging.system"],
		})
	}
	for i, skew := range traceClockSkews(spans, starts, ends, rcaClockSkewTolerance) {
		trace.Spans[i].Start = time.Unix(0, starts[i]).Add(-skew)
		trace.Spans[i].ClockSkew = skew
	}
	if len(view.Spans) > rcaTraceSpanLimit {
		trace.Partial = true
	}
	ids := make(map[string]bool, len(trace.Spans))
	for _, span := range trace.Spans {
		ids[span.ID] = true
	}
	for _, span := range trace.Spans {
		if span.Parent != "" && !ids[span.Parent] {
			trace.Partial = true
			break
		}
	}
	return trace
}

type rcaTraceSample struct {
	trace rca.Trace
	class rca.SpanStatus
}

func rcaTraceTopology(samples map[string]rcaTraceSample) ([]RCATraceCall, []string) {
	calls := make(map[[2]string]RCATraceCall)
	services := make(map[string]bool)
	add := func(client, server, connectionType string) {
		if client == "" || server == "" || client == server {
			return
		}
		key := [2]string{client, server}
		if previous, ok := calls[key]; ok && previous.ConnectionType != "" {
			return
		}
		calls[key] = RCATraceCall{Client: client, Server: server, ConnectionType: connectionType}
	}
	for _, sample := range samples {
		parents := make(map[string]rca.Span, len(sample.trace.Spans))
		for _, span := range sample.trace.Spans {
			parents[span.ID] = span
			if span.Service != "" {
				services[span.Service] = true
			}
		}
		for _, span := range sample.trace.Spans {
			if strings.EqualFold(span.Kind, "client") || strings.EqualFold(span.Kind, "producer") {
				connectionType := ""
				if span.DBSystem != "" {
					connectionType = "database"
				} else if span.MessagingSystem != "" {
					connectionType = "messaging_system"
				}
				add(span.Service, span.Peer, connectionType)
			}
			if strings.EqualFold(span.Kind, "server") || strings.EqualFold(span.Kind, "consumer") {
				if parent, ok := parents[span.Parent]; span.Parent != "" && ok {
					add(parent.Service, span.Service, "")
				}
			}
		}
	}
	result := make([]RCATraceCall, 0, len(calls))
	for _, call := range calls {
		result = append(result, call)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Client != result[j].Client {
			return result[i].Client < result[j].Client
		}
		return result[i].Server < result[j].Server
	})
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return result, names
}

func rcaTraceHTTPStatus(span spanView) int {
	status, _ := strconv.Atoi(span.Attributes["http.response.status_code"])
	if status == 0 {
		status, _ = strconv.Atoi(span.Attributes["http.status_code"])
	}
	return status
}

func classifyRCASpan(span spanView) rca.SpanStatus {
	httpStatus := rcaTraceHTTPStatus(span)
	grpcCode := span.Attributes["rpc.grpc.status_code"]
	grpcStatus, grpcErr := strconv.Atoi(grpcCode)
	if span.Status == "error" || httpStatus >= http.StatusInternalServerError && httpStatus < rcaHTTPStatusEnd {
		return rca.SpanFailed
	}
	if grpcErr == nil && grpcStatus >= 0 && grpcStatus <= int(codes.Unauthenticated) {
		// Use the OpenTelemetry server-side error convention for protocol fallback.
		switch codes.Code(grpcStatus) {
		case codes.Unknown, codes.DeadlineExceeded, codes.Unimplemented, codes.Internal, codes.Unavailable, codes.DataLoss:
			return rca.SpanFailed
		default:
			return rca.SpanSucceeded
		}
	}
	if span.Status == "ok" || httpStatus >= http.StatusContinue && httpStatus < http.StatusInternalServerError || grpcCode == "OK" {
		return rca.SpanSucceeded
	}
	return rca.SpanUnknown
}

// Child errors can be background failures in an otherwise successful request. A partial
// trace can prove a visible root failed, but cannot prove that the request succeeded.
func classifyRCATrace(view traceView) rca.SpanStatus {
	var root *spanView
	ids := make(map[string]bool, len(view.Spans))
	for i := range view.Spans {
		span := &view.Spans[i]
		ids[span.SpanID] = true
		if span.ParentID != "" {
			continue
		}
		if root != nil || span.Kind != "server" && span.Kind != "consumer" {
			return rca.SpanUnknown
		}
		root = span
	}
	if root == nil {
		return rca.SpanUnknown
	}
	status := classifyRCASpan(*root)
	if status == rca.SpanFailed {
		return status
	}
	if view.Partial || len(view.Spans) > rcaTraceSpanLimit {
		return rca.SpanUnknown
	}
	for _, span := range view.Spans {
		if span.ParentID != "" && !ids[span.ParentID] {
			return rca.SpanUnknown
		}
	}
	return status
}

func rcaTraceScopes(raw otlpTrace, scope *ServiceScope, into map[string][]RCAScope) {
	batches := raw.Trace.ResourceSpans
	if len(batches) == 0 {
		batches = raw.Batches
	}
	for _, batch := range batches {
		attrs := make(map[string]string, len(batch.Resource.Attributes))
		for _, attr := range batch.Resource.Attributes {
			if value := attr.Value.text(); value != "" {
				attrs[attr.Key] = value
			}
		}
		service := attrs["service.name"]
		if service == "" {
			service = "unknown_service" // same identity as buildTraceView, including its environment
		}
		first := func(keys []string) string {
			for _, key := range keys {
				if value := attrs[key]; value != "" {
					return value
				}
			}
			return ""
		}
		observed := RCAScope{Namespace: first(scope.Namespace.Attributes), Environment: first(scope.Environment.Attributes)}
		into[service] = append(into[service], observed)
	}
}

// A TraceQL match only proves that some span matched. Do not split a mixed trace:
// deleting the conflicting server would leave its client peer and wait time behind.
func (f rcaScopeFilter) acceptsTrace(scopes map[string][]RCAScope) (accept, unverified bool) {
	if f.want == (RCAScope{}) {
		return true, false
	}
	if f.alert != "" && len(scopes[f.alert]) == 0 {
		return false, false
	}
	for name, observed := range scopes {
		for _, scope := range observed {
			if !f.matches(name, scope) {
				return false, false
			}
			if f.want.Environment != "" && scope.Environment == "" ||
				name == f.alert && f.want.Namespace != "" && scope.Namespace == "" {
				unverified = true
			}
		}
	}
	return true, unverified || len(scopes) == 0
}

func (m *Module) rcaTraces(w http.ResponseWriter, r *http.Request, _ auth.User) {
	requestModule := *m
	requestModule.timeout = rcaTraceTimeout
	m = &requestModule
	fault, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, tempoSource, err)
		return
	}
	alertAt := fault.start.Add(rca.DefaultAlertLead)
	if raw := r.URL.Query().Get("alert_at"); raw != "" {
		alertAt, err = parseUnix(raw, "alert_at")
		if err != nil {
			m.fail(w, r, tempoSource, err)
			return
		}
	}
	if alertAt.Before(fault.start) {
		alertAt = fault.start
	}
	if alertAt.After(fault.end) {
		alertAt = fault.end
	}
	options := rca.DefaultOnsetOptions()
	baselineEnd := fault.start.Add(-options.Backtrack - options.Sustain)
	if raw := r.URL.Query().Get("baseline_end"); raw != "" {
		requestedEnd, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			m.fail(w, r, tempoSource, badRequest("telemetry.range_invalid", "baseline_end 必须是 RFC3339 时间"))
			return
		}
		if requestedEnd.Before(baselineEnd) {
			baselineEnd = requestedEnd
		}
	}
	baseline := timeRange{start: baselineEnd.Add(-fault.end.Sub(fault.start)), end: baselineEnd}
	body := RCATracesResponse{
		Errors: []rca.ErrorStat{}, Sides: []rca.ErrorStat{}, Slows: []rca.SlowStat{},
		Calls: []RCATraceCall{}, Services: []string{}, FaultObjects: []string{}, Baseline: RCAWindow{baseline.start, baseline.end},
		Incomplete: []string{}, Missing: []string{},
		Sampling: RCASampling{
			Rule:     "故障窗与等长基线窗各等宽分成 6 片。基线结束于故障窗前的指标回溯与持续判定间隔之前，并按最早异常起点继续前移。故障出错搜索每片最多 5 条，故障全量补漏、基线及慢链搜索每片最多 30 条，各片轮流取样。错误搜索与全量补漏合并后在 30 条读取配额内排序读取。fault_known 为故障窗内根请求结果可判定的去重条数，fault_unknown 为读取失败或结果未知的条数。normal 只统计故障前基线，包括成功和出错请求。",
			SlowRule: "故障前等长基线窗分片搜索样本耗时的 P90；根 error、HTTP 5xx 或 gRPC 状态码 2/4/12/13/14/15 为失败；其余有效协议状态码或根 status=ok 视为已完成；故障窗内已完成请求耗时严格超过基线阈值为慢调用链；基线没有耗时样本时慢阈值未知；根缺失或状态证据不足为未知",
			Slices:   rcaTraceSliceCount,
			Limits: RCATraceLimits{
				Failed: rcaFailedTraceLimit, Slow: rcaSlowTraceLimit, Normal: rcaNormalTraceLimit,
				SpansPerTrace: rcaTraceSpanLimit, Searches: rcaTraceSearchCap, Fetches: rcaTraceFetchCap,
				Slices: rcaTraceSliceCount, SearchResultsPerSlice: rcaTracePilotPerSlice,
				Bytes: rcaTraceByteLimit, TimeoutSeconds: int(rcaTraceTimeout.Seconds()),
			},
		},
	}
	params := r.URL.Query()
	service := params.Get("service")
	filter := rcaScopeFilter{alert: service, want: rcaRequestedScope(params)}
	if filter.want != (RCAScope{}) {
		body.RequestedScope = &filter.want
		body.ScopeUnverified = true
	}
	base, err := m.baseURL(tempoSource)
	if err != nil {
		_, _, message, _ := m.classify(tempoSource, err)
		body.Missing = append(body.Missing, "调用链信号缺失："+message)
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), rcaTraceTimeout)
	defer cancel()
	budget := &rcaTempoBudget{}
	scope := *activeServiceScope()
	var filters []traceResourceFilter
	confirm := func(value string, scopeDimension *ScopeDimension, dimension string) {
		if value == "" {
			return
		}
		attr, failed := budget.scopeAttribute(ctx, m, base, timeRange{start: baseline.start, end: fault.end}, scopeDimension.Attributes, value)
		if attr == "" {
			if failed {
				rcaTraceNote(&body.Incomplete, "调用链：没能确认"+dimension+"查询属性，已逐条核对资源属性")
			}
			return
		}
		filters = append(filters, traceResourceFilter{attribute: attr, value: value})
		// Compare observed scopes using the attribute selected for the search.
		if attr != scopeDimension.Attributes[0] {
			scopeDimension.Attributes = append([]string{attr}, scopeDimension.Attributes...)
		}
	}
	confirm(filter.want.Namespace, &scope.Namespace, "命名空间")
	confirm(filter.want.Environment, &scope.Environment, "环境")
	searchGroup := func(group, query string, window timeRange, perSlice int) [][]rca.TraceRef {
		groups := make([][]rca.TraceRef, rcaTraceSliceCount)
		for i := range groups {
			if budget.stopped(ctx) {
				body.failure(ctx, m, group, errRCATraceBudget)
				break
			}
			slice := overviewSlice(window, i, rcaTraceSliceCount)
			refs, full, err := budget.search(ctx, m, base, query, slice, perSlice)
			if err != nil {
				body.failure(ctx, m, group, err)
				continue
			}
			groups[i] = refs
			if full {
				rcaTraceNote(&body.Incomplete, group+"的部分时间分片达到搜索上限，仅汇总分散取样的结果")
			}
		}
		return groups
	}
	read := map[string]bool{}
	samples := map[string]rcaTraceSample{}
	scopes := map[string][]RCAScope{}
	faultReads := map[string]rca.SpanStatus{}
	unverified := false
	var failed []rca.Trace
	fetchGroup := func(group string, refs []rca.TraceRef, want rca.SpanStatus) []rca.Trace {
		traces := make([]rca.Trace, 0, len(refs))
		for _, ref := range refs {
			sample, cached := samples[ref.ID]
			if !cached {
				if read[ref.ID] {
					continue
				}
				if budget.stopped(ctx) || budget.fetched >= rcaTraceFetchCap {
					body.failure(ctx, m, group, errRCATraceBudget)
					break
				}
				read[ref.ID] = true
				budget.fetched++
				if want != rca.SpanUnknown {
					faultReads[ref.ID] = rca.SpanUnknown
				}
				var raw otlpTrace
				if err := budget.getJSON(ctx, m, base, "/api/v2/traces/"+ref.ID, nil, &raw); err != nil {
					body.failure(ctx, m, group, err)
					continue
				}
				observed := map[string][]RCAScope{}
				rcaTraceScopes(raw, &scope, observed)
				accept, missingScope := filter.acceptsTrace(observed)
				if !accept {
					delete(faultReads, ref.ID)
					body.ScopeExcluded = true
					rcaTraceNote(&body.Incomplete, "部分调用链不含目标服务或资源作用域冲突，已排除整条调用链")
					continue
				}
				view := buildTraceView(ref.ID, raw)
				if len(view.Spans) == 0 {
					rcaTraceNote(&body.Incomplete, group+"中部分调用链没有可读取的 span")
					continue
				}
				sample = rcaTraceSample{trace: rcaTraceFromView(view), class: classifyRCATrace(view)}
				if want != rca.SpanUnknown && sample.class != rca.SpanUnknown && !slices.ContainsFunc(sample.trace.Spans, func(span rca.Span) bool {
					return span.Parent == "" && span.Start.Before(fault.end) && (!span.Start.Before(fault.start) || span.Start.Add(span.Duration).After(fault.start))
				}) {
					delete(faultReads, ref.ID)
					rcaTraceNote(&body.Incomplete, "部分根请求不在故障窗内，未计入抽样")
					continue
				}
				for name, values := range observed {
					scopes[name] = append(scopes[name], values...)
				}
				unverified = unverified || missingScope
				samples[ref.ID] = sample
				if len(view.Spans) > rcaTraceSpanLimit {
					rcaTraceNote(&body.Incomplete, "部分调用链超过 2000 个 span，仅保留前 2000 个并标为不完整")
				}
				if sample.trace.Partial {
					rcaTraceNote(&body.Incomplete, "部分调用链不完整，终止错误和自耗时仅根据可见 span 汇总，未作为基线对照")
				}
			}
			// Controls include failed roots; incomplete or unclassified roots cannot prove absence.
			if want == rca.SpanUnknown {
				within := true
				for _, span := range sample.trace.Spans {
					if span.Start.Before(baseline.start) || !span.Start.Before(baseline.end) || span.Start.Add(span.Duration).After(baseline.end) {
						within = false
						break
					}
				}
				if !within {
					rcaTraceNote(&body.Incomplete, "部分基线调用链的实际 span 跨出基线窗，未作对照")
				}
				if within && !sample.trace.Partial && sample.class != rca.SpanUnknown {
					traces = append(traces, sample.trace)
				}
				continue
			}
			faultReads[ref.ID] = sample.class
			if sample.class == rca.SpanUnknown {
				rcaTraceNote(&body.Missing, "部分调用链的根请求缺失、不完整或没有明确结果；unset 且缺少 HTTP 成功状态的请求无法作正常对照")
				rcaTraceNote(&body.Incomplete, group+"的部分请求结果未知，未按正常请求计入")
				continue
			}
			// The slow search can uncover a failed root outside the first 30 reads.
			if want == rca.SpanSucceeded && sample.class == rca.SpanFailed && len(failed) < rcaFailedTraceLimit {
				failed = append(failed, sample.trace)
			}
			if sample.class != want {
				continue
			}
			traces = append(traces, sample.trace)
		}
		return traces
	}
	failedSlices := searchGroup("出错调用链", buildTraceQL(service, "error", 0, filters...), fault, (rcaFailedTraceLimit+rcaTraceSliceCount-1)/rcaTraceSliceCount)
	// HTTP 5xx roots can fail with status=unset and therefore escape the error-status search.
	faultPilot := searchGroup("故障窗全量补漏", buildTraceQL(service, "", 0, filters...), fault, rcaTracePilotPerSlice)
	for i := range failedSlices {
		failedSlices[i] = append(failedSlices[i], faultPilot[i]...)
	}
	failedRefs, more := distributedRefs(failedSlices, rcaFailedTraceLimit, alertAt, func(rca.TraceRef) bool { return true })
	if more {
		rcaTraceNote(&body.Incomplete, "故障窗出错及补漏样本超过 30 条，仅在前 30 条分散样本中识别失败请求")
	}
	failed = fetchGroup("出错调用链", failedRefs, rca.SpanFailed)
	pilot := searchGroup("故障前基线样本", buildTraceQL(service, "", 0, filters...), baseline, rcaTracePilotPerSlice)
	for i, refs := range pilot {
		pilot[i] = pilot[i][:0]
		for _, ref := range refs {
			// Both ends must fit in the baseline; overlap-only search results can be contaminated.
			if !ref.Start.Before(baseline.start) && ref.Start.Before(baseline.end) && ref.Duration > 0 && !ref.Start.Add(ref.Duration).After(baseline.end) {
				pilot[i] = append(pilot[i], ref)
			}
		}
	}
	normalRefs, more := distributedRefs(pilot, rcaNormalTraceLimit, baseline.end, func(rca.TraceRef) bool { return true })
	if more {
		rcaTraceNote(&body.Incomplete, "故障前基线对照超过 15 条，仅保留分散取样的前 15 条")
	}
	// Search metadata has no resource attributes. For a scoped request establish
	// the threshold only from controls that passed the same checks as fault traces.
	var normal []rca.Trace
	var controls map[string]bool
	if body.RequestedScope != nil {
		normal = fetchGroup("故障前基线对照", normalRefs, rca.SpanUnknown)
		controls = make(map[string]bool, len(normal))
		for _, trace := range normal {
			controls[trace.ID] = true
		}
		body.Sampling.SlowRule = "先核对基线资源属性，排除冲突后仅用完整对照估计阈值。" + body.Sampling.SlowRule
	}
	var durations []float64
	seen := map[string]bool{}
	for _, refs := range pilot {
		for _, ref := range refs {
			if !seen[ref.ID] && ref.Duration > 0 && (controls == nil || controls[ref.ID]) {
				durations = append(durations, float64(ref.Duration)/float64(time.Millisecond))
				seen[ref.ID] = true
			}
		}
	}
	var slow []rca.Trace
	if len(durations) > 0 {
		sort.Float64s(durations)
		threshold := durations[max(0, int(math.Ceil(float64(len(durations))*rcaTraceSlowQuantile))-1)]
		body.Sampling.SlowThresholdMS = &threshold
		slowSlices := searchGroup("慢调用链", buildTraceQL(service, "", int(math.Floor(threshold)), filters...), fault, rcaTracePilotPerSlice)
		for i := range slowSlices {
			slowSlices[i] = append(slowSlices[i], failedSlices[i]...)
		}
		slowRefs, more := distributedRefs(slowSlices, rcaSlowTraceLimit, alertAt, func(ref rca.TraceRef) bool {
			sample, cached := samples[ref.ID]
			_, inFault := faultReads[ref.ID]
			return (!cached || inFault && sample.class == rca.SpanSucceeded) && float64(ref.Duration)/float64(time.Millisecond) > threshold
		})
		if more {
			rcaTraceNote(&body.Incomplete, "慢调用链超过 15 条，仅保留分散取样的前 15 条")
		}
		slow = fetchGroup("慢调用链", slowRefs, rca.SpanSucceeded)
	}
	if body.RequestedScope == nil {
		normal = fetchGroup("故障前基线对照", normalRefs, rca.SpanUnknown)
	}
	for _, class := range faultReads {
		if class == rca.SpanUnknown {
			body.FaultUnknown++
		} else {
			body.FaultKnown++
		}
	}
	summary := rca.SummarizeTraces(failed, slow, normal, alertAt)
	body.Calls, body.Services = rcaTraceTopology(samples)
	faultSamples := make(map[string]rcaTraceSample, len(failed)+len(slow))
	for _, traces := range [][]rca.Trace{failed, slow} {
		for _, trace := range traces {
			if _, seen := faultSamples[trace.ID]; seen {
				continue
			}
			faultSamples[trace.ID] = rcaTraceSample{trace: trace}
			if !trace.Partial {
				body.FaultSamples++
			}
		}
	}
	faultCalls, faultServices := rcaTraceTopology(faultSamples)
	faultObjects := make(map[string]bool, len(faultServices)+len(faultCalls))
	for _, name := range faultServices {
		faultObjects[name] = true
	}
	for _, call := range faultCalls {
		faultObjects[call.Client] = true
		faultObjects[call.Server] = true
		faultObjects[rca.EdgeName(call.Client, call.Server)] = true
	}
	body.FaultObjects = rcaNames(faultObjects)
	body.Failed, body.Slow, body.Normal = summary.Failed, summary.Slow, summary.Normal
	if summary.Errors != nil {
		body.Errors = summary.Errors
	}
	if summary.Sides != nil {
		body.Sides = summary.Sides
	}
	if summary.Slows != nil {
		body.Slows = summary.Slows
	}
	body.Sampling.Searches, body.Sampling.Fetched, body.Sampling.BytesRead = budget.searches, budget.fetched, budget.read
	if body.FaultKnown == 0 {
		rcaTraceNote(&body.Missing, "故障窗没有可判定的根请求，调用链信号未知")
	}
	if len(normal) == 0 {
		rcaTraceNote(&body.Missing, "故障前基线窗没有可读取的完整调用链，终止错误占比和自耗时对照未知")
	}
	if ctx.Err() != nil {
		body.failure(ctx, m, "调用链", ctx.Err())
	}
	if body.RequestedScope != nil {
		body.Scoped = filter.observe(scopes)
		body.ScopeUnverified = unverified || body.Scoped == nil || *body.Scoped != filter.want
		if body.ScopeUnverified {
			rcaTraceNote(&body.Incomplete, "调用链未能确认请求的作用域，缺少资源属性的样本仅供参考")
		}
	}
	body.Ambiguous = rcaScopeConflicts(scopes)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

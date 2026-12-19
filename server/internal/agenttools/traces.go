package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultTraceLimit  = 20
	maxSpansShown      = 60 // spans listed for one trace
	maxErrorAttributes = 12
	maxAttributeRunes  = 200
)

const tracesSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "service": {"type": "string", "description": "只看这个服务（resource.service.name）的调用链。"},
    "endpoint": {"type": "string", "description": "入口 SERVER span 的名称（端点榜中的 span_name）。"},
    "root_name": {"type": "string", "description": "根 span 的名称。"},
    "instance": {"type": "string", "description": "service.instance.id 实例 ID。"},
    "namespace": {"type": "string", "description": "service.namespace。"},
    "environment": {"type": "string", "description": "部署环境。"},
    "status": {"type": "string", "enum": ["error", "ok"], "description": "error 只要含出错 span 的调用链；ok 只要没有出错的。不填则都要。"},
    "min_duration_ms": {"type": "integer", "minimum": 0, "description": "耗时下限（毫秒，不含边界）。"},
    "max_duration_ms": {"type": "integer", "minimum": 0, "description": "耗时上限（毫秒，含边界）。"},
    "duration_scope": {"type": "string", "enum": ["span", "trace"], "description": "默认按命中 span 的耗时，trace 按全链路耗时。"},
    "tags": {"type": "array", "maxItems": 10, "items": {"type": "string"}, "description": "精确匹配标签，例如 resource.k8s.namespace.name=shop、span.http.status_code:int=500。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "往前看多少分钟，默认 60。与 start 二选一。"},
    "start": {"type": "string", "description": "开始时间，RFC3339，例如 2026-11-13T02:00:00+08:00。"},
    "end": {"type": "string", "description": "结束时间，RFC3339，默认现在。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "最多返回多少条，默认 20，上限 100。"}
  }
}`

func (t *toolset) queryTraces() agent.Tool {
	return tool("query_traces", "调用链", []string{"链路检索", "分布式追踪", "Tempo", "TraceQL", "span"},
		brief("按服务、端点、实例、状态、耗时区间及标签搜索调用链，返回 trace_id 列表。"),
		"在 Tempo 中搜索调用链，默认查询最近 60 分钟，新的在前。每条给出 trace_id、根服务与操作、开始时间、耗时、span 数、出错 span 数和涉及的服务。"+
			"可按服务及端点、根 span、实例、命中 span 的状态和持续时间、整条调用链持续时间、资源或 span 标签筛选。拿到 trace_id 后用 get_trace 看详情，或用 query_apm 比较同端点的两条链路。"+
			"没有结果不等于出错：可能是这段时间没有符合条件的请求，也可能服务没有上报调用链。",
		tracesSchema, t.runTraceSearch)
}

type traceSearchArgs struct {
	timeArgs
	Service       string   `json:"service"`
	Endpoint      string   `json:"endpoint"`
	RootName      string   `json:"root_name"`
	Instance      string   `json:"instance"`
	Namespace     string   `json:"namespace"`
	Environment   string   `json:"environment"`
	Status        string   `json:"status"`
	MinDurationMS *int     `json:"min_duration_ms"`
	MaxDurationMS *int     `json:"max_duration_ms"`
	DurationScope string   `json:"duration_scope"`
	Tags          []string `json:"tags"`
	Limit         *int     `json:"limit"`
}

func (t *toolset) runTraceSearch(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a traceSearchArgs
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	limit := defaultTraceLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	win, err := t.resolveWindow(a.timeArgs, defaultLookbackM)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	win.values(q)
	service := strings.TrimSpace(a.Service)
	if service != "" {
		q.Set("service", service)
	}
	if a.Status != "" {
		q.Set("status", a.Status)
	}
	if a.MinDurationMS != nil {
		q.Set("min_duration_ms", strconv.Itoa(*a.MinDurationMS))
	}
	if a.MaxDurationMS != nil {
		q.Set("max_duration_ms", strconv.Itoa(*a.MaxDurationMS))
	}
	for key, value := range map[string]string{"endpoint": a.Endpoint, "root_name": a.RootName, "instance": a.Instance,
		"namespace": a.Namespace, "environment": a.Environment, "duration_scope": a.DurationScope} {
		if value != "" {
			q.Set(key, value)
		}
	}
	for _, tag := range a.Tags {
		q.Add("tag", tag)
	}
	var resp struct {
		Source string `json:"source"`
		Items  []struct {
			TraceID     string   `json:"trace_id"`
			RootService string   `json:"root_service"`
			RootName    string   `json:"root_name"`
			Start       int64    `json:"start"`
			DurationMs  float64  `json:"duration_ms"`
			SpanCount   int      `json:"span_count"`
			ErrorCount  int      `json:"error_count"`
			Services    []string `json:"services"`
		} `json:"items"`
		Query string `json:"query"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/traces/search", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	type trace struct {
		TraceID     string   `json:"trace_id"`
		RootService string   `json:"root_service,omitempty"`
		RootName    string   `json:"root_operation,omitempty"`
		Start       string   `json:"start"`
		DurationMs  any      `json:"duration_ms"`
		SpanCount   int      `json:"span_count"`
		ErrorSpans  int      `json:"error_spans"`
		HasError    bool     `json:"has_error"`
		Services    []string `json:"services,omitempty"`
	}
	out := struct {
		Source    string    `json:"source"`
		Window    windowOut `json:"window"`
		TraceQL   string    `json:"traceql,omitempty"`
		Limit     int       `json:"limit"`
		Returned  int       `json:"returned"`
		Traces    []trace   `json:"traces"`
		Note      string    `json:"note,omitempty"`
		ErrorOnes int       `json:"traces_with_error"`
	}{Source: resp.Source, Window: win.out(), TraceQL: resp.Query, Limit: limit, Returned: len(resp.Items), Traces: []trace{}}
	var targets []agent.Target
	for _, item := range resp.Items {
		targets = appendTarget(targets, map[string]string{"service_name": item.RootService})
		for _, name := range item.Services {
			targets = appendTarget(targets, map[string]string{"service_name": name})
		}
		if item.ErrorCount > 0 {
			out.ErrorOnes++
		}
		out.Traces = append(out.Traces, trace{
			TraceID: item.TraceID, RootService: item.RootService, RootName: item.RootName,
			Start: t.formatMillis(float64(item.Start)), DurationMs: number(item.DurationMs),
			SpanCount: item.SpanCount, ErrorSpans: item.ErrorCount, HasError: item.ErrorCount > 0, Services: item.Services,
		})
	}
	subject := "全部服务的调用链"
	if service != "" {
		subject = "服务 " + service + " 的调用链"
	}
	var filters []string
	if a.Status != "" {
		filters = append(filters, "status="+a.Status)
	}
	if a.MinDurationMS != nil {
		filters = append(filters, fmt.Sprintf("耗时超过 %d ms", *a.MinDurationMS))
	}
	if a.MaxDurationMS != nil {
		filters = append(filters, fmt.Sprintf("耗时至多 %d ms", *a.MaxDurationMS))
	}
	if a.Endpoint != "" {
		filters = append(filters, "端点="+a.Endpoint)
	}
	if len(filters) > 0 {
		subject += "（" + strings.Join(filters, "，") + "）"
	}
	if len(resp.Items) == 0 {
		out.Note = "这段时间内没有符合条件的调用链。可能是这段时间没有这样的请求，或服务没有上报调用链；这里无法区分。"
		if t.verdicts.Off {
			return win.withSpan(result(out, summaryNoTraces))
		}
		return win.withSpan(concluded(out, summaryNoTraces, noDataConclusion("query_traces", subject, t.span(win), cmp.Or(singleLine(resp.Source), "Tempo"),
			"没有符合条件的调用链", "可能是这段时间没有这样的请求，或服务没有上报调用链。")))
	}
	summary := fmt.Sprintf("%d 条调用链", len(resp.Items))
	if out.ErrorOnes > 0 {
		summary += fmt.Sprintf("，其中 %d 条含错误", out.ErrorOnes)
	}
	finish := win.withTargets(targets)
	// Traces asked for by duration or as the ok ones are the answer itself, not a sample to judge; nor
	// are the newest traces up to the limit, which say nothing of the others.
	if t.verdicts.Off || out.ErrorOnes > t.verdicts.TraceErrors || a.MinDurationMS != nil || a.MaxDurationMS != nil ||
		a.Endpoint != "" || a.Instance != "" || a.RootName != "" || a.Namespace != "" || a.Environment != "" || len(a.Tags) != 0 ||
		a.Status == "ok" || len(resp.Items) >= limit {
		return finish(result(out, summary))
	}
	lo, hi := resp.Items[0].DurationMs, resp.Items[0].DurationMs
	for _, item := range resp.Items {
		lo, hi = min(lo, item.DurationMs), max(hi, item.DurationMs)
	}
	found := fmt.Sprintf("这段时间符合条件的全部 %d 条调用链都没有出错的 span，耗时 %s ms（只看了是否出错，没有和平时的耗时对比）", len(resp.Items), rangeText(lo, hi))
	if out.ErrorOnes > 0 {
		found = fmt.Sprintf("这段时间符合条件的全部 %d 条调用链里含错误的只有 %d 条，未超过阈值 %d 条，耗时 %s ms（没有和平时的耗时对比）", len(resp.Items), out.ErrorOnes, t.verdicts.TraceErrors, rangeText(lo, hi))
	}
	return finish(concluded(out, summary, normalConclusion("query_traces", subject, t.span(win), cmp.Or(singleLine(resp.Source), "Tempo"), found)))
}

const traceSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "trace_id": {"type": "string", "description": "调用链 ID，16 到 32 位十六进制，来自 query_traces 或日志。"}
  },
  "required": ["trace_id"]
}`

func (t *toolset) getTrace() agent.Tool {
	return tool("get_trace", "调用链", []string{"单条链路", "耗时分解", "trace ID", "span"},
		brief("已有 trace_id、要看这次请求错在哪一跳或慢在哪时用：返回这条调用链的 span 明细。", agent.RoleInvestigation),
		"取一条调用链的 span，按开始时间排序。每个 span 给出服务、操作、相对调用链开始的偏移、耗时、状态、span_id 与 parent_id（可还原父子关系）；出错的 span 另带状态信息和少量属性。"+
			"span 超过 60 个时，先保留出错的，再保留时间异常的，最后按耗时从长到短补足，并写明省略了多少个（父子链可能因此断开）。"+
			"何时用：已经有 trace_id，想知道一次请求慢在哪个服务、错在哪一跳。参数：trace_id 必填。"+
			"找不到时（超过保留时间或 ID 写错）会返回原因。",
		traceSchema, t.runGetTrace)
}

func (t *toolset) runGetTrace(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		TraceID string `json:"trace_id"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	id := strings.TrimSpace(a.TraceID)
	if id == "" {
		return agent.ToolResult{}, userError("trace_id 不能为空")
	}
	var resp struct {
		Source       string  `json:"source"`
		TraceID      string  `json:"trace_id"`
		Start        float64 `json:"start"`
		DurationMs   float64 `json:"duration_ms"`
		SpanCount    int     `json:"span_count"`
		ServiceCount int     `json:"service_count"`
		ErrorCount   int     `json:"error_count"`
		SkewedSpans  int     `json:"skewed_spans"`
		Partial      bool    `json:"partial"`
		Environment  string  `json:"environment"`
		Spans        []struct {
			SpanID        string            `json:"span_id"`
			ParentID      string            `json:"parent_id"`
			Service       string            `json:"service"`
			Name          string            `json:"name"`
			Kind          string            `json:"kind"`
			Start         float64           `json:"start"`
			DurationMs    float64           `json:"duration_ms"`
			ClockSkewMs   float64           `json:"clock_skew_ms"`
			Status        string            `json:"status"`
			StatusMessage string            `json:"status_message"`
			Attributes    map[string]string `json:"attributes"`
		} `json:"spans"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/traces/"+url.PathEscape(strings.ToLower(id)), nil, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	// Keep failed spans first, then skewed spans, then the slowest of the rest. List them in time order.
	keep := make([]bool, len(resp.Spans))
	kept := 0
	for i, s := range resp.Spans {
		if s.Status == "error" && kept < maxSpansShown {
			keep[i] = true
			kept++
		}
	}
	var skewNote string
	if resp.SkewedSpans > 0 {
		services := map[string]bool{}
		var maxSkewMs float64
		for i, s := range resp.Spans {
			if s.ClockSkewMs == 0 {
				continue
			}
			services[s.Service] = true
			maxSkewMs = max(maxSkewMs, math.Abs(s.ClockSkewMs))
			if !keep[i] && kept < maxSpansShown {
				keep[i] = true
				kept++
			}
		}
		skew := time.Duration(maxSkewMs * float64(time.Millisecond)).Round(time.Second).String()
		skewNote = fmt.Sprintf("有 %d 个 span（服务 %s）与父 span 相差约 %s，疑似该服务的时钟或时间戳有误；整条的开始时间和耗时不含它们，它们的 offset_ms 按记录的时间算。", resp.SkewedSpans, strings.Join(sortedKeys(services), "、"), skew)
	}
	if kept < maxSpansShown {
		order := make([]int, 0, len(resp.Spans))
		for i := range resp.Spans {
			if !keep[i] {
				order = append(order, i)
			}
		}
		sort.SliceStable(order, func(x, y int) bool { return resp.Spans[order[x]].DurationMs > resp.Spans[order[y]].DurationMs })
		for _, i := range order {
			if kept >= maxSpansShown {
				break
			}
			keep[i] = true
			kept++
		}
	}

	type span struct {
		SpanID        string            `json:"span_id"`
		ParentID      string            `json:"parent_id,omitempty"`
		Service       string            `json:"service"`
		Operation     string            `json:"operation"`
		Kind          string            `json:"kind,omitempty"`
		OffsetMs      any               `json:"offset_ms"`
		DurationMs    any               `json:"duration_ms"`
		ClockSkewMs   any               `json:"clock_skew_ms,omitempty"`
		Status        string            `json:"status"`
		StatusMessage string            `json:"status_message,omitempty"`
		Attributes    map[string]string `json:"attributes,omitempty"`
	}
	out := struct {
		Source       string `json:"source"`
		TraceID      string `json:"trace_id"`
		Start        string `json:"start"`
		DurationMs   any    `json:"duration_ms"`
		Environment  string `json:"environment,omitempty"`
		SpanCount    int    `json:"span_count"`
		ServiceCount int    `json:"service_count"`
		ErrorSpans   int    `json:"error_spans"`
		Partial      bool   `json:"partial,omitempty"`
		SpansShown   int    `json:"spans_shown"`
		OmittedSpans int    `json:"omitted_spans,omitempty"`
		Spans        []span `json:"spans"`
		Note         string `json:"note,omitempty"`
	}{
		Source: resp.Source, TraceID: resp.TraceID, Start: t.formatMillis(resp.Start), DurationMs: millis(resp.DurationMs), Environment: resp.Environment,
		SpanCount: resp.SpanCount, ServiceCount: resp.ServiceCount, ErrorSpans: resp.ErrorCount, Partial: resp.Partial, Spans: []span{},
	}
	for i, s := range resp.Spans {
		if !keep[i] {
			continue
		}
		view := span{
			SpanID: s.SpanID, ParentID: s.ParentID, Service: s.Service, Operation: s.Name, Kind: s.Kind,
			OffsetMs: millis(s.Start - resp.Start), DurationMs: millis(s.DurationMs), Status: s.Status,
		}
		if s.ClockSkewMs != 0 {
			view.ClockSkewMs = millis(s.ClockSkewMs)
		}
		if s.Status == "error" {
			view.StatusMessage = clip(singleLine(s.StatusMessage), maxAttributeRunes)
			view.Attributes = errorAttributes(s.Attributes)
		}
		out.Spans = append(out.Spans, view)
	}
	out.SpansShown = len(out.Spans)
	out.OmittedSpans = len(resp.Spans) - out.SpansShown
	if resp.Partial {
		out.Note = "Tempo 只能拼出这条调用链的一部分，span 可能不全。"
	}
	summary := fmt.Sprintf("调用链共 %d 个 span、%d 个服务，耗时 %s ms，%d 个 span 出错", resp.SpanCount, resp.ServiceCount, number(resp.DurationMs), resp.ErrorCount)
	if resp.SkewedSpans > 0 {
		out.Note = strings.TrimSpace(out.Note + " " + skewNote)
		summary += fmt.Sprintf("，%d 个 span 时间异常", resp.SkewedSpans)
	}
	return result(out, summary)
}

// errorAttributes keeps the first few attributes of a failed span, by name, so the output is stable.
func errorAttributes(attrs map[string]string) map[string]string {
	if len(attrs) == 0 {
		return nil
	}
	keys := sortedKeys(attrs)
	if len(keys) > maxErrorAttributes {
		keys = keys[:maxErrorAttributes]
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = clip(singleLine(attrs[k]), maxAttributeRunes)
	}
	return out
}

// millis renders a duration or an offset in milliseconds to a microsecond, however large: number()
// keeps six significant digits, which turns a day's offset into whole tenths of a second.
func millis(v float64) any {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	rounded := v
	// At 2^43 milliseconds the float64 spacing already exceeds one microsecond.
	if math.Abs(v) < 1<<43 {
		rounded = math.Round(v*1000) / 1000
	}
	return json.Number(strconv.FormatFloat(rounded, 'f', -1, 64))
}

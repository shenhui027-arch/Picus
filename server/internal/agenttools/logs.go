package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/logpattern"
	"picus/internal/redact"
	"picus/internal/telemetry"
)

const (
	defaultLogLimit = 50
	maxLogLineRunes = 500
	noLogsCaveat    = "可能是选择器的标签或关键字不对、这段时间确实没有日志，或日志尚未采集。"
	noLogsNote      = "这段时间内该查询没有匹配的日志。" + noLogsCaveat
	partialLogsNote = "日志没有读全，已返回的内容只代表读到的部分，无法排除遗漏。"
	// A few lines can be shorter than a verdict, and an info line about a config reload or flag
	// change can be the answer, so give the model the lines themselves.
	fewLogLines = 5
)

const logqlSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "选择要查的日志流，如 {service_name=\"api\"}。仅 Loki 可追加 |= \"timeout\" 等行过滤。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "回看分钟数，默认 60。与 start 二选一。"},
    "start": {"type": "string", "description": "开始时间，RFC3339。"},
    "end": {"type": "string", "description": "结束时间，RFC3339，默认现在。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "返回行数，默认 50。"}
  },
  "required": ["query"]
}`

// Loki omits coverage. ES and OpenSearch can return incomplete results with HTTP 200.
type logSearchMeta struct {
	SourceKind string                 `json:"source_kind,omitempty"`
	Status     string                 `json:"status,omitempty"`
	Coverage   *telemetry.LogCoverage `json:"coverage,omitempty"`
}

// Keep only coverage facts, never backend errors or shard details. Samples can
// span several searches, including windows that did not win a peak comparison.
func (m *logSearchMeta) include(part logSearchMeta) {
	m.SourceKind = part.SourceKind
	if part.Coverage == nil && part.Status == "" {
		return
	}
	c := telemetry.LogCoverage{Complete: part.Status == "complete"}
	if part.Coverage != nil {
		c = *part.Coverage
		c.ShardErrors, c.ErrorCode, c.Error = nil, "", ""
	}
	if part.Status != "" && part.Status != "complete" {
		c.Status = part.Status
	}
	if m.Coverage == nil {
		m.Coverage = &telemetry.LogCoverage{Complete: true}
	}
	c = telemetry.MergeLogCoverage(*m.Coverage, c)
	if !c.Complete && c.Status == "complete" {
		c.Status = "partial"
	}
	m.Status, m.Coverage = c.Status, &c
}

func (m logSearchMeta) partial() bool {
	return m.Coverage != nil && !m.Coverage.Complete
}

// Only a partial scan with no signal is inconclusive. An error we did see
// remains evidence even if part of the search is missing.
func partialLogSummary(summary string, signal bool) string {
	if signal {
		return summary + "（" + summaryPartial + "）"
	}
	return summaryPartial + "，" + summary
}

// logqlOut is the result of query_logql as the tool writes it.
type logqlOut struct {
	logSearchMeta
	Source        string            `json:"source"`
	Query         string            `json:"query"`
	Window        windowOut         `json:"window"`
	Limit         int               `json:"limit"`
	Returned      int               `json:"returned"`
	HasMore       bool              `json:"has_more"`
	Verdict       string            `json:"verdict,omitempty"`
	LevelCounts   map[string]int    `json:"level_counts,omitempty"`
	LevelCountsOf string            `json:"level_counts_of"`
	CommonLabels  map[string]string `json:"common_labels,omitempty"`
	LinesClipped  int               `json:"lines_clipped,omitempty"`
	Note          string            `json:"note,omitempty"`
	Lines         []logqlLine       `json:"lines"`
}

type logqlLine struct {
	Time    string            `json:"time"`
	Level   string            `json:"level,omitempty"`
	Service string            `json:"service,omitempty"`
	TraceID string            `json:"trace_id,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
	Line    string            `json:"line"`
}

// minDigestLines is the least number of lines a digest of query_logql is worth making for;
// latestLines how many of the newest lines it keeps as they are; maxPatterns how many patterns.
const (
	minDigestLines = 10
	latestLines    = 5
	maxPatterns    = 15
)

// digestLogQL is the Digest of query_logql: lines that differ only in their variable parts are one
// pattern (logpattern.Miner, as log_overview mines them), given as {"pattern", "count", "level",
// "service", "first", "last", "trace_ids" (at most 3), "sample" (the newest line)}, the most frequent
// first, at most maxPatterns (how many were left out is said); and the latestLines newest lines as
// they are. Every other field as it is. Fewer than minDigestLines lines are left as they are (nil).
func digestLogQL(v *logqlOut) (any, string) {
	if len(v.Lines) < minDigestLines {
		return nil, ""
	}
	miner := logpattern.NewMiner()
	members := make(map[*logpattern.Template][]*logqlLine)
	// The query returns newest first. Feed the miner and collect members oldest first.
	for i := len(v.Lines) - 1; i >= 0; i-- {
		line := &v.Lines[i]
		at, err := time.Parse(time.RFC3339, line.Time)
		if err != nil {
			return nil, ""
		}
		template := miner.Add(logpattern.Entry{
			NS:      at.UnixNano(),
			Raw:     line.Line,
			Level:   line.Level,
			Service: line.Service,
			Window:  logpattern.Fault,
		})
		members[template] = append(members[template], line)
	}
	// An abandoned stream can discard singleton templates and change earlier assignments.
	if len(miner.Unmerged()) > 0 {
		return nil, ""
	}
	templates := miner.Templates()
	sort.SliceStable(templates, func(i, j int) bool {
		return templates[i].Seen[logpattern.Fault] > templates[j].Seen[logpattern.Fault]
	})
	type pattern struct {
		Pattern  string   `json:"pattern"`
		Count    int      `json:"count"`
		Level    string   `json:"level"`
		Service  string   `json:"service"`
		First    string   `json:"first"`
		Last     string   `json:"last"`
		TraceIDs []string `json:"trace_ids,omitempty"`
		Sample   string   `json:"sample"`
	}
	shown := min(len(templates), maxPatterns)
	short := struct {
		logqlOut
		Patterns        []pattern `json:"patterns"`
		OmittedPatterns int       `json:"omitted_patterns,omitempty"`
	}{logqlOut: *v, Patterns: make([]pattern, 0, shown), OmittedPatterns: len(templates) - shown}
	short.Lines = v.Lines[:latestLines]
	for _, template := range templates[:shown] {
		lines := members[template]
		last := lines[len(lines)-1]
		view := pattern{
			Pattern: template.Text(),
			Count:   template.Seen[logpattern.Fault],
			Level:   template.Level,
			Service: template.Service,
			First:   lines[0].Time,
			Last:    last.Time,
			Sample:  last.Line,
		}
		const maxTraceIDs = 3
		for i := len(lines) - 1; i >= 0 && len(view.TraceIDs) < maxTraceIDs; i-- {
			if id := lines[i].TraceID; id != "" && !slices.Contains(view.TraceIDs, id) {
				view.TraceIDs = append(view.TraceIDs, id)
			}
		}
		short.Patterns = append(short.Patterns, view)
	}
	return short, ""
}

func (t *toolset) queryLogQL() agent.Tool {
	out := tool("query_logql", "日志", []string{"日志检索", "logging", "Loki", "LogQL"},
		brief("按标签或 trace_id 查日志原文，仅 Loki 支持 LogQL 行过滤。"),
		"按标签或 trace_id 查询日志原文。看故障前后模板变化用 log_overview，再用 log_samples 取模板原文。行数分布用 log_stats。"+
			"匹配行按时间从新到旧，含时间、级别、服务、trace_id（如有）和正文。超过 500 字符的正文会截断，lines_clipped 记截断行数。共用标签在 common_labels。"+
			"按级别用管道 | detected_level=\"error\"（结构化元数据）。只有 Loki 支持 |=、!= 等行过滤。Elasticsearch 和 OpenSearch 可用简单标签选择器，不能将短语检索当作原文子串匹配。has_more=true 表示还有匹配行，缩短时间窗或加过滤条件。",
		logqlSchema, t.runLogQL)
	out.Digest = digestOf(t.verdicts, digestLogQL)
	return out
}

type logqlArgs struct {
	timeArgs
	Query string `json:"query"`
	Limit *int   `json:"limit"`
}

// shownLabels are the stream labels worth a line each; the stream carries many more, and most of
// them repeat what is already known.
var shownLabels = []string{"host_name", "host", "instance", "job", "namespace", "k8s_namespace_name", "k8s_pod_name", "pod", "container", "container_name", "app"}

func (t *toolset) runLogQL(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a logqlArgs
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	query := strings.TrimSpace(a.Query)
	if query == "" {
		return agent.ToolResult{}, userError("query 不能为空")
	}
	limit := defaultLogLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > 200 {
		return agent.ToolResult{}, userError("limit 必须在 1 到 200 之间")
	}
	win, err := t.resolveWindow(a.timeArgs, defaultLookbackM)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit + 1)}}
	win.values(q)
	var resp struct {
		logSearchMeta
		Source string `json:"source"`
		Items  []struct {
			Time    float64           `json:"time"`
			Line    string            `json:"line"`
			Level   string            `json:"level"`
			Service string            `json:"service"`
			Labels  map[string]string `json:"labels"`
		} `json:"items"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/logs/query", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	out := logqlOut{
		Source:        resp.Source,
		Query:         query,
		Window:        win.out(),
		Limit:         limit,
		HasMore:       len(resp.Items) > limit,
		LevelCountsOf: "返回的这些行",
		Lines:         []logqlLine{},
	}
	out.include(resp.logSearchMeta)
	source := cmp.Or(singleLine(resp.Source), resp.SourceKind, "Loki")
	if out.partial() {
		out.Note = partialLogsNote
	}
	if len(resp.Items) > limit {
		resp.Items = resp.Items[:limit]
	}
	out.Returned = len(resp.Items)
	if len(resp.Items) == 0 {
		if out.partial() {
			return win.withSpan(result(out, summaryPartial))
		}
		out.Note = noLogsNote
		if t.verdicts.Off {
			return win.withSpan(result(out, summaryNoLogs))
		}
		return win.withSpan(concluded(out, summaryNoLogs, noDataConclusion("query_logql", quoted(query), t.span(win), source,
			"没有匹配的日志", noLogsCaveat)))
	}
	out.CommonLabels = map[string]string{}
	for _, key := range shownLabels {
		value := resp.Items[0].Labels[key]
		if value == "" {
			continue
		}
		common := true
		for _, item := range resp.Items[1:] {
			if item.Labels[key] != value {
				common = false
				break
			}
		}
		if common {
			out.CommonLabels[key] = value
		}
	}
	out.LevelCounts = map[string]int{}
	var targets []agent.Target
	for _, item := range resp.Items {
		observedLabels := item.Labels
		if item.Service != "" && strings.TrimSpace(observedLabels["service_name"]) == "" &&
			strings.TrimSpace(observedLabels["service"]) == "" {
			observedLabels = map[string]string{}
			maps.Copy(observedLabels, item.Labels)
			observedLabels["service_name"] = item.Service
		}
		targets = appendTarget(targets, observedLabels)
		level := item.Level
		if level == "" {
			level = "unknown"
		}
		out.LevelCounts[level]++
		labels := map[string]string{}
		for _, key := range shownLabels {
			if v := item.Labels[key]; v != "" && out.CommonLabels[key] == "" {
				labels[key] = v
			}
		}
		text := singleLine(redact.EvidenceText(item.Line))
		if clipped := clip(text, maxLogLineRunes); clipped != text {
			out.LinesClipped++
			text = clipped
		}
		if len(labels) == 0 {
			labels = nil
		}
		traceID := cmp.Or(item.Labels["trace_id"], item.Labels["traceid"], item.Labels["traceID"], item.Labels["TraceId"])
		out.Lines = append(out.Lines, logqlLine{t.formatMillis(item.Time), item.Level, item.Service, traceID, labels, text})
	}
	if len(targets) == 0 {
		targets = logSelectorTargets(query)
	}
	finish := win.withTargets(targets)
	summary := fmt.Sprintf("%d 行日志", len(resp.Items))
	if out.HasMore {
		summary += "（还有更多）"
	}
	if n := out.LevelCounts["error"]; n > 0 {
		summary += fmt.Sprintf("，其中 error %d 行", n)
	}
	if n := out.LevelCounts["fatal"] + out.LevelCounts["critical"]; n > 0 {
		summary += fmt.Sprintf("、fatal 级 %d 行", n)
	}
	// A query that filters lines in any way (keeping or dropping them, != "error" included) has its
	// answer in the lines; only a plain look at a stream is judged, and only when the lines returned
	// are all there were: a sample of the newest lines says nothing of the older ones. A few lines
	// are given as they are (fewLogLines).
	judge := !t.verdicts.Off && !picksLines(query) && !out.HasMore && len(resp.Items) > fewLogLines
	if out.partial() || judge {
		var suspect int64
		for _, item := range resp.Items {
			if suspectLine(item.Level, item.Line) {
				suspect++
			}
		}
		if out.partial() {
			return finish(result(out, partialLogSummary("已读 "+summary, suspect > 0)))
		}
		if suspect <= t.verdicts.LogWarnLines {
			found := fmt.Sprintf("匹配的全部 %d 行里没有 warn 及以上级别、也没有读起来像报错的日志", len(resp.Items))
			if suspect > 0 {
				found = fmt.Sprintf("匹配的全部 %d 行里 warn 及以上或像报错的只有 %d 行，未超过阈值 %d 行", len(resp.Items), suspect, t.verdicts.LogWarnLines)
			}
			out.Verdict = "no_anomaly"
			return finish(concluded(out, summary, normalConclusion("query_logql", quoted(query), t.span(win), source, found)))
		}
	}
	return finish(result(out, summary))
}

// sortedKeys is for stable output of small maps.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

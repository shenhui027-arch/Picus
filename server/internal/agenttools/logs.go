package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultLogLimit = 50
	maxLogLineRunes = 500
	noLogsNote      = "这段时间内该查询没有匹配的日志。可能是选择器的标签或关键字不对、这个时间段确实没有日志，或日志还没有进入 Loki；这里无法区分。"
	noLogsCaveat    = "可能是选择器的标签或关键字不对、这段时间确实没有日志，或日志还没有进入 Loki。"
	// A few lines can be shorter than a verdict, and an info line about a config reload or flag
	// change can be the answer, so give the model the lines themselves.
	fewLogLines = 5
)

const logqlSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "LogQL 日志查询，例如 {service_name=\"checkout\"} |= \"error\"。只支持返回日志行的查询，不支持 rate()、count_over_time() 这类统计。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "往前看多少分钟，默认 60。与 start 二选一。"},
    "start": {"type": "string", "description": "开始时间，RFC3339，例如 2026-11-13T02:00:00+08:00。"},
    "end": {"type": "string", "description": "结束时间，RFC3339，默认现在。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "最多返回多少行，默认 50，上限 200。"}
  },
  "required": ["query"]
}`

func (t *toolset) queryLogQL() agent.Tool {
	return tool("query_logql",
		brief("要按关键字、trace_id 或具体条件精确查日志原文时用：执行 LogQL，返回最新的匹配行。"),
		"按关键字、trace_id 或具体条件精确查找日志原文时用。想知道一个服务在一段时间里报了什么、什么变多了，先用 log_overview（模板和计数，不是原文），再按模板用 log_samples 取原文；要行数分布用 log_stats。返回最新的若干行（新的在前），每行带时间、级别、服务、trace_id（有的话）和正文（单行超过 500 字符会截断并标明）；各行都相同的标签只在 common_labels 里给一次。"+
			"参数：query 必填（LogQL，选择器如 {service_name=\"checkout\"}，可加 |= \"关键字\" 过滤）；默认查最近 60 分钟；limit 默认 50，上限 200。"+
			"按级别过滤用管道 | detected_level=\"error\"（级别是结构化元数据，不是流标签；|= \"error\" 只匹配日志正文）。"+
			"has_more 为 true 表示窗口里还有更多匹配的行没有返回，应缩小时间窗或加过滤条件。"+
			"没有匹配不等于出错：可能是选择器的标签不对、关键字不对或这段时间确实没有日志。",
		logqlSchema, t.runLogQL)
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

	type line struct {
		Time    string            `json:"time"`
		Level   string            `json:"level,omitempty"`
		Service string            `json:"service,omitempty"`
		TraceID string            `json:"trace_id,omitempty"`
		Labels  map[string]string `json:"labels,omitempty"`
		Line    string            `json:"line"`
	}
	out := struct {
		Source        string            `json:"source"`
		Query         string            `json:"query"`
		Window        windowOut         `json:"window"`
		Limit         int               `json:"limit"`
		Returned      int               `json:"returned"`
		HasMore       bool              `json:"has_more"`
		LevelCounts   map[string]int    `json:"level_counts,omitempty"`
		LevelCountsOf string            `json:"level_counts_of"`
		CommonLabels  map[string]string `json:"common_labels,omitempty"`
		LinesClipped  int               `json:"lines_clipped,omitempty"`
		Note          string            `json:"note,omitempty"`
		Lines         []line            `json:"lines"`
	}{Source: resp.Source, Query: query, Window: win.out(), Limit: limit, HasMore: len(resp.Items) > limit, LevelCountsOf: "返回的这些行", Lines: []line{}}
	if len(resp.Items) > limit {
		resp.Items = resp.Items[:limit]
	}
	out.Returned = len(resp.Items)
	if len(resp.Items) == 0 {
		out.Note = noLogsNote
		if t.verdicts.Off {
			return result(out, summaryNoLogs)
		}
		return concluded(out, summaryNoLogs, noDataConclusion("query_logql", quoted(query), t.span(win), firstNonEmpty(singleLine(resp.Source), "Loki"),
			"没有匹配的日志", noLogsCaveat))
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
	for _, item := range resp.Items {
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
		text := singleLine(item.Line)
		if clipped := clip(text, maxLogLineRunes); clipped != text {
			out.LinesClipped++
			text = clipped
		}
		if len(labels) == 0 {
			labels = nil
		}
		traceID := firstNonEmpty(item.Labels["trace_id"], item.Labels["traceid"], item.Labels["traceID"], item.Labels["TraceId"])
		out.Lines = append(out.Lines, line{t.formatMillis(item.Time), item.Level, item.Service, traceID, labels, text})
	}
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
	if !t.verdicts.Off && !picksLines(query) && !out.HasMore && len(resp.Items) > fewLogLines {
		var suspect int64
		for _, item := range resp.Items {
			if suspectLine(item.Level, item.Line) {
				suspect++
			}
		}
		if suspect <= t.verdicts.LogWarnLines {
			found := fmt.Sprintf("匹配的全部 %d 行里没有 warn 及以上级别、也没有读起来像报错的日志", len(resp.Items))
			if suspect > 0 {
				found = fmt.Sprintf("匹配的全部 %d 行里 warn 及以上或像报错的只有 %d 行，未超过阈值 %d 行", len(resp.Items), suspect, t.verdicts.LogWarnLines)
			}
			return concluded(out, summary, normalConclusion("query_logql", quoted(query), t.span(win), firstNonEmpty(singleLine(resp.Source), "Loki"), found))
		}
	}
	return result(out, summary)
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

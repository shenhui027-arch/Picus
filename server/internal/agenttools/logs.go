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
	maxLogLimit     = 200
	maxLogLineRunes = 500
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
		"查询 Loki 日志。返回最新的若干行（新的在前），每行带时间、级别、服务、少量关键标签和正文（单行超过 500 字符会截断并标明），"+
			"另给出返回行的级别分布，并回显实际查询的时间窗口。"+
			"何时用：核对某个服务在故障时间窗里有没有报错、报了什么；按关键字找某条日志。"+
			"参数：query 必填（LogQL，选择器如 {service_name=\"checkout\"}，可加 |= \"关键字\" 过滤）；默认查最近 60 分钟；limit 默认 50，上限 200。"+
			"注意：结果最多 limit 行，返回行数等于 limit 时说明可能还有更多，应缩小时间窗或加过滤条件；总行数无法得知。"+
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
	if query == "" {
		return agent.ToolResult{}, userError("query 不能为空")
	}
	limit := defaultLogLimit
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > maxLogLimit {
		return agent.ToolResult{}, userError("limit 需要在 1 到 %d 之间", maxLogLimit)
	}
	win, err := t.resolveWindow(a.timeArgs, defaultLookbackM)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	win.values(q)
	var resp struct {
		Items []struct {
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
		Labels  map[string]string `json:"labels,omitempty"`
		Line    string            `json:"line"`
	}
	out := struct {
		Query        string         `json:"query"`
		Window       windowOut      `json:"window"`
		Limit        int            `json:"limit"`
		Returned     int            `json:"returned"`
		MayHaveMore  bool           `json:"may_have_more"`
		LevelCounts  map[string]int `json:"level_counts,omitempty"`
		Lines        []line         `json:"lines"`
		Note         string         `json:"note,omitempty"`
		LinesClipped int            `json:"lines_clipped,omitempty"`
	}{Query: query, Window: win.out(), Limit: limit, Returned: len(resp.Items), Lines: []line{}}
	if len(resp.Items) == 0 {
		out.Note = "这段时间内该查询没有匹配的日志。可能是选择器的标签或关键字不对、这个时间段确实没有日志，或日志还没有进入 Loki；这里无法区分。"
		return result(out, "没有匹配的日志")
	}
	out.MayHaveMore = len(resp.Items) >= limit
	out.LevelCounts = map[string]int{}
	for _, item := range resp.Items {
		level := item.Level
		if level == "" {
			level = "unknown"
		}
		out.LevelCounts[level]++
		labels := map[string]string{}
		for _, key := range shownLabels {
			if v := item.Labels[key]; v != "" {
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
		out.Lines = append(out.Lines, line{t.formatMillis(item.Time), item.Level, item.Service, labels, text})
	}
	summary := fmt.Sprintf("%d 行日志", len(resp.Items))
	if out.MayHaveMore {
		summary += "（已达上限，可能还有更多）"
	}
	if n := out.LevelCounts["error"]; n > 0 {
		summary += fmt.Sprintf("，其中 error %d 行", n)
	}
	if n := out.LevelCounts["fatal"] + out.LevelCounts["critical"]; n > 0 {
		summary += fmt.Sprintf("、fatal 级 %d 行", n)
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

package agenttools

import (
	"cmp"
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/logpattern"
	"picus/internal/redact"
)

type templateEntry struct {
	query    string
	text     string
	service  string
	level    string
	anchor   string
	source   string
	snapshot string
	fault    window
	baseline []logpattern.Span
	inserted time.Time
}

// Sample references belong to the run and caller that queried the template.
type templateKey struct {
	runID  int64
	userID int64
	ref    string
}

type cachedTemplate struct {
	key templateKey
	templateEntry
}

type templateCache struct {
	mu    sync.Mutex
	items map[templateKey]*list.Element
	order *list.List
}

func newTemplateCache() *templateCache {
	return &templateCache{
		items: make(map[templateKey]*list.Element),
		order: list.New(),
	}
}

func (c *templateCache) put(key templateKey, entry templateEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.baseline = append([]logpattern.Span{}, entry.baseline...)
	if old, ok := c.items[key]; ok {
		c.order.Remove(old)
	}
	c.items[key] = c.order.PushBack(cachedTemplate{key, entry})
	for len(c.items) > 5000 {
		old := c.order.Front()
		delete(c.items, old.Value.(cachedTemplate).key)
		c.order.Remove(old)
	}
}

func (c *templateCache) get(key templateKey, now time.Time) (cachedTemplate, bool) {
	if c == nil {
		return cachedTemplate{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element := c.items[key]
	if element == nil {
		return cachedTemplate{}, false
	}
	entry := element.Value.(cachedTemplate)
	if now.Sub(entry.inserted) > 6*time.Hour {
		delete(c.items, entry.key)
		c.order.Remove(element)
		return cachedTemplate{}, false
	}
	return entry, true
}

func (t *toolset) logSamples() agent.Tool {
	return tool("log_samples", "日志", []string{"日志样本", "原始日志", "LogQL", "sample"},
		brief("按日志概览或根因候选给出的样本引用读取模板原文和 trace_id。", agent.RoleInvestigation),
		"按来源查询读取日志原文，每行带时间、级别、服务、主机和 trace_id（有的话；所有行同一主机时主机放在 common_labels），并给出 LogQL 和时间窗。"+
			"ref 填 log_overview 返回的 sample_ref 或 get_rca_candidates 返回的 sample_refs 中的一项。order 默认 first（最早几行），latest 是最新几行，peak 在每段的高峰中按匹配模板的样本数选段。"+
			"window 默认 fault，可选 baseline；limit 默认 5，最多 20。保留原文换行，长行或输出过大时会截断并标明，more 表示还有未返回的行。",
		logSamplesSchema, t.runLogSamples)
}

type logSampleLine struct {
	Time    string `json:"time"`
	Level   string `json:"level,omitempty"`
	Service string `json:"service,omitempty"`
	Host    string `json:"host,omitempty"`
	TraceID string `json:"trace_id,omitempty"`
	Line    string `json:"line"`
}

func (t *toolset) runLogSamples(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Ref    string `json:"ref"`
		Order  string `json:"order"`
		Limit  *int   `json:"limit"`
		Window string `json:"window"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Ref == "" {
		return agent.ToolResult{}, userError("请提供样本引用 ref，使用查询结果中的 sample_ref")
	}
	runID, _ := agent.RunID(ctx)
	entry, ok := t.templates.get(templateKey{runID: runID, userID: user.ID, ref: a.Ref}, t.now())
	if !ok {
		return agent.ToolResult{}, userError("没有找到样本引用 %s：请先调用 log_overview，再用该次查询返回的 sample_ref", a.Ref)
	}
	_, id, _ := strings.Cut(entry.key.ref, ":")
	if a.Order == "" {
		a.Order = "first"
	}
	if a.Order != "first" && a.Order != "peak" && a.Order != "latest" {
		return agent.ToolResult{}, userError("order 只能是 first、peak 或 latest")
	}
	if a.Window == "" {
		a.Window = "fault"
	}
	if a.Window != "fault" && a.Window != "baseline" {
		return agent.ToolResult{}, userError("window 只能是 fault 或 baseline")
	}
	limit := 5
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > 20 {
		return agent.ToolResult{}, userError("limit 必须在 1 到 20 之间")
	}
	spans := []logpattern.Span{{Start: entry.fault.start, End: entry.fault.end}}
	if a.Window == "baseline" {
		if len(entry.baseline) == 0 {
			return agent.ToolResult{}, userError("模板 %s 没有可用的基线时间窗，请重新调用 log_overview", id)
		}
		spans = entry.baseline
	}
	q := url.Values{"query": {entry.query}, "template": {entry.text}, "order": {a.Order}, "limit": {strconv.Itoa(limit)}}
	// Loki omits source_kind. Pin it too in case the default source changes.
	q.Set("source", cmp.Or(entry.source, "loki"))
	if entry.source == "elasticsearch" || entry.source == "opensearch" {
		q.Set("source_snapshot", entry.snapshot)
		q.Set("template_service", entry.service)
		q.Set("template_level", entry.level)
		q.Set("anchor", entry.anchor)
	}
	var resp struct {
		logSearchMeta
		Items []struct {
			NS      string            `json:"ns"`
			Time    float64           `json:"time"`
			Line    string            `json:"line"`
			Level   string            `json:"level"`
			Service string            `json:"service"`
			TraceID string            `json:"trace_id"`
			Labels  map[string]string `json:"labels"`
		} `json:"items"`
		Query   string `json:"query"`
		Start   int64  `json:"start"`
		End     int64  `json:"end"`
		Read    int    `json:"read"`
		Dropped int    `json:"dropped"`
		Matched int    `json:"matched"`
		More    bool   `json:"more"`
	}
	merged := resp
	var searches logSearchMeta
	for i := range spans {
		j := i
		if a.Order == "latest" {
			j = len(spans) - 1 - i
		}
		span := spans[j]
		(window{span.Start, span.End}).values(q)
		part := resp
		if err := t.get(ctx, user, "/api/v1/telemetry/logs/samples", q, &part); err != nil {
			return agent.ToolResult{}, err
		}
		searches.include(part.logSearchMeta)
		if i == 0 || (a.Order == "peak" && part.Matched > merged.Matched) {
			merged = part
		} else if a.Order != "peak" {
			if len(merged.Items) == 0 && len(part.Items) > 0 {
				merged.Start, merged.End = part.Start, part.End
			}
			merged.Items = append(merged.Items, part.Items...)
			merged.Read += part.Read
			merged.Dropped += part.Dropped
			merged.More = merged.More || part.More
		}
	}
	resp = merged
	out := struct {
		logSearchMeta
		ID           string            `json:"id"`
		Ref          string            `json:"ref"`
		Template     string            `json:"template"`
		LogQL        string            `json:"logql"`
		Window       windowOut         `json:"window"`
		Windows      []windowOut       `json:"windows,omitempty"`
		Order        string            `json:"order"`
		Returned     int               `json:"returned"`
		More         bool              `json:"more"`
		Note         string            `json:"note,omitempty"`
		CommonLabels map[string]string `json:"common_labels,omitempty"`
		Lines        []logSampleLine   `json:"lines"`
	}{
		ID: id, Ref: entry.key.ref, Template: redact.EvidenceText(entry.text), LogQL: resp.Query,
		Window: windowOut{t.formatTime(time.Unix(resp.Start, 0)), t.formatTime(time.Unix(resp.End, 0))},
		Order:  a.Order, More: resp.More, Lines: []logSampleLine{},
	}
	out.logSearchMeta = searches
	if len(spans) > 1 {
		out.Windows = t.logSpansOut(spans)
	}
	if out.partial() {
		out.Note = partialLogsNote
	} else if len(resp.Items) == 0 {
		out.Note = fmt.Sprintf("这个时间窗里没有取到属于这个模板的日志行（读了 %d 行，都不匹配）。可以换 window 或 order，或用 query_logql 直接按 logql 查。", resp.Read)
	} else if resp.Dropped > 0 {
		out.Note = fmt.Sprintf("logql 多选中了 %d 行不属于这个模板的日志，已略去。", resp.Dropped)
	}
	if len(spans) > 1 && a.Order == "peak" {
		out.Note = appendLogNote(out.Note, "每个基线段单独找高峰，取匹配模板的样本数最多的一段；高峰排序会受读取上限影响。")
	}
	for _, item := range resp.Items {
		if len(out.Lines) >= limit {
			out.More = true
			break
		}
		at := time.UnixMicro(int64(item.Time * 1000))
		if ns, err := strconv.ParseInt(item.NS, 10, 64); err == nil {
			at = time.Unix(0, ns)
		}
		out.Lines = append(out.Lines, logSampleLine{
			Time:    at.In(t.location()).Format("2006-01-02T15:04:05.000Z07:00"),
			Level:   item.Level,
			Service: item.Service,
			Host:    cmp.Or(item.Labels["host_name"], item.Labels["host"], item.Labels["hostname"]),
			TraceID: item.TraceID,
			Line:    clip(redact.EvidenceText(item.Line), 1500),
		})
	}
	stage := 0
	omitted := 0
	for {
		out.Returned = len(out.Lines)
		// The size limit can drop more lines after the requested limit.
		if len(out.Lines) == 0 {
			out.CommonLabels = nil
		} else if host := out.Lines[0].Host; host != "" && !slices.ContainsFunc(out.Lines[1:], func(line logSampleLine) bool {
			return line.Host != host
		}) {
			out.CommonLabels = map[string]string{"host": host}
			for i := range out.Lines {
				out.Lines[i].Host = ""
			}
		}
		size, err := logJSONSize(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if size <= 6000 {
			break
		}
		if stage < 2 {
			maxRunes := 800
			if stage == 1 {
				maxRunes = 400
			}
			for i := range out.Lines {
				out.Lines[i].Line = clip(out.Lines[i].Line, maxRunes)
			}
			stage++
			continue
		}
		if len(out.Lines) == 0 {
			return agent.ToolResult{}, userError("日志样例的模板和查询信息超过 6000 字节，请缩小范围后重新调用 log_overview")
		}
		out.Lines = out.Lines[:len(out.Lines)-1]
		out.More = true
		omitted++
		// Replace this suffix on each pass so the byte check includes the omission notice.
		if omitted > 1 {
			out.Note = strings.TrimSuffix(out.Note, fmt.Sprintf("输出大小受限，省略了 %d 行原文。", omitted-1))
		}
		out.Note = appendLogNote(strings.TrimSpace(out.Note), fmt.Sprintf("输出大小受限，省略了 %d 行原文。", omitted))
	}
	summary := fmt.Sprintf("模板 %s 的 %d 行原文", id, out.Returned)
	if out.partial() {
		signal := slices.ContainsFunc(out.Lines, func(line logSampleLine) bool { return suspectLine(line.Level, line.Line) })
		summary = partialLogSummary("已取到"+summary, signal)
	}
	res, err := result(out, summary)
	if err == nil && out.Returned > 0 {
		res.Targets = appendTarget(nil, map[string]string{"service_name": entry.service})
	}
	if a.Window == "fault" {
		return entry.fault.withSpan(res, err)
	}
	return res, err
}

func appendLogNote(note, extra string) string {
	if note == "" {
		return extra
	}
	return note + " " + extra
}

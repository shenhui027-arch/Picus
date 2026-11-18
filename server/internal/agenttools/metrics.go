package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	maxSeriesShown   = 10 // series described one by one; the rest are only counted
	maxSamplesShown  = 30 // points listed per series
	maxInstantShown  = 30 // items listed for an instant query
	defaultLookbackM = 60
)

const promqlSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "PromQL 表达式，例如 sum by (service) (rate(http_requests_total[5m]))。"},
    "instant": {"type": "boolean", "description": "true 表示只取某一时刻的值（默认取现在，可用 end 指定时刻）；省略或 false 表示取一段时间内的变化。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "范围查询：往前看多少分钟，默认 60。与 start 二选一。"},
    "start": {"type": "string", "description": "范围查询的开始时间，RFC3339，例如 2026-11-13T02:00:00+08:00。"},
    "end": {"type": "string", "description": "结束时间，RFC3339，默认现在；即时查询时是取值的时刻。"}
  },
  "required": ["query"]
}`

func (t *toolset) queryPromQL() agent.Tool {
	return tool("query_promql",
		brief("要看指标随时间怎么变或某一时刻的值时用：执行 PromQL，返回各序列的统计值和抽样点。", agent.RoleAssistant, agent.RoleInvestigation),
		"查询 Prometheus 指标。返回匹配的时间序列：范围查询时每条序列给出标签、点数、首值、末值、最小、最大、平均值和按时间均匀抽取的若干点（最多 30 个，带时间）；"+
			"序列很多时只详细列出前 10 条并写明总数。结果会回显实际查询的时间窗口，写结论时请引用它。"+
			"范围查询中只取少数几个值的状态类序列（如运行 1、停止 0）另有 changes，按时间给出每次取值变化前后的相邻有效点，断开处在两点之间用 null 标记。超过 20 处保留最早和最近各 10 处，中间用「…」标出省略数量，缩小时间窗重查可看全。判断状态的起止时间要用这些样本界定，别用告警开始时间或单个点。"+
			"count by 等聚合结果可用于发现指标，判断指标值要查原始序列。"+
			"何时用：看某个服务或主机的 CPU、内存、请求量、错误率、延迟随时间怎么变，或确认某个时刻的当前值。"+
			"参数：query 必填；默认查最近 60 分钟的范围（lookback_minutes 改长度，或用 start/end 指定 RFC3339 时间）；instant=true 只取一个时刻的值。"+
			"没有数据不等于出错：可能是指标名或标签不对、这段时间没有采集到。查询语法错误或 Prometheus 连不上时会返回原因，请按原因调整。"+
			"不确定指标名或标签时，先调用 get_metric_capabilities。",
		promqlSchema, t.runPromQL)
}

type promqlArgs struct {
	timeArgs
	Query   string `json:"query"`
	Instant bool   `json:"instant"`
}

func (t *toolset) runPromQL(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a promqlArgs
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	query := strings.TrimSpace(a.Query)
	if a.Instant {
		return t.promInstant(ctx, user, query, a)
	}
	win, err := t.resolveWindow(a.timeArgs, defaultLookbackM)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"query": {query}}
	win.values(q)
	var resp struct {
		Source   string       `json:"source"`
		Items    []promSeries `json:"items"`
		Step     int          `json:"step"`
		Warnings []string     `json:"warnings"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/metrics/query_range", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}

	out := struct {
		Source        string       `json:"source"`
		Mode          string       `json:"mode"`
		Query         string       `json:"query"`
		Window        windowOut    `json:"window"`
		StepSeconds   int          `json:"step_seconds"`
		SeriesTotal   int          `json:"series_total"`
		SeriesShown   int          `json:"series_shown"`
		OmittedSeries int          `json:"omitted_series,omitempty"`
		Series        []seriesView `json:"series"`
		Warnings      []string     `json:"warnings,omitempty"`
		Note          string       `json:"note,omitempty"`
	}{Source: resp.Source, Mode: "range", Query: query, Window: win.out(), StepSeconds: resp.Step, SeriesTotal: len(resp.Items), Warnings: resp.Warnings, Series: []seriesView{}}
	if len(resp.Items) == 0 {
		out.Note = "这段时间内该查询没有返回序列。可能是指标名或标签不存在、这个时间段没有采集到数据，或标签过滤过严；这里无法区分，需要换条件再查。"
		if t.verdicts.Off {
			return result(out, summaryNoData)
		}
		return concluded(out, summaryNoData, noDataConclusion("query_promql", quoted(query), t.span(win), firstNonEmpty(singleLine(resp.Source), "Prometheus"),
			"没有返回任何序列", "可能是指标名或标签不对、这段时间没有采集到，或过滤过严，需要换条件再查。"))
	}
	var latestMax *float64
	for i, item := range resp.Items {
		view := t.describeSeries(item.Labels, item.Points, resp.Step)
		if view.lastValue != nil && (latestMax == nil || *view.lastValue > *latestMax) {
			latestMax = view.lastValue
		}
		if i < maxSeriesShown {
			out.Series = append(out.Series, view.seriesView)
		}
	}
	out.SeriesShown = len(out.Series)
	out.OmittedSeries = len(resp.Items) - out.SeriesShown
	summary := fmt.Sprintf("%d 条序列", len(resp.Items))
	switch {
	case latestMax == nil:
		summary += "，没有有效数值"
	case len(resp.Items) == 1:
		summary += "，最新值 " + fmt.Sprint(number(*latestMax))
	default:
		summary += "，最新值最大 " + fmt.Sprint(number(*latestMax))
	}
	if found, ok := t.steadyRange(query, win, resp.Step, resp.Items, resp.Warnings); ok {
		return concluded(out, summary, steadyConclusion("query_promql", quoted(query), t.span(win), firstNonEmpty(singleLine(resp.Source), "Prometheus"), found))
	}
	return result(out, summary)
}

// steadyRange judges the series of a range query: no sudden change when every series covers the
// whole window at every step, none strays from its median by more than Verdicts.MetricDeviation, and
// Prometheus warned of nothing. It says nothing of whether the values themselves are healthy (a
// target down all along is steady at 0), and the conclusion says so. It does not judge a raw counter
// (a series of _total, _count, _sum or _bucket not passed through rate, irate or increase): a counter
// only grows, and how fast is the thing to see. found says what was seen, for the conclusion.
func (t *toolset) steadyRange(query string, win window, step int, items []promSeries, warnings []string) (found string, ok bool) {
	if t.verdicts.Off || len(items) == 0 || len(warnings) > 0 || step <= 0 || rawCounter(query, items) {
		return "", false
	}
	// Prometheus evaluates at start, start+step, … up to end, each looking back a few minutes, so a
	// series scraped all along has a value at every one of them; it returns only the steps it has a
	// value for, so a series that starts late, stops early or misses even one step came or went in
	// the window (often at its end, where the fault is). No slack: every step, the first at start.
	stepMS := int64(step) * 1000
	startMS, endMS := win.start.UnixMilli(), win.end.UnixMilli()
	want := int((endMS-startMS)/stepMS) + 1
	lastMS := startMS + int64(want-1)*stepMS
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, item := range items {
		if !everyStep(item.Points, want, startMS, lastMS) {
			return "", false // a series that came or went may be the very thing to see
		}
		n := len(item.Points)
		values := make([]float64, 0, n)
		for _, p := range item.Points {
			if p[0] == nil || p[1] == nil || math.IsNaN(*p[1]) || math.IsInf(*p[1], 0) {
				return "", false // a gap may be the very thing to see
			}
			values = append(values, *p[1])
			lo, hi = math.Min(lo, *p[1]), math.Max(hi, *p[1])
		}
		if !steady(values, t.verdicts.MetricDeviation) || rising(values) {
			return "", false
		}
	}
	return fmt.Sprintf("%d 条序列均覆盖整个时间窗，每个点偏离本序列中位数不超过 %s，取值 %s",
		len(items), percent(t.verdicts.MetricDeviation), rangeText(lo, hi)), true
}

// everyStep reports whether points has a value at every step of the window: want points, the first
// at startMS and the last at lastMS (timestamps in whole milliseconds, compared as such).
func everyStep(points [][2]*float64, want int, startMS, lastMS int64) bool {
	n := len(points)
	if n == 0 || n != want || points[0][0] == nil || points[n-1][0] == nil {
		return false
	}
	return int64(math.Round(*points[0][0])) == startMS && int64(math.Round(*points[n-1][0])) == lastMS
}

// rateOf matches the functions that turn a counter into how fast it grows.
var rateOf = regexp.MustCompile(`\b(rate|irate|increase)\s*\(`)

// counterName matches a metric name a counter (or the parts of a histogram or summary) goes by.
var counterName = regexp.MustCompile(`[A-Za-z_:][A-Za-z0-9_:]*(_total|_count|_sum|_bucket)\b`)

// rawCounter reports a query that reads a counter as it is rather than how fast it grows: it names
// one, or a series it returned is named like one, and it has no rate, irate or increase.
func rawCounter(query string, items []promSeries) bool {
	if rateOf.MatchString(query) {
		return false
	}
	if counterName.MatchString(query) {
		return true
	}
	for _, item := range items {
		if counterName.MatchString(item.Labels["__name__"]) {
			return true
		}
	}
	return false
}

// promSeries is one series of a range query as the metrics route returns it.
type promSeries struct {
	Labels map[string]string `json:"labels"`
	Points [][2]*float64     `json:"points"`
}

// seriesView is one series boiled down to what a model can reason about.
type seriesView struct {
	Labels     map[string]string `json:"labels"`
	Points     int               `json:"points"`
	NullPoints int               `json:"null_points,omitempty"`
	First      any               `json:"first,omitempty"`
	Last       any               `json:"last,omitempty"`
	Min        any               `json:"min,omitempty"`
	Max        any               `json:"max,omitempty"`
	Avg        any               `json:"avg,omitempty"`
	Samples    [][2]any          `json:"samples,omitempty"`
	Changes    [][2]any          `json:"changes,omitempty"`
}

type describedSeries struct {
	seriesView
	lastValue *float64
}

func (t *toolset) describeSeries(labels map[string]string, points [][2]*float64, step int) describedSeries {
	if labels == nil {
		labels = map[string]string{}
	}
	view := seriesView{Labels: labels, Points: len(points)}
	type sample struct {
		index int
		ms    float64
		value float64
	}
	valid := make([]sample, 0, len(points))
	for i, p := range points {
		if p[0] == nil || p[1] == nil || math.IsNaN(*p[1]) || math.IsInf(*p[1], 0) {
			view.NullPoints++
			continue
		}
		valid = append(valid, sample{index: i, ms: *p[0], value: *p[1]})
	}
	described := describedSeries{seriesView: view}
	if len(valid) == 0 {
		return described
	}
	lo, hi, sum := valid[0].value, valid[0].value, 0.0
	for _, s := range valid {
		lo, hi, sum = math.Min(lo, s.value), math.Max(hi, s.value), sum+s.value
	}
	// A state (up/down, running/stopped: a few distinct values) gets the exact points around each
	// change and each gap, which even sampling may miss; a value that keeps varying does not.
	const maxChangesShown, maxStates = 20, 4
	stepMS := float64(step) * 1000
	gap := func(prev, next sample) bool {
		return next.index > prev.index+1 || (step > 0 && next.ms-prev.ms > 1.5*stepMS)
	}
	states := map[float64]bool{}
	for _, s := range valid {
		states[s.value] = true
	}
	var changeIndexes []int
	for i := 1; i < len(valid) && len(states) <= maxStates; i++ {
		if prev, next := valid[i-1], valid[i]; prev.value != next.value || gap(prev, next) {
			changeIndexes = append(changeIndexes, i)
		}
	}
	half := maxChangesShown / 2
	omitted := len(changeIndexes) - maxChangesShown
	if omitted > 0 {
		changeIndexes = append(changeIndexes[:half], changeIndexes[len(changeIndexes)-half:]...)
	}
	for j, i := range changeIndexes {
		if omitted > 0 && j == half {
			described.Changes = append(described.Changes, [2]any{"…", fmt.Sprintf("省略 %d 处变化或断开，缩小时间窗重查可看全", omitted)})
		}
		prev, next := valid[i-1], valid[i]
		described.Changes = append(described.Changes, [2]any{t.formatMillis(prev.ms), prev.value})
		if gap(prev, next) {
			gapMS := prev.ms + stepMS
			if missingMS := points[prev.index+1][0]; next.index > prev.index+1 && missingMS != nil {
				gapMS = *missingMS
			}
			described.Changes = append(described.Changes, [2]any{t.formatMillis(gapMS), nil})
		}
		described.Changes = append(described.Changes, [2]any{t.formatMillis(next.ms), next.value})
	}
	first, last := valid[0].value, valid[len(valid)-1].value
	described.First, described.Last = number(first), number(last)
	described.Min, described.Max, described.Avg = number(lo), number(hi), number(sum/float64(len(valid)))
	for _, i := range sampleIndexes(len(valid), maxSamplesShown) {
		described.Samples = append(described.Samples, [2]any{t.formatMillis(valid[i].ms), number(valid[i].value)})
	}
	described.lastValue = &last
	return described
}

func (t *toolset) promInstant(ctx context.Context, user auth.User, query string, a promqlArgs) (agent.ToolResult, error) {
	at := t.now()
	if a.End != "" {
		parsed, err := parseTime("end", a.End)
		if err != nil {
			return agent.ToolResult{}, err
		}
		at = parsed
	}
	at = at.Truncate(time.Second)
	var resp struct {
		Source string `json:"source"`
		Items  []struct {
			Labels map[string]string `json:"labels"`
			Time   int64             `json:"time"`
			Value  *float64          `json:"value"`
		} `json:"items"`
		Warnings []string `json:"warnings"`
	}
	q := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}}
	if err := t.get(ctx, user, "/api/v1/telemetry/metrics/query", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	type item struct {
		Labels map[string]string `json:"labels"`
		Time   string            `json:"time"`
		Value  any               `json:"value"`
	}
	out := struct {
		Source   string   `json:"source"`
		Mode     string   `json:"mode"`
		Query    string   `json:"query"`
		At       string   `json:"at"`
		Total    int      `json:"total"`
		Shown    int      `json:"shown"`
		Omitted  int      `json:"omitted,omitempty"`
		Items    []item   `json:"items"`
		Warnings []string `json:"warnings,omitempty"`
		Note     string   `json:"note,omitempty"`
	}{Source: resp.Source, Mode: "instant", Query: query, At: at.Format(time.RFC3339), Total: len(resp.Items), Warnings: resp.Warnings, Items: []item{}}
	if len(resp.Items) == 0 {
		out.Note = "这个时刻该查询没有返回数据。可能是指标名或标签不存在、该时刻附近没有采集到数据，或标签过滤过严；这里无法区分。"
		if t.verdicts.Off {
			return result(out, summaryNoData)
		}
		return concluded(out, summaryNoData, fmt.Sprintf("query_promql：%s 在 %s（%s，即时查询）无数据：没有返回任何结果。没有数据不等于没有问题：可能是指标名或标签不对、该时刻附近没有采集到，或过滤过严，需要换条件再查。",
			quoted(query), at.In(t.location()).Format("2006-01-02 15:04:05 -07:00"), firstNonEmpty(singleLine(resp.Source), "Prometheus")))
	}
	var latestMax *float64
	for i, it := range resp.Items {
		if it.Value != nil && (latestMax == nil || *it.Value > *latestMax) {
			latestMax = it.Value
		}
		if i < maxInstantShown {
			labels := it.Labels
			if labels == nil {
				labels = map[string]string{}
			}
			out.Items = append(out.Items, item{labels, t.formatMillis(float64(it.Time)), numberPtr(it.Value)})
		}
	}
	out.Shown = len(out.Items)
	out.Omitted = out.Total - out.Shown
	summary := fmt.Sprintf("%d 条结果", out.Total)
	if latestMax != nil {
		summary += "，最大值 " + fmt.Sprint(number(*latestMax))
	}
	return result(out, summary)
}

// rising reports a series that never goes down and ends higher than it starts: shaped like a
// counter read as it is, whatever its name, whose growth is the thing to see.
func rising(values []float64) bool {
	for i := 1; i < len(values); i++ {
		if values[i] < values[i-1] {
			return false
		}
	}
	return len(values) > 1 && values[len(values)-1] > values[0]
}

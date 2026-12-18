package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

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
    "query": {"type": "string", "description": "PromQL，如 sum by (service) (rate(http_requests_total[5m]))。"},
    "instant": {"type": "boolean", "description": "true 查单一时刻，默认查范围。"},
    "lookback_minutes": {"type": "integer", "minimum": 1, "maximum": 44640, "description": "范围回看分钟数，默认 60。与 start 二选一。"},
    "start": {"type": "string", "description": "范围开始时间，RFC3339。已给 start 和 end 时以明确的起止时间为准，省略 lookback_minutes。"},
    "end": {"type": "string", "description": "范围结束或瞬时取值时间，RFC3339，默认现在。"}
  },
  "required": ["query"]
}`

// promqlOut is a result of query_promql as the tool writes it, range and instant alike (Mode).
type promqlOut struct {
	Source        string       `json:"source"`
	Mode          string       `json:"mode"`
	Query         string       `json:"query"`
	Window        *windowOut   `json:"window,omitempty"`
	StepSeconds   *int         `json:"step_seconds,omitempty"`
	SeriesTotal   *int         `json:"series_total,omitempty"`
	SeriesShown   *int         `json:"series_shown,omitempty"`
	OmittedSeries int          `json:"omitted_series,omitempty"`
	Series        []seriesView `json:"series,omitzero"`
	At            string       `json:"at,omitempty"`
	Total         *int         `json:"total,omitempty"`
	Shown         *int         `json:"shown,omitempty"`
	Omitted       int          `json:"omitted,omitempty"`
	Items         []promqlItem `json:"items,omitzero"`
	Warnings      []string     `json:"warnings,omitempty"`
	Note          string       `json:"note,omitempty"`
}

type promqlItem struct {
	Labels map[string]string `json:"labels"`
	Time   string            `json:"time"`
	Value  any               `json:"value"`
}

// maxKeyPoints bounds the points a digested series keeps; maxDigestItems the items of a digested
// instant result.
const (
	maxKeyPoints   = 8
	maxDigestItems = 10
)

// digestPromQL is the Digest of query_promql. A range result keeps per series its labels, points,
// null_points, first, last, min, max, avg and changes as they are, and in place of the even samples
// at most maxKeyPoints of them, in time order: the first and the last, the lowest and the highest,
// and the first and last sample that strays from the median of the samples by more than
// Verdicts.MetricDeviation; those two also go in "deviation": {"start", "end", "peak"} (nil when none
// strays). An instant result keeps its first maxDigestItems items and says how many it left out.
// Everything else (source, mode, query, window, step, totals, warnings, note) as it is.
func (t *toolset) digestPromQL(v *promqlOut) (any, string) {
	if v.Mode == "instant" && len(v.Items) > maxDigestItems {
		short := *v
		shown := maxDigestItems
		short.Items = v.Items[:shown]
		short.Shown = &shown
		short.Omitted += len(v.Items) - shown
		return short, ""
	}
	if v.Mode != "range" || len(v.Series) == 0 {
		return nil, ""
	}

	type deviation struct {
		Start [2]any `json:"start"`
		End   [2]any `json:"end"`
		Peak  [2]any `json:"peak"`
	}
	type digestedSeries struct {
		seriesView
		Deviation *deviation `json:"deviation,omitempty"`
	}
	short := struct {
		*promqlOut
		Series []digestedSeries `json:"series"`
	}{promqlOut: v, Series: make([]digestedSeries, len(v.Series))}
	for i, series := range v.Series {
		view := &short.Series[i]
		view.seriesView = series
		values := make([]float64, 0, len(series.Samples))
		for _, sample := range series.Samples {
			if value, ok := sample[1].(float64); ok {
				values = append(values, value)
			}
		}
		if len(values) == 0 {
			continue
		}
		slices.Sort(values)
		mid := len(values) / 2
		median := values[mid]
		if len(values)%2 == 0 {
			median = (values[mid-1] + median) / 2
		}
		limit := 0.0
		if median != 0 {
			limit = math.Abs(median) * t.verdicts.MetricDeviation
		}

		low, high, start, end, peak := -1, -1, -1, -1, -1
		var peakDistance float64
		for j, sample := range series.Samples {
			value, ok := sample[1].(float64)
			if !ok {
				continue
			}
			if low < 0 && value == values[0] {
				low = j
			}
			if high < 0 && value == values[len(values)-1] {
				high = j
			}
			if distance := math.Abs(value - median); distance > limit {
				if start < 0 {
					start = j
				}
				end = j
				if peak < 0 || distance > peakDistance {
					peak, peakDistance = j, distance
				}
			}
		}
		indexes := []int{0, len(series.Samples) - 1, low, high}
		if start >= 0 {
			indexes = append(indexes, start, end)
			view.Deviation = &deviation{
				Start: series.Samples[start],
				End:   series.Samples[end],
				Peak:  series.Samples[peak],
			}
		}
		slices.Sort(indexes)
		indexes = slices.Compact(indexes)
		indexes = indexes[:min(len(indexes), maxKeyPoints)]
		view.Samples = make([][2]any, 0, len(indexes))
		for _, j := range indexes {
			view.Samples = append(view.Samples, series.Samples[j])
		}
	}
	return short, ""
}

func (t *toolset) queryPromQL() agent.Tool {
	out := tool("query_promql", "指标", []string{"监控", "时序", "metrics", "Prometheus", "PromQL"},
		brief("要看指标随时间怎么变或某一时刻的值时用：执行 PromQL，返回各序列的统计值和抽样点。", agent.RoleAssistant, agent.RoleInvestigation),
		"当前服务错误率排行必须用 get_service_overview 的 top_error_rate，不能混算全部 span 或仅按服务名跨域聚合。用户明确指定的原始 PromQL 按原式执行。"+
			"查服务或主机的 Prometheus 指标趋势和瞬时值，如 CPU、内存、请求量、错误率、延迟。指标名或标签不明时先用 get_metric_capabilities。count by 等可发现指标，判断取值要查原始序列。"+
			"范围结果带实际查询窗 window 和序列总数，最多详列 10 条，各含标签、点数、首末值、最小、最大、平均值和最多 30 个带时间的均匀抽样点。"+
			"状态序列（如 0/1）的 changes 给出每次变化前后的相邻有效点，断开用 null。超 20 处保留首尾各 10 处，「…」标省略数量，需要时缩窗重查。用相邻样本界定状态起止。",
		promqlSchema, t.runPromQL)
	out.Digest = digestOf(t.verdicts, t.digestPromQL)
	return out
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
	// A complete interval is authoritative even when the model echoes a rounded lookback.
	if a.Start != "" && a.End != "" {
		a.LookbackMinutes = nil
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

	queryWindow := win.out()
	seriesTotal, seriesShown := len(resp.Items), 0
	out := promqlOut{
		Source:      resp.Source,
		Mode:        "range",
		Query:       query,
		Window:      &queryWindow,
		StepSeconds: &resp.Step,
		SeriesTotal: &seriesTotal,
		SeriesShown: &seriesShown,
		Series:      []seriesView{},
		Warnings:    resp.Warnings,
	}
	if len(resp.Items) == 0 {
		out.Note = "这段时间内该查询没有返回序列。可能是指标名或标签不存在、这个时间段没有采集到数据，或标签过滤过严；这里无法区分，需要换条件再查。"
		if t.verdicts.Off {
			return win.withSpan(result(out, summaryNoData))
		}
		return win.withSpan(concluded(out, summaryNoData, noDataConclusion("query_promql", quoted(query), t.span(win), cmp.Or(singleLine(resp.Source), "Prometheus"),
			"没有返回任何序列", "可能是指标名或标签不对、这段时间没有采集到，或过滤过严，需要换条件再查。")))
	}
	var latestMax *float64
	var targets []agent.Target
	for i, item := range resp.Items {
		targets = appendTarget(targets, item.Labels)
		view := t.describeSeries(item.Labels, item.Points, resp.Step, win)
		if view.lastValue != nil && (latestMax == nil || *view.lastValue > *latestMax) {
			latestMax = view.lastValue
		}
		if i < maxSeriesShown {
			out.Series = append(out.Series, view.seriesView)
		}
	}
	seriesShown = len(out.Series)
	out.OmittedSeries = seriesTotal - seriesShown
	finish := win.withTargets(promQLTargets(query, targets))
	summary := fmt.Sprintf("%d 条序列", len(resp.Items))
	switch {
	case latestMax == nil:
		summary += "，没有有效数值"
		res, err := finish(result(out, summary))
		res.Observation = agent.ObservationNoData
		return res, err
	case len(resp.Items) == 1:
		summary += "，最新值 " + fmt.Sprint(number(*latestMax))
	default:
		summary += "，最新值最大 " + fmt.Sprint(number(*latestMax))
	}
	if found, ok := t.steadyRange(query, win, resp.Step, resp.Items, resp.Warnings); ok {
		return finish(concluded(out, summary, steadyConclusion("query_promql", quoted(query), t.span(win), cmp.Or(singleLine(resp.Source), "Prometheus"), found)))
	}
	return finish(result(out, summary))
}

// promQLTargets falls back to the query's vector selectors only when the nonempty response
// carries no object labels.
func promQLTargets(query string, targets []agent.Target) []agent.Target {
	if len(targets) != 0 {
		return targets
	}
	expr, err := parser.ParseExpr(query)
	if err != nil {
		return nil
	}
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if selector, ok := node.(*parser.VectorSelector); ok {
			targets = append(targets, selectorTargets(selector.LabelMatchers)...)
		}
		return nil
	})
	return targets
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
	Labels          map[string]string `json:"labels"`
	Points          int               `json:"points"`
	NullPoints      int               `json:"null_points,omitempty"`
	First           any               `json:"first,omitempty"`
	Last            any               `json:"last,omitempty"`
	Min             any               `json:"min,omitempty"`
	Max             any               `json:"max,omitempty"`
	Avg             any               `json:"avg,omitempty"`
	Samples         [][2]any          `json:"samples,omitempty"`
	Changes         [][2]any          `json:"changes,omitempty"`
	DataGaps        []seriesGap       `json:"data_gaps,omitempty"`
	OmittedDataGaps int               `json:"omitted_data_gaps,omitempty"`
}

// Start and End are the first and last missing evaluation timestamps, inclusive.
type seriesGap struct {
	Start      string  `json:"start"`
	End        string  `json:"end"`
	NextSample *[2]any `json:"next_sample,omitempty"`
}

type describedSeries struct {
	seriesView
	lastValue *float64
}

func (t *toolset) describeSeries(labels map[string]string, points [][2]*float64, step int, win window) describedSeries {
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
	stepMS := float64(step) * 1000
	if step > 0 {
		next := float64(win.start.UnixMilli())
		last := next + math.Floor((float64(win.end.UnixMilli())-next)/stepMS)*stepMS
		for _, s := range valid {
			if s.ms-next >= stepMS {
				view.DataGaps = append(view.DataGaps, seriesGap{
					Start: t.formatMillis(next), End: t.formatMillis(s.ms - stepMS),
					NextSample: &[2]any{t.formatMillis(s.ms), number(s.value)},
				})
			}
			next = s.ms + stepMS
		}
		if next <= last {
			view.DataGaps = append(view.DataGaps, seriesGap{Start: t.formatMillis(next), End: t.formatMillis(last)})
		}
		const maxDataGaps = 10
		if len(view.DataGaps) > maxDataGaps {
			view.OmittedDataGaps = len(view.DataGaps) - maxDataGaps
			view.DataGaps = append(view.DataGaps[:maxDataGaps/2], view.DataGaps[len(view.DataGaps)-maxDataGaps/2:]...)
		}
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
	gap := func(prev, next sample) bool {
		return next.index > prev.index+1 || (step > 0 && next.ms-prev.ms > 1.5*stepMS)
	}
	gapTime := func(prev, next sample) string {
		ms := prev.ms + stepMS
		if missingMS := points[prev.index+1][0]; next.index > prev.index+1 && missingMS != nil {
			ms = *missingMS
		}
		return t.formatMillis(ms)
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
			described.Changes = append(described.Changes, [2]any{gapTime(prev, next), nil})
		}
		described.Changes = append(described.Changes, [2]any{t.formatMillis(next.ms), next.value})
	}
	first, last := valid[0].value, valid[len(valid)-1].value
	described.First, described.Last = number(first), number(last)
	described.Min, described.Max, described.Avg = number(lo), number(hi), number(sum/float64(len(valid)))
	sampleLimit := maxSamplesShown
	if view.OmittedDataGaps > 0 {
		// Beyond the gap summary limit, retain a break for each affected interval between
		// sampled values, within the existing sample budget.
		sampleLimit = (maxSamplesShown + 1) / 2
	}
	previous := -1
	for _, i := range sampleIndexes(len(valid), sampleLimit) {
		if view.OmittedDataGaps > 0 && previous >= 0 {
			for j := previous + 1; j <= i; j++ {
				if gap(valid[j-1], valid[j]) {
					described.Samples = append(described.Samples, [2]any{gapTime(valid[j-1], valid[j]), nil})
					break
				}
			}
		}
		described.Samples = append(described.Samples, [2]any{t.formatMillis(valid[i].ms), number(valid[i].value)})
		previous = i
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
	win := window{start: at, end: at}
	total, shown := len(resp.Items), 0
	out := promqlOut{
		Source:   resp.Source,
		Mode:     "instant",
		Query:    query,
		At:       at.Format(time.RFC3339),
		Total:    &total,
		Shown:    &shown,
		Items:    []promqlItem{},
		Warnings: resp.Warnings,
	}
	if len(resp.Items) == 0 {
		out.Note = "这个时刻该查询没有返回数据。可能是指标名或标签不存在、该时刻附近没有采集到数据，或标签过滤过严；这里无法区分。"
		if t.verdicts.Off {
			return win.withSpan(result(out, summaryNoData))
		}
		return win.withSpan(concluded(out, summaryNoData, fmt.Sprintf("query_promql：%s 在 %s（%s，即时查询）无数据：没有返回任何结果。没有数据不等于没有问题：可能是指标名或标签不对、该时刻附近没有采集到，或过滤过严，需要换条件再查。",
			quoted(query), at.In(t.location()).Format("2006-01-02 15:04:05 -07:00"), cmp.Or(singleLine(resp.Source), "Prometheus"))))
	}
	var latestMax *float64
	var targets []agent.Target
	for i, it := range resp.Items {
		targets = appendTarget(targets, it.Labels)
		if it.Value != nil && (latestMax == nil || *it.Value > *latestMax) {
			latestMax = it.Value
		}
		if i < maxInstantShown {
			labels := it.Labels
			if labels == nil {
				labels = map[string]string{}
			}
			out.Items = append(out.Items, promqlItem{labels, t.formatMillis(float64(it.Time)), numberPtr(it.Value)})
		}
	}
	shown = len(out.Items)
	out.Omitted = total - shown
	summary := fmt.Sprintf("%d 条结果", total)
	if latestMax != nil {
		summary += "，最大值 " + fmt.Sprint(number(*latestMax))
	}
	return win.withTargets(promQLTargets(query, targets))(result(out, summary))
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

package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/telemetry"
)

const (
	firingWindowsLimit    = 50
	bundledEvaluationStep = 15 * time.Second // deploy/config/prometheus.yml
	maxPointsPerQuery     = 11000
	maxQueriesPerSignal   = 8
)

// BacktestRequest validates a custom or anomaly alert rule candidate and evaluates it over Prometheus history.
type BacktestRequest struct {
	Kind   string          `json:"kind"`   // "custom" | "anomaly"
	Window string          `json:"window"` // "6h" | "24h" | "7d" (default "24h")
	Rule   json.RawMessage `json:"rule"`
}

// BacktestFiringWindow is one continuous period during the backtest where the alert would have fired.
type BacktestFiringWindow struct {
	Start           time.Time         `json:"start"`
	End             time.Time         `json:"end"`
	DurationSeconds int64             `json:"duration_seconds"`
	Peak            *float64          `json:"peak"` // null when the maximum is not a finite number
	Labels          map[string]string `json:"labels"`
}

// BacktestResult is returned by POST /api/v1/alert-rules/backtest.
type BacktestResult struct {
	Valid                       bool                   `json:"valid"`
	Issues                      []string               `json:"issues"`
	GeneratedPromQL             string                 `json:"generated_promql"`
	RecordingRules              []string               `json:"recording_rules,omitempty"`
	Window                      string                 `json:"window"`
	EvaluationIntervalSeconds   float64                `json:"evaluation_interval_seconds,omitempty"`
	EvaluationIntervalEstimated bool                   `json:"evaluation_interval_estimated"`
	PrometheusAvailable         bool                   `json:"prometheus_available"`
	PrometheusUnavailable       bool                   `json:"prometheus_unavailable,omitempty"`
	FiringCount                 int                    `json:"firing_count"`
	ShortBurstCount             int                    `json:"short_burst_count"`
	FiringWindowsLimit          int                    `json:"firing_windows_limit"`
	FiringWindowsTruncated      bool                   `json:"firing_windows_truncated"`
	EvaluatedPoints             int                    `json:"evaluated_points"`
	UnknownPoints               int                    `json:"unknown_points"`
	WarmupPoints                int                    `json:"warmup_points"` // subset of unknown_points
	LeftBoundaryUnknownCount    int                    `json:"left_boundary_unknown_count,omitempty"`
	FiringWindows               []BacktestFiringWindow `json:"firing_windows"`
	SeriesCount                 int                    `json:"series_count"`
	CardinalityRisk             string                 `json:"cardinality_risk"` // "low" | "medium" | "high"
	NoiseGrade                  string                 `json:"noise_grade"`      // "low" | "medium" | "high" | "unknown"
	Summary                     string                 `json:"summary"`
}

type customRuleDraft struct {
	Name        string            `json:"name"`
	Expr        string            `json:"expr"`
	For         string            `json:"for"`
	Severity    string            `json:"severity"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Summary     string            `json:"summary,omitempty"`
	Description string            `json:"description,omitempty"`
	Group       string            `json:"group,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
}

func (s *Service) backtestHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req BacktestRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res := s.Backtest(r.Context(), req)
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func parseBacktestWindow(raw string) (label string, dur time.Duration, step time.Duration, ok bool) {
	switch strings.TrimSpace(raw) {
	case "", "24h":
		return "24h", 24 * time.Hour, bundledEvaluationStep, true
	case "6h":
		return "6h", 6 * time.Hour, bundledEvaluationStep, true
	case "7d":
		return "7d", 7 * 24 * time.Hour, bundledEvaluationStep, true
	default:
		return raw, 0, 0, false
	}
}

// Backtest validates a custom or anomaly rule and evaluates it over Prometheus history.
func (s *Service) Backtest(ctx context.Context, req BacktestRequest) BacktestResult {
	winLabel, winDur, step, winOK := parseBacktestWindow(req.Window)
	res := BacktestResult{
		Issues:             []string{},
		Window:             winLabel,
		FiringWindows:      []BacktestFiringWindow{},
		FiringWindowsLimit: firingWindowsLimit,
		CardinalityRisk:    "low",
		NoiseGrade:         "unknown",
	}
	if !winOK {
		res.Issues = append(res.Issues, "window 仅支持 6h、24h 或 7d")
		res.Summary = "回测窗口参数不合法"
		return res
	}
	kind := strings.TrimSpace(strings.ToLower(req.Kind))
	if kind == "" {
		kind = "custom"
	}

	switch kind {
	case "custom":
		return s.backtestCustom(ctx, req.Rule, res, winDur, step)
	case "anomaly":
		return s.backtestAnomaly(ctx, req.Rule, res, winDur)
	default:
		res.Issues = append(res.Issues, "kind 必须是 custom 或 anomaly")
		res.Summary = "不支持的规则类型"
		return res
	}
}

func (s *Service) backtestCustom(ctx context.Context, raw json.RawMessage, res BacktestResult, winDur, step time.Duration) BacktestResult {
	var draft customRuleDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		res.Issues = append(res.Issues, "规则 JSON 解析失败："+err.Error())
		res.Summary = "规则结构无效"
		return res
	}
	if draft.Severity == "" {
		draft.Severity = "warning"
	}
	summary := draft.Summary
	if summary == "" && draft.Annotations != nil {
		summary = draft.Annotations["summary"]
	}
	description := draft.Description
	if description == "" && draft.Annotations != nil {
		description = draft.Annotations["description"]
	}
	in := Input{
		Name:        strings.TrimSpace(draft.Name),
		Expr:        strings.TrimSpace(draft.Expr),
		For:         strings.TrimSpace(draft.For),
		Severity:    strings.TrimSpace(draft.Severity),
		Labels:      draft.Labels,
		Summary:     summary,
		Description: description,
	}
	spec, problem := validate(in)
	var rule rulefmt.Rule
	if problem != nil {
		res.Issues = append(res.Issues, problem.Message)
	} else if _, group, err := renderRules([]ruleSpec{spec}); err != nil {
		res.Issues = append(res.Issues, err.Error())
	} else {
		rule = group.Rules[0]
	}
	res.GeneratedPromQL = spec.Expr
	if len(res.Issues) > 0 {
		res.Summary = "规则校验未通过：" + strings.Join(res.Issues, "；")
		return res
	}
	res.Valid = true
	forDur := time.Duration(rule.For)
	labels, issue := customReplayLabels(rule)
	if issue != "" {
		res.Issues = append(res.Issues, issue)
		res.Summary = issue
		return res
	}

	ctx, cancel := context.WithTimeout(ctx, promQueryTimeout)
	defer cancel()
	liveStep := s.customEvaluationStep(ctx)
	if liveStep > 0 {
		step = liveStep
	}
	res.EvaluationIntervalSeconds = step.Seconds()
	res.EvaluationIntervalEstimated = liveStep == 0
	span := backtestRange(winDur, step)
	expr, _ := parser.ParseExpr(spec.Expr) // validate already checked this exact expression.
	query, markMisses := customBacktestQuery(expr)
	labels.markMisses = markMisses
	series, available, errMsg := s.promQueryRange(ctx, query, span.withPending(forDur), &labels)
	if !available {
		res.PrometheusAvailable = false
		res.PrometheusUnavailable = true
		res.NoiseGrade = "unknown"
		if errMsg != "" {
			res.Summary = "规则语法校验通过，但无法从 Prometheus 拉取历史样本：" + errMsg
		} else {
			res.Summary = "规则语法校验通过，但未配置或无法连接 Prometheus，暂无法评估历史触发情况"
		}
		return res
	}

	res.PrometheusAvailable = true
	report := res
	for _, ps := range series {
		if !report.evaluateCustomSeries(ps, span, forDur, labels.fromValue) {
			res.Summary = "应用规则标签后，同一时刻出现重复的告警标签集，无法评估历史触发情况"
			res.Issues = append(res.Issues, res.Summary)
			return res
		}
	}
	report.summarize("自定义规则", winDur)
	if liveStep == 0 {
		report.Summary += fmt.Sprintf("未取得规则组评估间隔，按内置配置 %s 估算。", step)
	}
	return report
}

// The report duration must not change the rule's cadence. A ten-minute
// display bucket, for example, can hide a recovery inside a two-minute hold.
func (s *Service) customEvaluationStep(ctx context.Context) time.Duration {
	reader, ok := s.rules.(interface {
		AlertRuleFields(context.Context) ([]telemetry.RuleGroupFields, error)
	})
	if !ok {
		return 0
	}
	groups, err := reader.AlertRuleFields(ctx)
	if err != nil {
		return 0
	}
	for _, g := range groups {
		if g.Name == groupName && g.Interval != nil && *g.Interval >= 0.001 && *g.Interval <= 86400 {
			return time.Duration(math.Round(*g.Interval*1000)) * time.Millisecond
		}
	}
	return 0
}

type promSample struct {
	ts   time.Time
	val  float64
	miss bool
}

type promSeries struct {
	labels  map[string]string
	samples []promSample
}

// Only expand direct references whose values are available from the original
// query result. In particular, replay must never run a template's query.
var replayVariable = regexp.MustCompile(`^\{\{\s*\$(?:value|labels\.([a-zA-Z_][a-zA-Z0-9_]*))\s*\}\}$`)

type replayLabels struct {
	fixed, fromLabel map[string]string
	fromValue        []string
	markMisses       bool
}

func customReplayLabels(rule rulefmt.Rule) (replayLabels, string) {
	l := replayLabels{fixed: map[string]string{"alertname": rule.Alert}, fromLabel: map[string]string{}}
	for name, value := range rule.Labels {
		if !strings.Contains(value, "{{") {
			l.fixed[name] = value
			continue
		}
		m := replayVariable.FindStringSubmatch(value)
		if m == nil {
			return l, fmt.Sprintf("标签 %q 的模板无法在回测中展开，无法评估历史触发情况", name)
		}
		if m[1] == "" {
			l.fromValue = append(l.fromValue, name)
			l.fixed[name] = "" // Discard the input label before grouping by the sample value.
		} else {
			l.fromLabel[name] = m[1]
		}
	}
	return l, ""
}

func (l replayLabels) apply(metric map[string]string) map[string]string {
	labels := make(map[string]string, len(metric)+len(l.fixed))
	maps.Copy(labels, metric)
	delete(labels, string(model.MetricNameLabel))
	maps.Copy(labels, l.fixed)
	for name, source := range l.fromLabel {
		labels[name] = metric[source]
	}
	for name, value := range labels {
		if value == "" {
			delete(labels, name)
		}
	}
	return labels
}

type evaluationRange struct {
	start, end time.Time
	step       time.Duration
}

func backtestRange(duration, step time.Duration) evaluationRange {
	end := time.Now().UTC().Truncate(step)
	return evaluationRange{start: end.Add(-duration.Truncate(step)), end: end, step: step}
}

// The preceding evaluation and its whole hold distinguish a new firing at
// the left edge from an episode that had already reached firing earlier.
func (r evaluationRange) withPending(hold time.Duration) evaluationRange {
	r.start = r.start.Add(-hold).Add(-r.step)
	if rem := hold % r.step; rem != 0 {
		r.start = r.start.Add(-(r.step - rem))
	}
	return r
}

const missLabel = "__picus_backtest_miss__"

// PromQL comparisons normally filter false values. Keep them in a distinct
// vector so a measured false, a matching value of zero and absent input
// remain distinguishable. Other expressions retain
// Prometheus alert semantics: any returned sample counts as a match.
func customBacktestQuery(expr parser.Expr) (string, bool) {
	for {
		p, ok := expr.(*parser.ParenExpr)
		if !ok {
			break
		}
		expr = p.Expr
	}
	comparison, ok := expr.(*parser.BinaryExpr)
	if !ok || !comparison.Op.IsComparisonOperator() || comparison.ReturnBool {
		return expr.String(), false
	}
	observed := *comparison
	observed.ReturnBool = true
	return fmt.Sprintf(`(%s) or label_replace(((%s) == 0), %q, "1", "", "")`, comparison, &observed, missLabel), true
}

func (s *Service) promQueryRange(ctx context.Context, expr string, span evaluationRange, custom *replayLabels) ([]promSeries, bool, string) {
	source := s.prometheusSource()
	if strings.TrimSpace(source.URL) == "" {
		return nil, false, ""
	}
	// Both endpoints are inclusive. Do not silently downsample when exact
	// evaluation would exceed the per-signal request budget.
	if span.end.Sub(span.start)/span.step+1 > maxQueriesPerSignal*maxPointsPerQuery {
		return nil, false, fmt.Sprintf("按 %s 评估会超过回测查询上限，请缩短回测窗口", span.step)
	}
	unixSeconds := func(t time.Time) string {
		return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', -1, 64)
	}
	var out []promSeries
	indices := map[string]int{}
	for start := span.start; !start.After(span.end); {
		end := start.Add((maxPointsPerQuery - 1) * span.step)
		if end.After(span.end) {
			end = span.end
		}
		params := url.Values{
			"query": {expr},
			"start": {unixSeconds(start)},
			"end":   {unixSeconds(end)},
			"step":  {strconv.FormatFloat(span.step.Seconds(), 'f', -1, 64)},
		}
		var resp struct {
			Status string `json:"status"`
			Error  string `json:"error"`
			Data   struct {
				ResultType string `json:"resultType"`
				Result     []struct {
					Metric map[string]string `json:"metric"`
					Values [][]any           `json:"values"`
				} `json:"result"`
			} `json:"data"`
		}
		if err := s.promGetJSON(ctx, source, "/api/v1/query_range", params, &resp); err != nil {
			return nil, false, err.Error()
		}
		if resp.Status != "success" {
			return nil, false, resp.Error
		}
		if resp.Data.ResultType != "matrix" {
			return nil, false, "Prometheus 未返回时间序列矩阵"
		}
		for _, r := range resp.Data.Result {
			var miss bool
			if custom != nil {
				if custom.markMisses {
					miss = r.Metric[missLabel] == "1"
					delete(r.Metric, missLabel)
				}
				r.Metric = custom.apply(r.Metric)
			} else {
				delete(r.Metric, string(model.MetricNameLabel))
			}
			key := seriesKey(r.Metric)
			idx, exists := indices[key]
			if !exists {
				idx = len(out)
				indices[key] = idx
				out = append(out, promSeries{labels: r.Metric, samples: make([]promSample, 0, len(r.Values))})
			}
			ps := &out[idx]
			for _, pair := range r.Values {
				if len(pair) != 2 {
					continue
				}
				tsNum, ok1 := pair[0].(float64)
				valStr, ok2 := pair[1].(string)
				if !ok1 || !ok2 {
					continue
				}
				v, err := strconv.ParseFloat(valStr, 64)
				// Alert samples match by presence. Anomaly detectors need
				// finite inputs for their rolling statistics.
				if err != nil || (custom == nil && (math.IsNaN(v) || math.IsInf(v, 0))) {
					continue
				}
				at := time.UnixMilli(int64(math.Round(tsNum * 1000))).UTC()
				if at.Before(start) || at.After(end) || at.Sub(start)%span.step != 0 {
					continue
				}
				ps.samples = append(ps.samples, promSample{ts: at, val: v, miss: miss})
			}
		}
		start = end.Add(span.step)
	}
	for i := range out {
		slices.SortFunc(out[i].samples, func(a, b promSample) int { return a.ts.Compare(b.ts) })
		if custom != nil {
			continue // Check duplicates only after expanding $value and excluding comparison misses.
		}
		for j := 1; j < len(out[i].samples); j++ {
			if out[i].samples[j-1].ts.Equal(out[i].samples[j].ts) {
				return nil, false, "同一告警标签在同一时刻存在重复样本"
			}
		}
	}
	return out, true, ""
}

func seriesKey(labels map[string]string) string {
	b, _ := json.Marshal(labels)
	return string(b)
}

// A synthetic comparison miss is evidence of coverage, never an alert. Two
// matches are an evaluation error only if their expanded labels also agree.
func (res *BacktestResult) evaluateCustomSeries(ps promSeries, span evaluationRange, hold time.Duration, valueLabels []string) bool {
	if len(valueLabels) == 0 {
		samples := ps.samples[:0]
		for _, s := range ps.samples {
			if n := len(samples); n > 0 && samples[n-1].ts.Equal(s.ts) {
				if s.miss {
					continue
				}
				if !samples[n-1].miss {
					return false
				}
				samples[n-1] = s
				continue
			}
			samples = append(samples, s)
		}
		ps.samples = samples
		res.evaluateSeries(ps, span, hold, nil)
		return true
	}

	// Split state by the displayed value, but count observation coverage
	// once per evaluation. A changing label does not create missing data.
	byValue := map[string][]promSample{}
	observed := 0
	var previous, current time.Time
	for _, s := range ps.samples {
		if !s.ts.Equal(current) {
			previous, current = current, s.ts
			if !current.Before(span.start) {
				observed++
			}
		}
		if s.miss {
			continue
		}
		value := strconv.FormatFloat(s.val, 'g', -1, 64)
		samples := byValue[value]
		if len(samples) > 0 && samples[len(samples)-1].ts.Equal(s.ts) {
			return false
		}
		// A different observed value immediately before this identity
		// appeared also establishes a known reset at the report boundary.
		if !current.After(span.start) && current.Sub(previous) == span.step &&
			(len(samples) == 0 || !samples[len(samples)-1].ts.Equal(previous)) {
			samples = append(samples, promSample{ts: previous, miss: true})
		}
		byValue[value] = append(samples, s)
	}
	evaluated, unknown, count := res.EvaluatedPoints, res.UnknownPoints, res.SeriesCount
	for value, samples := range byValue {
		labels := maps.Clone(ps.labels)
		for _, name := range valueLabels {
			labels[name] = value
		}
		res.evaluateSeries(promSeries{labels: labels, samples: samples}, span, hold, nil)
	}
	res.EvaluatedPoints, res.UnknownPoints = evaluated, unknown
	if observed > 0 {
		res.SeriesCount = max(res.SeriesCount, count+1) // Includes a series with only measured misses.
		res.EvaluatedPoints += observed
		res.UnknownPoints += int(span.end.Sub(span.start)/span.step) + 1 - observed
	}
	return true
}

// Count a firing only in the report containing its first firing evaluation.
// Prelude evaluations establish state without joining the report's statistics.
func (res *BacktestResult) evaluateSeries(ps promSeries, span evaluationRange, hold time.Duration, detector *anomalyDetector) {
	var since, prev time.Time
	var firing BacktestFiringWindow
	var peak float64
	flush := func() {
		if !firing.Start.IsZero() && !firing.Start.Before(span.start) {
			if !math.IsNaN(peak) && !math.IsInf(peak, 0) {
				value := peak
				firing.Peak = &value
			}
			firing.DurationSeconds = int64(max(firing.End.Sub(firing.Start), span.step).Seconds())
			res.recordFiring(firing)
		}
		since = time.Time{}
		firing = BacktestFiringWindow{}
	}
	// A gap always interrupts pending. Once a growth alert fires, the
	// production present_over_time guard holds the episode while the last
	// value is strictly inside the lookback, without inventing observations.
	advanceMissing := func(until time.Time) {
		if prev.IsZero() || !until.After(prev) {
			return
		}
		if firing.Start.IsZero() || detector == nil || detector.profile.Growth == nil {
			flush()
			return
		}
		lastHeld := prev.Add((time.Duration(detector.profile.Growth.MaxGap) - time.Nanosecond).Truncate(span.step))
		if until.After(lastHeld) {
			firing.End = lastHeld
			flush()
		} else {
			firing.End = until
		}
	}
	from := span.withPending(hold).start
	var observed, boundaryKnown bool
	evaluated := 0
	for _, sample := range ps.samples {
		if sample.ts.Before(from) || sample.ts.After(span.end) {
			continue
		}
		if !prev.IsZero() && sample.ts.Sub(prev) != span.step {
			advanceMissing(sample.ts.Add(-span.step))
			boundaryKnown = !firing.Start.IsZero()
		}
		prev = sample.ts
		match, known := !sample.miss, true
		if detector != nil {
			match, known = detector.evaluate(sample, since.IsZero(), !firing.Start.IsZero())
		}
		if !sample.ts.Before(span.start) {
			observed = true
			if known {
				evaluated++
			} else if detector.warming {
				res.WarmupPoints++
			}
			if sample.ts.Equal(span.start) && known && match && !boundaryKnown {
				res.LeftBoundaryUnknownCount++
			}
		}
		if !known || !match {
			boundaryKnown = known
			flush()
			continue
		}
		if since.IsZero() {
			since = sample.ts
		}
		if sample.ts.Sub(since) < hold {
			continue
		}
		if firing.Start.IsZero() {
			firing = BacktestFiringWindow{Start: sample.ts, Labels: ps.labels}
			peak = sample.val
		}
		boundaryKnown = true
		firing.End = sample.ts
		peak = max(peak, sample.val)
	}
	advanceMissing(span.end)
	flush()
	if observed {
		res.SeriesCount++
		res.EvaluatedPoints += evaluated
		res.UnknownPoints += int(span.end.Sub(span.start)/span.step) + 1 - evaluated
	}
}

// Accumulate over the entire replay, retaining only the most recent details.
func (res *BacktestResult) recordFiring(w BacktestFiringWindow) {
	res.FiringCount++
	if w.DurationSeconds < 180 {
		res.ShortBurstCount++
	}
	res.FiringWindowsTruncated = res.FiringCount > firingWindowsLimit
	pos, _ := slices.BinarySearchFunc(res.FiringWindows, w, func(a, b BacktestFiringWindow) int {
		return b.Start.Compare(a.Start)
	})
	if pos >= firingWindowsLimit {
		return
	}
	if len(res.FiringWindows) == firingWindowsLimit {
		res.FiringWindows = res.FiringWindows[:firingWindowsLimit-1]
	}
	res.FiringWindows = slices.Insert(res.FiringWindows, pos, w)
}

func (res *BacktestResult) summarize(label string, winDur time.Duration) {
	res.PrometheusAvailable = true
	res.CardinalityRisk = classifyCardinality(res.SeriesCount)
	res.NoiseGrade = "unknown"
	if res.EvaluatedPoints == 0 {
		res.Summary = fmt.Sprintf("%s校验通过：过去 %s 内无可判定的评估点，无法评估历史触发情况。", label, res.Window)
		if res.WarmupPoints > 0 {
			res.Summary += fmt.Sprintf("有 %d 个评估点预热不足。", res.WarmupPoints)
		}
		return
	}
	res.NoiseGrade = classifyNoise(res.FiringCount, res.ShortBurstCount, winDur)
	res.Summary = formatBacktestSummary(*res, label)
	if res.UnknownPoints > 0 {
		res.Summary += fmt.Sprintf("另有 %d 个评估点未知，其中 %d 个预热不足。", res.UnknownPoints, res.WarmupPoints)
	}
	if res.LeftBoundaryUnknownCount > 0 {
		res.Summary += fmt.Sprintf("有 %d 条序列缺少窗口开始前的完整状态，按可见样本估算。", res.LeftBoundaryUnknownCount)
	}
	if res.FiringWindowsTruncated {
		res.Summary += fmt.Sprintf("仅返回最近 %d 条明细。", firingWindowsLimit)
	}
}

func classifyCardinality(seriesCount int) string {
	switch {
	case seriesCount >= 100:
		return "high"
	case seriesCount >= 25:
		return "medium"
	default:
		return "low"
	}
}

func classifyNoise(count, shortBursts int, winDur time.Duration) string {
	days := winDur.Hours() / 24.0
	if days <= 0 {
		days = 1
	}
	perDay := float64(count) / days
	switch {
	case perDay >= 6 || (count >= 4 && shortBursts*2 >= count):
		return "high"
	case perDay >= 2:
		return "medium"
	default:
		return "low"
	}
}

func formatBacktestSummary(res BacktestResult, label string) string {
	if res.FiringCount == 0 {
		return fmt.Sprintf("%s校验通过：过去 %s 内覆盖 %d 条时间序列，可判定的样本中未见告警触发（噪声评级：%s，基数风险：%s）。",
			label, res.Window, res.SeriesCount, res.NoiseGrade, res.CardinalityRisk)
	}
	return fmt.Sprintf("%s校验通过：过去 %s 内覆盖 %d 条时间序列，预计触发 %d 次告警（噪声评级：%s，基数风险：%s）。",
		label, res.Window, res.SeriesCount, res.FiringCount, res.NoiseGrade, res.CardinalityRisk)
}

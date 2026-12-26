package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/anomaly"
)

type anomalyGrowthDraft struct {
	Window             string   `json:"window,omitempty"`
	StartWindow        string   `json:"start_window,omitempty"`
	DayWindow          string   `json:"day_window,omitempty"`
	MaxGap             string   `json:"max_gap,omitempty"`
	CheckpointLookback string   `json:"checkpoint_lookback,omitempty"`
	MinRiseRatio       *float64 `json:"min_rise_ratio,omitempty"`
}

type anomalyVolumeDraft struct {
	Expr string  `json:"expr"`
	Min  float64 `json:"min"`
}

type anomalySourceDraft struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

type anomalyDetectDraft struct {
	For            string   `json:"for,omitempty"`
	Ratio          *float64 `json:"ratio,omitempty"`
	AbsoluteMin    *float64 `json:"absolute_min,omitempty"`
	NewNormalAfter string   `json:"new_normal_after,omitempty"`
}

type anomalyRuleDraft struct {
	Name           string              `json:"name"`
	Title          string              `json:"title"`
	Category       string              `json:"category"`
	Form           string              `json:"form"`
	Family         string              `json:"family,omitempty"`
	Source         *anomalySourceDraft `json:"source,omitempty"`
	Signal         json.RawMessage     `json:"signal"` // string expr OR {expr, by, unit}
	By             []string            `json:"by,omitempty"`
	Unit           string              `json:"unit,omitempty"`
	Enabled        *bool               `json:"enabled,omitempty"`
	Mode           string              `json:"mode,omitempty"`
	Severity       string              `json:"severity,omitempty"`
	Detect         *anomalyDetectDraft `json:"detect,omitempty"`
	For            string              `json:"for,omitempty"`
	Ratio          *float64            `json:"ratio,omitempty"`
	AbsoluteMin    *float64            `json:"absolute_min,omitempty"`
	BaselineWindow string              `json:"baseline_window,omitempty"`
	Weekly         *bool               `json:"weekly,omitempty"`
	Volume         *anomalyVolumeDraft `json:"volume,omitempty"`
	Growth         *anomalyGrowthDraft `json:"growth,omitempty"`
	Summary        string              `json:"summary,omitempty"`
	Description    string              `json:"description,omitempty"`
}

func (s *Service) backtestAnomaly(ctx context.Context, raw json.RawMessage, res BacktestResult, winDur time.Duration) BacktestResult {
	var draft anomalyRuleDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		res.Issues = append(res.Issues, "异常规则 JSON 解析失败："+err.Error())
		res.Summary = "异常规则结构无效"
		return res
	}

	resolved, issues := buildAndValidateAnomalyDraft(draft)
	if len(issues) > 0 {
		res.Issues = issues
		res.Summary = "异常规则校验未通过：" + strings.Join(issues, "；")
		return res
	}

	pack := &anomaly.Pack{
		Profiles: map[anomaly.Category]anomaly.Profile{resolved.Profile.Category: resolved.Profile},
		Rules:    []anomaly.Resolved{resolved},
	}
	// Compile disabled drafts for the hypothetical replay as well. Only the
	// local pack changes, never the rule's persisted Enabled setting.
	pack.Rules[0].Enabled = true
	group, err := anomaly.Generate(pack)
	if err != nil {
		res.Issues = append(res.Issues, err.Error())
		res.Summary = "异常规则编译失败：" + err.Error()
		return res
	}
	for _, r := range group.Rules {
		if r.Record != "" {
			res.RecordingRules = append(res.RecordingRules, fmt.Sprintf("%s: %s", r.Record, r.Expr))
		} else if r.Alert != "" {
			res.GeneratedPromQL = r.Expr
		}
	}
	res.Valid = true

	// Use the same resolved profile and evaluation cadence as the generated group.
	// Prelude samples feed the recording windows but are never counted as firings.
	span := backtestRange(winDur, time.Duration(group.Interval))
	res.EvaluationIntervalSeconds = span.step.Seconds()
	hold := time.Duration(resolved.Profile.Detect.For)
	pending := span.withPending(hold)
	history := pending
	history.start = pending.start.Add(-anomalyLookback(resolved.Profile))
	ctx, cancel := context.WithTimeout(ctx, promQueryTimeout)
	defer cancel()
	series, available, errMsg := s.promQueryRange(ctx, resolved.Rule.Signal.Expr, history, false)
	volumes := make(map[string][]promSample)
	if volume := resolved.Rule.Volume; available && volume != nil {
		var guards []promSeries
		guards, available, errMsg = s.promQueryRange(ctx, volume.Expr, pending, false)
		for _, guard := range guards {
			volumes[seriesKey(guard.labels)] = guard.samples
		}
	}
	if !available {
		res.PrometheusAvailable = false
		res.PrometheusUnavailable = true
		res.NoiseGrade = "unknown"
		if errMsg != "" {
			res.Summary = "异常规则编译校验通过，但无法从 Prometheus 拉取信号历史：" + errMsg
		} else {
			res.Summary = "异常规则编译校验通过，但未配置或无法连接 Prometheus，暂无法回测历史触发情况"
		}
		return res
	}

	for _, ps := range series {
		detector := newAnomalyDetector(resolved, ps.samples, volumes[seriesKey(ps.labels)], pending)
		res.evaluateSeries(ps, span, hold, detector)
	}
	modeLabel := "异常基线规则"
	if resolved.Rule.Category == anomaly.CategoryGrowth {
		modeLabel = "异常增长率规则"
	}
	if resolved.Shadow {
		modeLabel += "（影子模式）"
	}
	res.summarize(modeLabel, winDur)
	return res
}

func parseSignalField(draft *anomalyRuleDraft) (expr string, by []string, unit string) {
	by = draft.By
	unit = strings.TrimSpace(draft.Unit)
	trimmed := strings.TrimSpace(string(draft.Signal))
	if trimmed == "" || trimmed == "null" {
		return "", by, unit
	}
	if strings.HasPrefix(trimmed, `"`) {
		_ = json.Unmarshal(draft.Signal, &expr)
		return strings.TrimSpace(expr), by, unit
	}
	var obj struct {
		Expr string   `json:"expr"`
		By   []string `json:"by"`
		Unit string   `json:"unit"`
	}
	if err := json.Unmarshal(draft.Signal, &obj); err == nil {
		expr = strings.TrimSpace(obj.Expr)
		if len(by) == 0 && len(obj.By) > 0 {
			by = obj.By
		}
		if unit == "" && obj.Unit != "" {
			unit = strings.TrimSpace(obj.Unit)
		}
	}
	return expr, by, unit
}

// Convert the flat AI/MCP form and nested catalog form to the same persistable
// Rule first. Only the catalog resolver may apply profile defaults and overrides.
func buildAndValidateAnomalyDraft(draft anomalyRuleDraft) (anomaly.Resolved, []string) {
	expr, by, unit := parseSignalField(&draft)
	rule := anomaly.Rule{
		Name: strings.TrimSpace(draft.Name), Category: anomaly.Category(strings.TrimSpace(draft.Category)),
		Form: anomaly.Form(strings.TrimSpace(draft.Form)), Title: strings.TrimSpace(draft.Title),
		Family: strings.TrimSpace(draft.Family), Signal: anomaly.Signal{Expr: expr, By: by, Unit: unit},
		Enabled: draft.Enabled, Mode: strings.TrimSpace(draft.Mode), Severity: strings.TrimSpace(draft.Severity),
		Weekly: draft.Weekly, Summary: strings.TrimSpace(draft.Summary), Description: strings.TrimSpace(draft.Description),
	}
	if rule.Title == "" {
		rule.Title = rule.Name
	}
	if rule.Form == "" {
		rule.Form = anomaly.FormService
	}
	if rule.Mode == "" {
		rule.Mode = anomaly.ModeShadow
	}
	if rule.Enabled == nil {
		enabled := true
		rule.Enabled = &enabled
	}
	if rule.Signal.Unit == "" {
		switch rule.Category {
		case anomaly.CategoryLatency:
			rule.Signal.Unit = "seconds"
		case anomaly.CategoryErrorRate:
			rule.Signal.Unit = "ratio"
		default:
			rule.Signal.Unit = "number"
		}
	}
	if draft.Source != nil {
		rule.Source = &anomaly.Source{Kind: strings.TrimSpace(draft.Source.Kind), Name: strings.TrimSpace(draft.Source.Name)}
	}
	if draft.Volume != nil {
		rule.Volume = &anomaly.Volume{Expr: strings.TrimSpace(draft.Volume.Expr), Min: draft.Volume.Min}
	}

	// Zero means "inherit" to the catalog. An explicit zero for a required
	// positive override must not turn into an apparently successful no-op.
	var issues []string
	duration := func(field, raw string) model.Duration {
		text := strings.TrimSpace(raw)
		if text == "" {
			return 0
		}
		d, err := model.ParseDuration(text)
		if err != nil || (d == 0 && field != "detect.new_normal_after") {
			issues = append(issues, fmt.Sprintf("%s 时长无效：%s", field, text))
		}
		return d
	}
	var detect anomalyDetectDraft
	if draft.Detect != nil {
		detect = *draft.Detect
	}
	if strings.TrimSpace(draft.For) != "" {
		detect.For = draft.For
	}
	if draft.Ratio != nil {
		detect.Ratio = draft.Ratio
	}
	if draft.AbsoluteMin != nil {
		detect.AbsoluteMin = draft.AbsoluteMin
	}
	d := anomaly.Detect{For: duration("detect.for", detect.For), AbsoluteMin: detect.AbsoluteMin,
		NewNormalAfter: duration("detect.new_normal_after", detect.NewNormalAfter)}
	if detect.Ratio != nil {
		d.Ratio = *detect.Ratio
		if d.Ratio == 0 {
			issues = append(issues, "detect.ratio 不能为 0")
		}
	}
	if d != (anomaly.Detect{}) {
		rule.Detect = &d
	}
	if g := draft.Growth; g != nil {
		growth := anomaly.GrowthParams{
			Window: duration("growth.window", g.Window), StartWindow: duration("growth.start_window", g.StartWindow),
			DayWindow: duration("growth.day_window", g.DayWindow), MaxGap: duration("growth.max_gap", g.MaxGap),
			CheckpointLookback: duration("growth.checkpoint_lookback", g.CheckpointLookback),
		}
		if g.MinRiseRatio != nil {
			growth.MinRiseRatio = *g.MinRiseRatio
			if growth.MinRiseRatio == 0 {
				issues = append(issues, "growth.min_rise_ratio 不能为 0")
			}
		}
		rule.Growth = &growth
	}
	window := duration("baseline_window", draft.BaselineWindow)
	if len(issues) > 0 {
		return anomaly.Resolved{}, issues
	}
	resolved, err := anomaly.Active().ResolveRule(rule)
	if err != nil {
		return anomaly.Resolved{}, []string{err.Error()}
	}
	// Older drafts echoed the category's baseline window. It cannot be set
	// on anomaly.Rule; never simulate a value that normalization would erase.
	if window != 0 && window != resolved.Profile.Baseline.Window {
		issues = append(issues, fmt.Sprintf("baseline_window 由类别配置决定（当前 %s），单条规则不能覆盖", resolved.Profile.Baseline.Window))
	}
	if strings.TrimSpace(detect.NewNormalAfter) != "" && d.NewNormalAfter != resolved.Profile.Detect.NewNormalAfter {
		issues = append(issues, "detect.new_normal_after 不能用 0 覆盖类别配置")
	}
	return resolved, issues
}

type anomalyCatalogSource struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

type anomalyCatalogSignal struct {
	Expr string   `json:"expr"`
	By   []string `json:"by"`
	Unit string   `json:"unit"`
}

type anomalyCatalogVolume struct {
	Expr string  `json:"expr"`
	Min  float64 `json:"min"`
}

type anomalyCatalogDetect struct {
	For            string   `json:"for,omitempty"`
	Ratio          float64  `json:"ratio,omitempty"`
	AbsoluteMin    *float64 `json:"absolute_min,omitempty"`
	NewNormalAfter string   `json:"new_normal_after,omitempty"`
}

type anomalyCatalogGrowth struct {
	Window             string  `json:"window,omitempty"`
	StartWindow        string  `json:"start_window,omitempty"`
	MinRiseRatio       float64 `json:"min_rise_ratio,omitempty"`
	DayWindow          string  `json:"day_window,omitempty"`
	MaxGap             string  `json:"max_gap,omitempty"`
	CheckpointLookback string  `json:"checkpoint_lookback,omitempty"`
}

type anomalyCatalogRule struct {
	Name        string                `json:"name"`
	Category    string                `json:"category"`
	Form        string                `json:"form"`
	Title       string                `json:"title"`
	Family      string                `json:"family,omitempty"`
	Source      *anomalyCatalogSource `json:"source,omitempty"`
	Signal      anomalyCatalogSignal  `json:"signal"`
	Volume      *anomalyCatalogVolume `json:"volume,omitempty"`
	Enabled     *bool                 `json:"enabled,omitempty"`
	Mode        string                `json:"mode,omitempty"`
	Severity    string                `json:"severity,omitempty"`
	Detect      *anomalyCatalogDetect `json:"detect,omitempty"`
	Weekly      *bool                 `json:"weekly,omitempty"`
	Growth      *anomalyCatalogGrowth `json:"growth,omitempty"`
	Summary     string                `json:"summary,omitempty"`
	Description string                `json:"description,omitempty"`
}

// normalizeAnomalyRulePayload accepts either a flat anomalyRuleDraft (from AI/MCP/noise) or a
// nested anomaly.Rule payload, validates it, and serializes it into the strict anomaly.Rule wire
// structure accepted by decodeStrict[anomaly.Rule] (KnownFields(true)).
func normalizeAnomalyRulePayload(raw json.RawMessage) (string, json.RawMessage, []string) {
	var draft anomalyRuleDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return "", nil, []string{"异常规则 payload 解析失败：" + err.Error()}
	}
	resolved, issues := buildAndValidateAnomalyDraft(draft)
	if len(issues) > 0 {
		return "", nil, issues
	}
	encoded, err := json.Marshal(anomalyCatalogValue(resolved.Rule))
	if err != nil {
		return "", nil, []string{"异常规则 payload 序列化失败：" + err.Error()}
	}
	return resolved.Rule.Name, encoded, nil
}

func anomalyCatalogValue(r anomaly.Rule) anomalyCatalogRule {
	out := anomalyCatalogRule{
		Name:     r.Name,
		Category: string(r.Category),
		Form:     string(r.Form),
		Title:    r.Title,
		Family:   r.Family,
		Signal: anomalyCatalogSignal{
			Expr: r.Signal.Expr,
			By:   r.Signal.By,
			Unit: r.Signal.Unit,
		},
		Enabled:     r.Enabled,
		Mode:        r.Mode,
		Severity:    r.Severity,
		Weekly:      r.Weekly,
		Summary:     r.Summary,
		Description: r.Description,
	}
	if r.Source != nil {
		out.Source = &anomalyCatalogSource{Kind: r.Source.Kind, Name: r.Source.Name}
	}
	if r.Volume != nil {
		out.Volume = &anomalyCatalogVolume{Expr: r.Volume.Expr, Min: r.Volume.Min}
	}
	if r.Detect != nil {
		d := &anomalyCatalogDetect{
			Ratio:       r.Detect.Ratio,
			AbsoluteMin: r.Detect.AbsoluteMin,
		}
		if r.Detect.For != 0 {
			d.For = r.Detect.For.String()
		}
		if r.Detect.NewNormalAfter != 0 {
			d.NewNormalAfter = r.Detect.NewNormalAfter.String()
		}
		if d.For != "" || d.Ratio != 0 || d.AbsoluteMin != nil || d.NewNormalAfter != "" {
			out.Detect = d
		}
	}
	if r.Growth != nil {
		g := &anomalyCatalogGrowth{
			MinRiseRatio: r.Growth.MinRiseRatio,
		}
		if r.Growth.Window != 0 {
			g.Window = r.Growth.Window.String()
		}
		if r.Growth.StartWindow != 0 {
			g.StartWindow = r.Growth.StartWindow.String()
		}
		if r.Growth.DayWindow != 0 {
			g.DayWindow = r.Growth.DayWindow.String()
		}
		if r.Growth.MaxGap != 0 {
			g.MaxGap = r.Growth.MaxGap.String()
		}
		if r.Growth.CheckpointLookback != 0 {
			g.CheckpointLookback = r.Growth.CheckpointLookback.String()
		}
		if g.Window != "" || g.StartWindow != "" || g.MinRiseRatio != 0 || g.DayWindow != "" || g.MaxGap != "" || g.CheckpointLookback != "" {
			out.Growth = g
		}
	}
	return out
}

func anomalyLookback(p anomaly.Profile) time.Duration {
	lookback := time.Duration(p.Baseline.Window + p.Baseline.ExcludeRecent)
	if p.Seasonal.Weekly {
		lookback = max(lookback, 7*24*time.Hour+time.Duration(p.Seasonal.Window)/2)
	}
	if g := p.Growth; g != nil {
		lookback = max(lookback, time.Duration(g.Window+g.StartWindow), 24*time.Hour+time.Duration(g.DayWindow)/2)
	}
	lookback += time.Duration(p.Detect.NewNormalAfter)
	// Keep query_range aligned with the group if an offset has a fractional minute.
	return (lookback + anomaly.EvalInterval - 1) / anomaly.EvalInterval * anomaly.EvalInterval
}

// sampleWindow tracks a PromQL range selector (t-offset-width, t-offset].
// Both indices only move forward. Maintain order statistics only for quantiles
// and sums only for the mean/derivative, never rescan the prefix for a slope.
type sampleWindow struct {
	left, right       int
	ordered           []float64
	sumX, sumY, sumXY float64
}

func (w *sampleWindow) move(samples []promSample, end time.Time, width time.Duration) {
	cutoff := end.Add(-width)
	for w.left < w.right && !samples[w.left].ts.After(cutoff) {
		w.update(samples[w.left], samples[0].ts, -1)
		w.left++
	}
	// Skip data preceding the first requested window or a long gap.
	for w.right < len(samples) && !samples[w.right].ts.After(cutoff) {
		w.right++
		w.left = w.right
	}
	for w.right < len(samples) && !samples[w.right].ts.After(end) {
		w.update(samples[w.right], samples[0].ts, 1)
		w.right++
	}
}

func (w *sampleWindow) update(sample promSample, origin time.Time, sign float64) {
	if w.ordered != nil {
		i, _ := slices.BinarySearch(w.ordered, sample.val)
		if sign > 0 {
			w.ordered = slices.Insert(w.ordered, i, sample.val)
		} else {
			w.ordered = slices.Delete(w.ordered, i, i+1)
		}
		return
	}
	x := sample.ts.Sub(origin).Seconds()
	w.sumX += sign * x
	w.sumY += sign * sample.val
	w.sumXY += sign * x * sample.val
}

func (w sampleWindow) count() int { return w.right - w.left }

func (w sampleWindow) covered(width model.Duration, share float64) bool {
	return float64(w.count())*anomaly.EvalInterval.Seconds()/time.Duration(width).Seconds() >= share
}

// Prometheus interpolates linearly between the two adjacent ranks.
func (w sampleWindow) quantile(q float64) float64 {
	rank := q * float64(len(w.ordered)-1)
	lo := int(rank)
	weight := rank - float64(lo)
	return w.ordered[lo]*(1-weight) + w.ordered[min(lo+1, len(w.ordered)-1)]*weight
}

type anomalyDetector struct {
	profile                                anomaly.Profile
	samples                                []promSample
	volume                                 *anomaly.Volume
	guards                                 []promSample
	daily, weekly, start, slope, yesterday sampleWindow
	aboveSince, previous                   time.Time
	recovery                               float64
	warming                                bool
}

func newAnomalyDetector(r anomaly.Resolved, samples, guards []promSample, span evaluationRange) *anomalyDetector {
	d := &anomalyDetector{profile: r.Profile, samples: samples, volume: r.Rule.Volume, guards: guards}
	d.daily.ordered = []float64{}
	d.weekly.ordered = []float64{}
	if after := time.Duration(r.Profile.Detect.NewNormalAfter); after > 0 {
		// The new-normal cutoff depends on earlier raw breaches, even outside the report.
		for _, sample := range samples {
			if !sample.ts.Before(span.start) {
				break
			}
			if !sample.ts.Before(span.start.Add(-after)) {
				d.baselineBreach(sample)
			}
		}
	}
	return d
}

func (d *anomalyDetector) evaluate(sample promSample, first, firing bool) (match, known bool) {
	d.warming = false
	if d.profile.Growth != nil && firing {
		// The recovery reference is frozen when the pending period began.
		return sample.val > d.recovery, true
	}
	if d.profile.Growth != nil {
		match = d.growthBreach(sample, first)
	} else {
		match = d.baselineBreach(sample)
	}
	if d.warming {
		return false, false
	}
	if d.volume != nil {
		for len(d.guards) > 0 && d.guards[0].ts.Before(sample.ts) {
			d.guards = d.guards[1:]
		}
		if len(d.guards) == 0 || !d.guards[0].ts.Equal(sample.ts) {
			return false, false
		}
		match = match && d.guards[0].val >= d.volume.Min
	}
	return match, true
}

func (d *anomalyDetector) moveDaily(at time.Time) {
	b := d.profile.Baseline
	d.daily.move(d.samples, at.Add(-time.Duration(b.ExcludeRecent)), time.Duration(b.Window))
	d.warming = !d.daily.covered(b.Window, b.MinCoverage)
}

func (d *anomalyDetector) baselineBreach(s promSample) bool {
	p := d.profile
	d.moveDaily(s.ts)
	if s.ts.Sub(d.previous) != anomaly.EvalInterval {
		d.aboveSince = time.Time{}
	}
	d.previous = s.ts
	if d.daily.count() == 0 {
		d.aboveSince = time.Time{}
		return false
	}
	base := d.daily.quantile(p.Baseline.Quantile)
	if p.Seasonal.Weekly {
		width := time.Duration(p.Seasonal.Window)
		d.weekly.move(d.samples, s.ts.Add(-7*24*time.Hour+width/2), width)
		if d.weekly.covered(p.Seasonal.Window, p.Baseline.MinCoverage) {
			base = max(base, d.weekly.quantile(p.Baseline.Quantile))
		}
	}
	if s.val <= base*p.Detect.Ratio {
		d.aboveSince = time.Time{}
		return false
	}
	if d.aboveSince.IsZero() {
		d.aboveSince = s.ts
	}
	return s.val > *p.Detect.AbsoluteMin && (p.Detect.NewNormalAfter == 0 || s.ts.Sub(d.aboveSince) < time.Duration(p.Detect.NewNormalAfter))
}

func (d *anomalyDetector) growthBreach(s promSample, first bool) bool {
	p := d.profile
	g := p.Growth
	d.moveDaily(s.ts)
	d.start.move(d.samples, s.ts.Add(-time.Duration(g.Window)), time.Duration(g.StartWindow))
	d.slope.move(d.samples, s.ts, time.Duration(g.Window))
	d.yesterday.move(d.samples, s.ts.Add(-24*time.Hour+time.Duration(g.DayWindow)/2), time.Duration(g.DayWindow))
	if d.warming || d.start.count() == 0 || d.slope.count() < 2 || !d.yesterday.covered(g.DayWindow, p.Baseline.MinCoverage) {
		d.warming = true
		return false
	}
	// For distinct timestamps the regression denominator is strictly positive.
	upward := float64(d.slope.count())*d.slope.sumXY > d.slope.sumX*d.slope.sumY
	start := d.start.sumY / float64(d.start.count())
	rise := s.val - start
	yesterday := d.yesterday.sumY / float64(d.yesterday.count())
	if !upward || rise <= *p.Detect.AbsoluteMin || rise <= start*g.MinRiseRatio || s.val <= yesterday*p.Detect.Ratio {
		return false
	}
	if first {
		d.recovery = d.daily.quantile(p.Baseline.Quantile)
	}
	return true
}

package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"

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

var anomalyRuleNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (s *Service) backtestAnomaly(ctx context.Context, raw json.RawMessage, winLabel string, winDur, step time.Duration) BacktestResult {
	res := BacktestResult{
		Issues:          []string{},
		Window:          winLabel,
		FiringWindows:   []BacktestFiringWindow{},
		CardinalityRisk: "low",
		NoiseGrade:      "unknown",
	}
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
	if content, err := yaml.Marshal(rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{group}}); err == nil {
		if _, errs := rulefmt.Parse(content, false); len(errs) > 0 {
			for _, e := range errs {
				res.Issues = append(res.Issues, e.Error())
			}
			res.Summary = "异常规则组无法被 Prometheus 加载"
			return res
		}
	}
	res.Valid = true

	// Evaluate the underlying signal expression over Prometheus history and simulate baseline/growth detection.
	series, available, errMsg := s.promQueryRange(ctx, resolved.Rule.Signal.Expr, winDur, step)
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

	res.PrometheusAvailable = true
	res.SeriesCount = len(series)
	res.CardinalityRisk = classifyCardinality(res.SeriesCount)
	windows := simulateAnomalyWindows(series, resolved, step)
	res.FiringWindows = windows
	res.FiringCount = len(windows)
	res.NoiseGrade = classifyNoise(windows, winDur)
	modeLabel := "异常基线规则"
	if resolved.Rule.Category == anomaly.CategoryGrowth {
		modeLabel = "异常增长率规则"
	}
	if resolved.Shadow {
		modeLabel += "（影子模式）"
	}
	res.Summary = formatBacktestSummary(res, modeLabel)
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

func buildAndValidateAnomalyDraft(draft anomalyRuleDraft) (anomaly.Resolved, []string) {
	var issues []string
	name := strings.TrimSpace(draft.Name)
	if name == "" || len(name) > 64 || !anomalyRuleNameRe.MatchString(name) {
		issues = append(issues, "name 必须以小写字母开头，只能包含小写字母、数字和下划线，最长 64 字符")
	}
	category := anomaly.Category(strings.TrimSpace(draft.Category))
	pack := anomaly.Active()
	var profile anomaly.Profile
	if pack != nil {
		if p, ok := pack.Profiles[category]; ok {
			profile = p
		}
	}
	if profile.Category == "" {
		issues = append(issues, fmt.Sprintf("category %q 无效，可选 latency、error_rate、saturation、backlog、growth", draft.Category))
	}
	form := anomaly.Form(strings.TrimSpace(draft.Form))
	if form == "" {
		form = anomaly.FormService
	}
	if !slices.Contains([]anomaly.Form{
		anomaly.FormService, anomaly.FormHost, anomaly.FormContainer,
		anomaly.FormPod, anomaly.FormProcess, anomaly.FormComponent,
	}, form) {
		issues = append(issues, "form 必须是 service、host、container、pod、process 或 component")
	}
	family := strings.TrimSpace(draft.Family)
	if form == anomaly.FormComponent && family == "" {
		issues = append(issues, "form 为 component 时必须填写 family")
	}
	if form != anomaly.FormComponent && family != "" {
		issues = append(issues, "只有 form 为 component 时才能填写 family")
	}
	title := strings.TrimSpace(draft.Title)
	if title == "" {
		title = name
	}
	if utf8.RuneCountInString(title) > 64 {
		issues = append(issues, "title 最长 64 个字符")
	}
	mode := strings.TrimSpace(draft.Mode)
	if mode == "" {
		mode = anomaly.ModeShadow
	}
	if mode != anomaly.ModeActive && mode != anomaly.ModeShadow {
		issues = append(issues, "mode 必须是 shadow 或 active")
	}

	signal, signalIssues := validateAnomalySignal(&draft, category)
	issues = append(issues, signalIssues...)

	var source *anomaly.Source
	if draft.Source != nil {
		sk := strings.TrimSpace(draft.Source.Kind)
		sn := strings.TrimSpace(draft.Source.Name)
		switch sk {
		case "dialect", "component":
			if sn == "" {
				issues = append(issues, "source.name 不能为空")
			}
		case "spanmetrics":
		default:
			issues = append(issues, "source.kind 只能是 dialect、spanmetrics 或 component")
		}
		source = &anomaly.Source{Kind: sk, Name: sn}
	}

	severity := profile.Severity
	severityOverride := strings.TrimSpace(draft.Severity)
	if severityOverride != "" {
		if incidentSeverity(severityOverride) == "" {
			issues = append(issues, "severity 必须是 critical、error、warning 或 info")
		} else {
			severity = severityOverride
		}
	}

	detectPtr, weeklyOverride, detectIssues := applyAnomalyDetectDraft(draft, category, &profile)
	issues = append(issues, detectIssues...)

	vol, growthOverride, vgIssues := applyAnomalyVolumeAndGrowth(draft, category, &profile)
	issues = append(issues, vgIssues...)

	summary := strings.TrimSpace(draft.Summary)
	if len(summary) > maxSummaryBytes {
		issues = append(issues, fmt.Sprintf("summary 不能超过 %d 字节", maxSummaryBytes))
	}
	description := strings.TrimSpace(draft.Description)
	if len(description) > maxDescriptionBytes {
		issues = append(issues, fmt.Sprintf("description 不能超过 %d 字节", maxDescriptionBytes))
	}

	enabled := true
	if draft.Enabled != nil {
		enabled = *draft.Enabled
	}
	rule := anomaly.Rule{
		Name:        name,
		Category:    category,
		Form:        form,
		Title:       title,
		Family:      family,
		Source:      source,
		Signal:      signal,
		Volume:      vol,
		Enabled:     &enabled,
		Mode:        mode,
		Severity:    severityOverride,
		Detect:      detectPtr,
		Weekly:      weeklyOverride,
		Growth:      growthOverride,
		Summary:     summary,
		Description: description,
	}
	resolved := anomaly.Resolved{
		Rule:     rule,
		Profile:  profile,
		Enabled:  enabled,
		Shadow:   mode == anomaly.ModeShadow,
		Severity: severity,
	}
	if len(issues) == 0 {
		if _, reason := anomaly.Unsuitable(resolved); reason != "" {
			issues = append(issues, reason)
		}
	}
	return resolved, issues
}

func validateAnomalySignal(draft *anomalyRuleDraft, category anomaly.Category) (anomaly.Signal, []string) {
	var issues []string
	signalExpr, by, unit := parseSignalField(draft)
	if signalExpr == "" {
		issues = append(issues, "signal 表达式不能为空")
	} else if parsed, err := parser.ParseExpr(signalExpr); err != nil {
		issues = append(issues, "signal PromQL 语法错误："+err.Error())
	} else if parsed.Type() != parser.ValueTypeVector {
		issues = append(issues, "signal PromQL 必须返回瞬时向量")
	}
	if len(by) == 0 {
		issues = append(issues, "by 必须至少包含一个对象标签（如 service、instance）")
	} else {
		seen := map[string]bool{}
		for _, lbl := range by {
			if !model.LabelName(lbl).IsValidLegacy() || lbl == "__name__" || lbl == "severity" || lbl == "alertname" || strings.HasPrefix(lbl, "picus_") {
				issues = append(issues, fmt.Sprintf("对象标签 %q 不可用", lbl))
			} else if seen[lbl] {
				issues = append(issues, fmt.Sprintf("对象标签 %q 重复", lbl))
			}
			seen[lbl] = true
		}
	}
	if unit == "" {
		switch category {
		case anomaly.CategoryLatency:
			unit = "seconds"
		case anomaly.CategoryErrorRate:
			unit = "ratio"
		default:
			unit = "number"
		}
	}
	return anomaly.Signal{Expr: signalExpr, By: by, Unit: unit}, issues
}

func applyAnomalyDetectDraft(draft anomalyRuleDraft, category anomaly.Category, profile *anomaly.Profile) (*anomaly.Detect, *bool, []string) {
	var issues []string
	// Support both nested anomaly.Rule.Detect and flat top-level for/ratio/absolute_min fields.
	var (
		forStr            string
		ratioPtr          *float64
		absMinPtr         *float64
		newNormalAfterStr string
	)
	if draft.Detect != nil {
		forStr = strings.TrimSpace(draft.Detect.For)
		ratioPtr = draft.Detect.Ratio
		absMinPtr = draft.Detect.AbsoluteMin
		newNormalAfterStr = strings.TrimSpace(draft.Detect.NewNormalAfter)
	}
	if s := strings.TrimSpace(draft.For); s != "" {
		forStr = s
	}
	if draft.Ratio != nil {
		ratioPtr = draft.Ratio
	}
	if draft.AbsoluteMin != nil {
		absMinPtr = draft.AbsoluteMin
	}

	var detectOverride anomaly.Detect
	hasDetectOverride := false
	if ratioPtr != nil {
		if !(*ratioPtr > 1) || math.IsInf(*ratioPtr, 0) {
			issues = append(issues, "ratio 必须大于 1")
		} else {
			profile.Detect.Ratio = *ratioPtr
			detectOverride.Ratio = *ratioPtr
			hasDetectOverride = true
		}
	}
	if absMinPtr != nil {
		if !(*absMinPtr > 0) || math.IsInf(*absMinPtr, 0) {
			issues = append(issues, "absolute_min 必须大于 0")
		} else {
			v := *absMinPtr
			profile.Detect.AbsoluteMin = &v
			detectOverride.AbsoluteMin = &v
			hasDetectOverride = true
		}
	}
	if profile.Detect.AbsoluteMin == nil {
		issues = append(issues, "absolute_min 必须大于 0（请为该信号指定合理的绝对下限）")
	}
	if forStr != "" {
		d, err := model.ParseDuration(forStr)
		if err != nil || time.Duration(d) < time.Minute || time.Duration(d) > time.Hour || time.Duration(d)%anomaly.EvalInterval != 0 {
			issues = append(issues, "for 必须在 1m 到 1h 之间且为 1m 的整数倍")
		} else {
			profile.Detect.For = d
			detectOverride.For = d
			hasDetectOverride = true
		}
	}
	if strings.TrimSpace(draft.BaselineWindow) != "" {
		d, err := model.ParseDuration(strings.TrimSpace(draft.BaselineWindow))
		if err != nil || time.Duration(d) < time.Hour || time.Duration(d) > 7*24*time.Hour {
			issues = append(issues, "baseline_window 必须在 1h 到 7d 之间")
		} else {
			profile.Baseline.Window = d
			if profile.Baseline.ExcludeRecent >= d {
				profile.Baseline.ExcludeRecent = profile.Detect.For
			}
		}
	}
	if newNormalAfterStr != "" {
		d, err := model.ParseDuration(newNormalAfterStr)
		if err != nil {
			issues = append(issues, "detect.new_normal_after 时长格式无效")
		} else if category == anomaly.CategoryGrowth {
			if d != 0 {
				issues = append(issues, "growth 类别的 detect.new_normal_after 必须为 0")
			}
		} else if d != 0 && (d < 4*profile.Detect.For || d >= profile.Baseline.Window) {
			issues = append(issues, "detect.new_normal_after 必须为 0，或至少为 for 的四倍且短于基线窗口")
		} else if d != 0 {
			profile.Detect.NewNormalAfter = d
			detectOverride.NewNormalAfter = d
			hasDetectOverride = true
		}
	}
	var weeklyOverride *bool
	if draft.Weekly != nil {
		if category == anomaly.CategoryGrowth {
			if *draft.Weekly {
				issues = append(issues, "growth 类别的上周同期比较 weekly 必须关闭")
			}
		} else {
			v := *draft.Weekly
			profile.Seasonal.Weekly = v
			weeklyOverride = &v
		}
	}
	var detectPtr *anomaly.Detect
	if hasDetectOverride {
		detectPtr = &detectOverride
	}
	return detectPtr, weeklyOverride, issues
}

func applyAnomalyVolumeAndGrowth(draft anomalyRuleDraft, category anomaly.Category, profile *anomaly.Profile) (*anomaly.Volume, *anomaly.GrowthParams, []string) {
	var issues []string
	var vol *anomaly.Volume
	if draft.Volume != nil && strings.TrimSpace(draft.Volume.Expr) != "" {
		if parsed, err := parser.ParseExpr(draft.Volume.Expr); err != nil {
			issues = append(issues, "volume.expr PromQL 语法错误："+err.Error())
		} else if parsed.Type() != parser.ValueTypeVector {
			issues = append(issues, "volume.expr 必须返回瞬时向量")
		}
		if !(draft.Volume.Min > 0) || math.IsInf(draft.Volume.Min, 0) {
			issues = append(issues, "volume.min 必须大于 0")
		}
		vol = &anomaly.Volume{Expr: strings.TrimSpace(draft.Volume.Expr), Min: draft.Volume.Min}
	}

	var growthOverride *anomaly.GrowthParams
	if category == anomaly.CategoryGrowth && profile.Growth != nil {
		g := *profile.Growth
		if draft.Growth != nil {
			var ov anomaly.GrowthParams
			hasGrowthOv := false
			if s := strings.TrimSpace(draft.Growth.Window); s != "" {
				if d, err := model.ParseDuration(s); err != nil || time.Duration(d) < time.Hour || time.Duration(d) > 24*time.Hour {
					issues = append(issues, "growth.window 必须在 1h 到 24h 之间")
				} else {
					g.Window = d
					ov.Window = d
					hasGrowthOv = true
					if profile.Baseline.ExcludeRecent < g.Window {
						profile.Baseline.ExcludeRecent = g.Window
					}
				}
			}
			if s := strings.TrimSpace(draft.Growth.StartWindow); s != "" {
				if d, err := model.ParseDuration(s); err != nil || time.Duration(d) < 5*time.Minute || d > g.Window/4 {
					issues = append(issues, "growth.start_window 必须 >= 5m 且 <= growth.window/4")
				} else {
					g.StartWindow = d
					ov.StartWindow = d
					hasGrowthOv = true
				}
			}
			if s := strings.TrimSpace(draft.Growth.DayWindow); s != "" {
				if d, err := model.ParseDuration(s); err != nil || time.Duration(d) < 10*time.Minute || time.Duration(d) > 6*time.Hour {
					issues = append(issues, "growth.day_window 必须在 10m 到 6h 之间")
				} else {
					g.DayWindow = d
					ov.DayWindow = d
					hasGrowthOv = true
				}
			}
			if s := strings.TrimSpace(draft.Growth.MaxGap); s != "" {
				if d, err := model.ParseDuration(s); err != nil || time.Duration(d) < anomaly.EvalInterval {
					issues = append(issues, "growth.max_gap 必须 >= 1m")
				} else {
					g.MaxGap = d
					ov.MaxGap = d
					hasGrowthOv = true
				}
			}
			if s := strings.TrimSpace(draft.Growth.CheckpointLookback); s != "" {
				if d, err := model.ParseDuration(s); err != nil || time.Duration(d) < anomaly.EvalInterval {
					issues = append(issues, "growth.checkpoint_lookback 必须 >= 1m")
				} else {
					g.CheckpointLookback = d
					ov.CheckpointLookback = d
					hasGrowthOv = true
				}
			}
			if draft.Growth.MinRiseRatio != nil {
				if !(*draft.Growth.MinRiseRatio > 0) || math.IsInf(*draft.Growth.MinRiseRatio, 0) {
					issues = append(issues, "growth.min_rise_ratio 必须大于 0")
				} else {
					g.MinRiseRatio = *draft.Growth.MinRiseRatio
					ov.MinRiseRatio = *draft.Growth.MinRiseRatio
					hasGrowthOv = true
				}
			}
			if hasGrowthOv {
				growthOverride = &ov
			}
		}
		profile.Growth = &g
	} else if draft.Growth != nil && category != anomaly.CategoryGrowth {
		issues = append(issues, "只有 growth 类别可以配置 growth 参数")
	}
	return vol, growthOverride, issues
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
	r := resolved.Rule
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
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", nil, []string{"异常规则 payload 序列化失败：" + err.Error()}
	}
	return r.Name, encoded, nil
}

func simulateAnomalyWindows(series []promSeries, resolved anomaly.Resolved, step time.Duration) []BacktestFiringWindow {
	forDur := time.Duration(resolved.Profile.Detect.For)
	floor := 0.0
	if resolved.Profile.Detect.AbsoluteMin != nil {
		floor = *resolved.Profile.Detect.AbsoluteMin
	}
	ratio := resolved.Profile.Detect.Ratio
	if ratio <= 0 {
		ratio = 1.5
	}
	quantile := resolved.Profile.Baseline.Quantile
	if quantile <= 0 || quantile >= 1 {
		quantile = 0.95
	}

	var windows []BacktestFiringWindow
	for _, ps := range series {
		if len(ps.samples) < 3 {
			continue
		}
		var breaching []promSample
		if resolved.Rule.Category == anomaly.CategoryGrowth && resolved.Profile.Growth != nil {
			breaching = detectGrowthBreaches(ps.samples, floor, ratio, resolved.Profile.Growth.MinRiseRatio, time.Duration(resolved.Profile.Growth.Window))
		} else {
			breaching = detectBaselineBreaches(ps.samples, quantile, ratio, floor)
		}
		if len(breaching) > 0 {
			windows = append(windows, extractCustomFiringWindows([]promSeries{{labels: ps.labels, samples: breaching}}, forDur, step)...)
		}
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].Start.After(windows[j].Start) })
	if len(windows) > 50 {
		windows = windows[:50]
	}
	return windows
}

func detectBaselineBreaches(samples []promSample, q, ratio, floor float64) []promSample {
	vals := make([]float64, len(samples))
	for i, s := range samples {
		vals[i] = s.val
	}
	sort.Float64s(vals)
	idx := int(math.Floor(q * float64(len(vals)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(vals) {
		idx = len(vals) - 1
	}
	baseline := vals[idx]
	if len(samples) >= 6 {
		half := make([]float64, len(samples)/2)
		for i := range half {
			half[i] = samples[i].val
		}
		sort.Float64s(half)
		hIdx := int(math.Floor(q * float64(len(half)-1)))
		if half[hIdx] < baseline {
			baseline = half[hIdx]
		}
	}
	upper := baseline * ratio
	var out []promSample
	for _, s := range samples {
		if s.val > upper && s.val > floor {
			out = append(out, s)
		}
	}
	return out
}

func detectGrowthBreaches(samples []promSample, floor, ratio, minRiseRatio float64, growthWin time.Duration) []promSample {
	if len(samples) < 3 {
		return nil
	}
	startVal := samples[0].val
	if len(samples) >= 4 {
		startVal = (samples[0].val + samples[1].val) / 2
	}
	var out []promSample
	for i := 2; i < len(samples); i++ {
		cur := samples[i]
		refIdx := 0
		cutoff := cur.ts.Add(-growthWin)
		for refIdx < i-1 && samples[refIdx].ts.Before(cutoff) {
			refIdx++
		}
		refVal := samples[refIdx].val
		if refVal <= 0 {
			refVal = startVal
		}
		rise := cur.val - refVal
		if rise > floor && rise > refVal*minRiseRatio && cur.val > refVal*math.Min(ratio, 1+minRiseRatio) {
			if cur.val > samples[i-1].val*0.98 {
				out = append(out, cur)
			}
		}
	}
	return out
}

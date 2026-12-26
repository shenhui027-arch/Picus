package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/telemetry"
	"picus/internal/textutil"
)

// NoiseDiagnoseRequest asks Picus to rank noisy/flapping alert rules and suggest concrete patches.
type NoiseDiagnoseRequest struct {
	Limit    int    `json:"limit"`
	Language string `json:"language"`
	UseAI    bool   `json:"use_ai"`
	ModelID  int64  `json:"model_id"`
}

// NoiseRecommendation is one actionable tuning suggestion with a 1-click backtestable candidate patch.
type NoiseRecommendation struct {
	Action         string          `json:"action"` // "increase_for" | "switch_to_anomaly" | "raise_floor" | "shadow_mode"
	Title          string          `json:"title"`
	Reason         string          `json:"reason"`
	BacktestKind   string          `json:"backtest_kind"` // "custom" | "anomaly"
	CandidatePatch json.RawMessage `json:"candidate_patch"`
}

// NoisyRuleDiagnosis describes one ranked noisy/flapping rule and its tuning recommendations.
type NoisyRuleDiagnosis struct {
	RuleKey         string                `json:"rule_key"`
	RuleName        string                `json:"rule_name"`
	Source          string                `json:"source"` // "anomaly" | "custom" | "builtin"
	Severity        string                `json:"severity"`
	NoiseScore      int                   `json:"noise_score"`
	NoiseGrade      string                `json:"noise_grade"` // "high" | "medium" | "low"
	Firings7d       int                   `json:"firings_7d"`
	Firings30d      int                   `json:"firings_30d"`
	AvgMinutes30d   *float64              `json:"avg_minutes_30d"`
	Investigated30d int                   `json:"investigated_30d"`
	NoFault30d      int                   `json:"no_fault_30d"`
	FalseAlarmRatio float64               `json:"false_alarm_ratio"`
	Diagnosis       string                `json:"diagnosis"`
	Recommendations []NoiseRecommendation `json:"recommendations"`
}

// Pooling isolated firings across unrelated rules cannot establish whether any of them flaps.
const minNoiseFirings = 3

type NoiseCoverage struct {
	Status         string     `json:"status"`
	FirstFiring    *time.Time `json:"first_firing"`
	LastFiring     *time.Time `json:"last_firing"`
	Firings        int        `json:"firings"`
	ObservedRules  int        `json:"observed_rules"`
	AssessedRules  int        `json:"assessed_rules"`
	MinimumFirings int        `json:"minimum_firings"`
	Gaps           []string   `json:"gaps"`
}

// Total counts matches before the display limit. Summary is reserved for model output.
type NoiseDiagnoseResponse struct {
	Items       []NoisyRuleDiagnosis `json:"items"`
	Total       int                  `json:"total"`
	Coverage    NoiseCoverage        `json:"coverage"`
	Summary     string               `json:"summary"`
	LLMEnriched bool                 `json:"llm_enriched"`
	LLMError    string               `json:"llm_error,omitempty"`
}

func (s *Service) noiseDiagnoseHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req NoiseDiagnoseRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !httpapi.ReadJSON(w, r, &req) {
			return
		}
	}
	res, err := s.DiagnoseNoise(r.Context(), req)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

// DiagnoseNoise reads local history. Only an explicit request may send anonymous
// statistics to the chat model shown to the operator.
func (s *Service) DiagnoseNoise(ctx context.Context, req NoiseDiagnoseRequest) (NoiseDiagnoseResponse, error) {
	res := NoiseDiagnoseResponse{
		Items:    []NoisyRuleDiagnosis{},
		Coverage: NoiseCoverage{MinimumFirings: minNoiseFirings, Gaps: []string{}},
	}
	if s.pool == nil {
		res.Coverage.Status = "not_configured"
		res.Coverage.Gaps = append(res.Coverage.Gaps, "history_unconfigured")
		return res, nil
	}

	history, err := readIncidentRuleNoise(ctx, s.pool, nil)
	if err != nil {
		s.log.Warn("noise diagnose: read incident history", "error", err)
		res.Coverage.Gaps = append(res.Coverage.Gaps, "incidents")
	}
	anomalies := map[string]anomaly.Resolved{}
	if pack := anomaly.Active(); pack != nil && len(pack.Rules) > 0 {
		keys := make([]string, 0, len(pack.Rules))
		for _, r := range pack.Rules {
			keys = append(keys, r.Rule.Name)
			anomalies[anomaly.AlertName(r.Rule.Name)] = r
		}
		shadow, err := readShadowNoise(ctx, s.pool, keys)
		if err != nil {
			s.log.Warn("noise diagnose: read shadow history", "error", err)
			res.Coverage.Gaps = append(res.Coverage.Gaps, "shadow")
		} else {
			if history == nil {
				history = make(map[string]noiseSample)
			}
			for key, sample := range shadow {
				name := anomaly.AlertName(key)
				history[name] = history[name].withShadow(sample)
			}
		}
	}
	if history == nil {
		res.Coverage.Status = "unavailable"
		return res, nil
	}

	loaded := map[string]v1.AlertingRule{}
	if s.rules == nil {
		res.Coverage.Gaps = append(res.Coverage.Gaps, "rules_unconfigured")
	} else if groups, err := s.rules.AlertRules(ctx); err != nil {
		gap := "rules"
		if failure, ok := telemetry.FailureOf(err); ok && failure.Code == "telemetry.prometheus_not_configured" {
			gap = "rules_unconfigured"
		}
		s.log.Warn("noise diagnose: read prometheus alert rules", "error", err)
		res.Coverage.Gaps = append(res.Coverage.Gaps, gap)
	} else {
		for _, group := range groups {
			if group.Name == anomaly.GroupName {
				continue
			}
			for _, raw := range group.Rules {
				if rule, ok := raw.(v1.AlertingRule); ok {
					if _, exists := loaded[rule.Name]; !exists {
						loaded[rule.Name] = rule
					}
				}
			}
		}
	}

	res.rankNoise(history, anomalies, loaded, req.Limit)
	if req.UseAI && res.Coverage.Status == "noisy" {
		s.explainNoise(ctx, req, &res)
	}
	return res, nil
}

func (res *NoiseDiagnoseResponse) rankNoise(history map[string]noiseSample, anomalies map[string]anomaly.Resolved, loaded map[string]v1.AlertingRule, limit int) {
	custom := map[string]customRule{}
	if cat := activeRules.Load(); cat != nil {
		for _, cr := range cat.rules {
			custom[cr.Name] = cr
		}
	}
	coverage := &res.Coverage
	var bounds noiseSample
	for name, sample := range history {
		if sample.Firings30d == 0 {
			continue
		}
		coverage.Firings += sample.Firings30d
		coverage.ObservedRules++
		bounds.includeBounds(sample)
		if sample.Firings30d < coverage.MinimumFirings {
			continue
		}
		coverage.AssessedRules++
		var item NoisyRuleDiagnosis
		var noisy bool
		if rule, ok := anomalies[name]; ok {
			item, noisy = diagnoseAnomalyRule(rule, sample.stats())
		} else {
			cr, isCustom := custom[name]
			ar, hasLoaded := loaded[name]
			item, noisy = diagnoseStandardRule(name, cr, isCustom, ar, hasLoaded, sample.stats())
		}
		if noisy {
			res.Items = append(res.Items, item)
		}
	}
	coverage.FirstFiring, coverage.LastFiring = bounds.first, bounds.last
	res.Total = len(res.Items)
	switch {
	case len(coverage.Gaps) == 1 && coverage.Gaps[0] == "rules_unconfigured" && coverage.Firings == 0:
		coverage.Status = "not_configured"
	case len(coverage.Gaps) > 0:
		coverage.Status = "partial"
	case coverage.Firings == 0:
		coverage.Status = "no_data"
	case coverage.AssessedRules == 0:
		coverage.Status = "insufficient"
	case res.Total == 0:
		coverage.Status = "quiet"
	default:
		coverage.Status = "noisy"
	}
	sort.Slice(res.Items, func(i, j int) bool {
		a, b := res.Items[i], res.Items[j]
		if a.NoiseScore != b.NoiseScore {
			return a.NoiseScore > b.NoiseScore
		}
		if a.Firings30d != b.Firings30d {
			return a.Firings30d > b.Firings30d
		}
		return a.RuleName < b.RuleName
	})
	if limit <= 0 {
		limit = 20
	}
	res.Items = res.Items[:min(res.Total, limit, 50)]
}

func (s *Service) explainNoise(ctx context.Context, req NoiseDiagnoseRequest, res *NoiseDiagnoseResponse) {
	if s.models == nil {
		res.LLMError = "unavailable"
		return
	}
	client, model, err := s.models.Default(ctx, llm.PurposeChat)
	if err != nil {
		res.LLMError = "unavailable"
		return
	}
	if model.ID != req.ModelID {
		res.LLMError = "model_changed"
		return
	}
	summary, diagnoses, err := enrichNoiseWithLLM(ctx, client, res.Items, req.Language)
	if err != nil || summary == "" {
		res.LLMError = "failed"
		return
	}
	res.Summary = summary
	for i := range res.Items {
		res.Items[i].Diagnosis = strings.TrimSpace(diagnoses[strconv.Itoa(i+1)])
	}
	res.LLMEnriched = true
}

func scoreNoise(stats AnomalyNoise) (score int, falseRatio float64, grade string) {
	if stats.Investigated30d > 0 {
		falseRatio = float64(stats.NoFault30d) / float64(stats.Investigated30d)
	}
	score += min(stats.Firings7d*6, 36)
	score += min(stats.Firings30d*2, 24)
	if stats.AvgMinutes30d != nil && *stats.AvgMinutes30d < 5.0 && stats.Firings30d >= 2 {
		score += 20
	}
	if stats.Investigated30d > 0 && falseRatio >= 0.4 {
		score += int(falseRatio * 30)
	}
	switch {
	case score >= 45:
		grade = "high"
	case score >= 20:
		grade = "medium"
	default:
		grade = "low"
	}
	return score, falseRatio, grade
}

func diagnoseAnomalyRule(r anomaly.Resolved, stats AnomalyNoise) (NoisyRuleDiagnosis, bool) {
	if stats.Firings30d == 0 && stats.Firings7d == 0 {
		return NoisyRuleDiagnosis{}, false
	}
	score, falseRatio, grade := scoreNoise(stats)
	if score < 15 && stats.Firings7d < 3 && stats.NoFault30d == 0 {
		return NoisyRuleDiagnosis{}, false
	}

	// Each proposal replaces the full catalog entry. Keep inherited values inherited,
	// and never substitute the measured latency/error ratio for a traffic signal.
	type candidate struct {
		anomalyCatalogRule
		For         string   `json:"for,omitempty"`
		Ratio       float64  `json:"ratio,omitempty"`
		AbsoluteMin *float64 `json:"absolute_min,omitempty"`
	}
	base := candidate{anomalyCatalogRule: anomalyCatalogValue(r.Rule)}
	if base.Mode == "" {
		base.Mode = anomaly.ModeActive
	}
	// The drawer displays these controls at the top level of the draft.
	if d := base.Detect; d != nil {
		base.For, base.Ratio, base.AbsoluteMin = d.For, d.Ratio, d.AbsoluteMin
		base.Detect = nil
		if d.NewNormalAfter != "" {
			base.Detect = &anomalyCatalogDetect{NewNormalAfter: d.NewNormalAfter}
		}
	}
	recs := []NoiseRecommendation{}
	add := func(patch candidate, action, title, reason string) {
		if raw, err := json.Marshal(patch); err == nil {
			recs = append(recs, NoiseRecommendation{
				Action: action, Title: title, Reason: reason, BacktestKind: "anomaly", CandidatePatch: raw,
			})
		}
	}
	d := r.Profile.Detect
	if stats.AvgMinutes30d != nil && *stats.AvgMinutes30d < 5.0 {
		current := time.Duration(d.For)
		next := min(max(current*2, 5*time.Minute), 30*time.Minute, time.Duration(r.Profile.Baseline.ExcludeRecent))
		if d.NewNormalAfter > 0 {
			next = min(next, time.Duration(d.NewNormalAfter)/4)
		}
		if next = next.Truncate(anomaly.EvalInterval); next > current {
			patch := base
			patch.For = model.Duration(next).String()
			add(patch, "increase_for", "拉长持续时间（for）过滤瞬时毛刺",
				fmt.Sprintf("当前平均触发时长 %.1f 分钟，建议将 for 提升至 %s。", *stats.AvgMinutes30d, patch.For))
		}
	}
	if stats.Firings7d >= 4 || stats.Firings30d >= 10 {
		patch := base
		patch.Ratio = d.Ratio * 1.25
		if d.AbsoluteMin != nil {
			floor := *d.AbsoluteMin * 1.5
			patch.AbsoluteMin = &floor
		}
		add(patch, "raise_floor", "提高基线倍数与绝对下限", "触发频次偏高，建议适度提高 ratio 与 absolute_min 以降低日常波动告警。")
	}
	if !r.Shadow && stats.Investigated30d > 0 && falseRatio >= 0.4 {
		patch := base
		patch.Mode = anomaly.ModeShadow
		add(patch, "shadow_mode", "切回影子模式（shadow）继续观察调优", "该规则近期误报率偏高，建议先切换至 shadow 模式避免干扰值班告警。")
	}
	if len(recs) == 0 {
		patch := base
		patch.Ratio = d.Ratio * 1.2
		add(patch, "raise_floor", "适度放宽检测阈值", "建议通过回测适当提高基线倍数以减少噪声。")
	}

	return NoisyRuleDiagnosis{
		RuleKey:         "anomaly:" + r.Rule.Name,
		RuleName:        anomaly.AlertName(r.Rule.Name),
		Source:          "anomaly",
		Severity:        r.Severity,
		NoiseScore:      score,
		NoiseGrade:      grade,
		Firings7d:       stats.Firings7d,
		Firings30d:      stats.Firings30d,
		AvgMinutes30d:   stats.AvgMinutes30d,
		Investigated30d: stats.Investigated30d,
		NoFault30d:      stats.NoFault30d,
		FalseAlarmRatio: falseRatio,
		Recommendations: recs,
	}, true
}

func diagnoseStandardRule(ruleName string, cr customRule, isCustom bool, ar v1.AlertingRule, hasLoaded bool, stats AnomalyNoise) (NoisyRuleDiagnosis, bool) {
	score, falseRatio, grade := scoreNoise(stats)
	if score < 15 && stats.Firings7d < 3 && stats.NoFault30d == 0 {
		return NoisyRuleDiagnosis{}, false
	}
	source := "builtin"
	key := "builtin:" + ruleName
	severity := "warning"
	expr := ""
	if isCustom {
		source = "custom"
		key = "custom:" + cr.Name
		severity = cr.Severity
		expr = cr.Expr
	} else if hasLoaded {
		expr = strings.TrimSpace(ar.Query)
		if sev := strings.TrimSpace(string(ar.Labels["severity"])); incidentSeverity(sev) != "" {
			severity = sev
		}
	}

	// A historical name alone cannot be replayed. A built-in rule cannot be
	// replaced by a same-name custom rule either.
	recs := []NoiseRecommendation{}
	if isCustom && stats.AvgMinutes30d != nil && *stats.AvgMinutes30d < 5.0 {
		if current, err := model.ParseDuration(cr.For); (cr.For == "" || err == nil) && time.Duration(current) < 10*time.Minute {
			patch := alertRuleCatalogPayload(cr.ruleSpec)
			patch.For = "10m"
			raw, _ := json.Marshal(patch)
			recs = append(recs, NoiseRecommendation{
				Action:         "increase_for",
				Title:          "延长持续时间（for）至 10m",
				Reason:         fmt.Sprintf("近 30 天平均仅持续 %.1f 分钟即恢复，延长 for 可显著降低瞬时抖动。", *stats.AvgMinutes30d),
				BacktestKind:   "custom",
				CandidatePatch: raw,
			})
		}
	}
	if stats.Firings7d >= 4 || (stats.Investigated30d > 0 && falseRatio >= 0.4) {
		if raw, ok := buildSwitchToAnomalyPatch(ruleName, severity, expr); ok {
			recs = append(recs, NoiseRecommendation{
				Action:         "switch_to_anomaly",
				Title:          "迁移为动态基线异常规则（影子模式验证）",
				Reason:         "静态阈值难以适应周期性业务波动，建议转为动态基线规则并以 shadow 模式观察 24h。",
				BacktestKind:   "anomaly",
				CandidatePatch: raw,
			})
		}
	}

	return NoisyRuleDiagnosis{
		RuleKey:         key,
		RuleName:        ruleName,
		Source:          source,
		Severity:        severity,
		NoiseScore:      score,
		NoiseGrade:      grade,
		Firings7d:       stats.Firings7d,
		Firings30d:      stats.Firings30d,
		AvgMinutes30d:   stats.AvgMinutes30d,
		Investigated30d: stats.Investigated30d,
		NoFault30d:      stats.NoFault30d,
		FalseAlarmRatio: falseRatio,
		Recommendations: recs,
	}, true
}

func buildSwitchToAnomalyPatch(ruleName, severity, rawExpr string) (json.RawMessage, bool) {
	signalExpr := extractAnomalySignal(rawExpr)
	if signalExpr == "" {
		return nil, false
	}
	if incidentSeverity(severity) == "" {
		severity = "warning"
	}
	name := sanitizeAnomalyRuleName(ruleName)
	if _, exists := anomaly.RuleForAlert(anomaly.AlertName(name)); exists {
		return nil, false
	}
	category, unit, form, by, absMin := inferAnomalyShape(ruleName, signalExpr)
	patch := map[string]any{
		"name":         name,
		"title":        textutil.ClipRunes(ruleName+" 动态基线", 64),
		"category":     category,
		"form":         form,
		"signal":       signalExpr,
		"by":           by,
		"unit":         unit,
		"mode":         anomaly.ModeShadow,
		"severity":     severity,
		"for":          "5m",
		"ratio":        1.5,
		"absolute_min": absMin,
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return nil, false
	}
	var draft anomalyRuleDraft
	if err := json.Unmarshal(raw, &draft); err != nil {
		return nil, false
	}
	if _, issues := buildAndValidateAnomalyDraft(draft); len(issues) > 0 {
		return nil, false
	}
	return raw, true
}

// extractAnomalySignal parses a PromQL alerting expression and recursively unwraps
// parenthesized expressions, logical/set operators (and/or/unless), and comparison
// operators (>, >=, <, <=, ==, !=) to recover a comparison-free vector metric signal.
func extractAnomalySignal(rawExpr string) string {
	rawExpr = strings.TrimSpace(rawExpr)
	if rawExpr == "" {
		return ""
	}
	expr, err := parser.ParseExpr(rawExpr)
	if err != nil {
		return ""
	}
	expr = unwrapSignalExpr(expr)
	if expr == nil || expr.Type() != parser.ValueTypeVector {
		return ""
	}
	hasMetric := false
	hasBool := false
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		switch n := node.(type) {
		case *parser.VectorSelector:
			hasMetric = true
		case *parser.BinaryExpr:
			if n.ReturnBool {
				hasBool = true
			}
		}
		return nil
	})
	if !hasMetric || hasBool {
		return ""
	}
	return strings.TrimSpace(expr.String())
}

func unwrapSignalExpr(expr parser.Expr) parser.Expr {
	for expr != nil {
		switch e := expr.(type) {
		case *parser.ParenExpr:
			expr = e.Expr
		case *parser.BinaryExpr:
			switch {
			case e.Op == parser.LAND || e.Op == parser.LOR || e.Op == parser.LUNLESS:
				expr = e.LHS
			case e.Op.IsComparisonOperator():
				if e.LHS.Type() == parser.ValueTypeScalar && e.RHS.Type() == parser.ValueTypeVector {
					expr = e.RHS
				} else {
					expr = e.LHS
				}
			default:
				return expr
			}
		default:
			return expr
		}
	}
	return nil
}

func inferAnomalyShape(ruleName, signalExpr string) (category, unit, form string, by []string, absMin float64) {
	lowerName := strings.ToLower(ruleName)
	lowerSig := strings.ToLower(signalExpr)

	category = string(anomaly.CategorySaturation)
	unit = "number"
	absMin = 1.0
	switch {
	case strings.Contains(lowerName, "latency") || strings.Contains(lowerName, "duration") || strings.Contains(lowerSig, "histogram_quantile"):
		category = string(anomaly.CategoryLatency)
		unit = "seconds"
		absMin = 0.2
	case strings.Contains(lowerName, "error") || strings.Contains(lowerName, "5xx"):
		category = string(anomaly.CategoryErrorRate)
		unit = "ratio"
		absMin = 0.02
		if strings.Contains(lowerSig, "* 100") {
			unit = "number"
			absMin = 1.0
		}
	}

	form = string(anomaly.FormService)
	by = []string{"service"}
	if strings.HasPrefix(lowerName, "host") || strings.Contains(lowerSig, "node_") || strings.Contains(lowerSig, "host_name") {
		form = string(anomaly.FormHost)
		by = []string{"instance"}
	}
	return category, unit, form, by, absMin
}

func sanitizeAnomalyRuleName(ruleName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(ruleName)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "_")
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		name = "rule_" + strings.TrimLeft(name, "0123456789_")
	}
	if name == "rule_" {
		name = "rule_anomaly"
	}
	if len(name) > 64 {
		name = strings.TrimRight(name[:64], "_")
		if name == "" {
			name = "rule_anomaly"
		}
	}
	return name
}

func enrichNoiseWithLLM(ctx context.Context, client llm.Client, items []NoisyRuleDiagnosis, lang string) (string, map[string]string, error) {
	cCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Explicit numeric allowlist. The index is scoped to this single request.
	statistics := make([]map[string]any, len(items))
	for i, item := range items {
		statistics[i] = map[string]any{
			"index":            i + 1,
			"noise_score":      item.NoiseScore,
			"firings_7d":       item.Firings7d,
			"firings_30d":      item.Firings30d,
			"avg_minutes_30d":  item.AvgMinutes30d,
			"investigated_30d": item.Investigated30d,
			"no_fault_30d":     item.NoFault30d,
		}
	}
	brief, err := json.Marshal(statistics)
	if err != nil {
		return "", nil, err
	}
	sys := `你是 SRE 告警降噪专家。根据匿名告警统计，输出简洁的整体总结与每条规则的一句话建议。用输入的 index 对应各条建议，不推测规则名称，不把无故障判断等同于已确认的误报。
只输出严格 JSON：{"summary": "...", "diagnoses": {"1": "...", "2": "..."}}。`
	switch {
	case strings.HasPrefix(strings.ToLower(lang), "en"):
		sys += " Respond in concise English."
	case strings.EqualFold(lang, "zh-TW"):
		sys += " 請使用繁體中文。"
	}
	resp, err := client.Chat(cCtx, llm.Request{
		System:    sys,
		Messages:  []llm.Message{{Role: llm.RoleUser, Text: string(brief)}},
		MaxTokens: 1024,
	}, nil)
	if err != nil {
		return "", nil, err
	}
	var parsed struct {
		Summary   string            `json:"summary"`
		Diagnoses map[string]string `json:"diagnoses"`
	}
	if err := json.Unmarshal([]byte(extractJSONBlock(resp.Text)), &parsed); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(parsed.Summary), parsed.Diagnoses, nil
}

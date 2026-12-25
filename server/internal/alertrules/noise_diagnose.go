package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/textutil"
)

// NoiseDiagnoseRequest asks Picus to rank noisy/flapping alert rules and suggest concrete patches.
type NoiseDiagnoseRequest struct {
	Limit    int    `json:"limit"`
	Language string `json:"language"`
}

// NoiseRecommendation is one actionable tuning suggestion with a 1-click backtestable candidate patch.
type NoiseRecommendation struct {
	Action         string          `json:"action"` // "increase_for" | "switch_to_anomaly" | "add_volume_guard" | "raise_floor" | "shadow_mode"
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

// NoiseDiagnoseResponse is returned by POST /api/v1/alert-rules/noise-diagnose.
type NoiseDiagnoseResponse struct {
	Items       []NoisyRuleDiagnosis `json:"items"`
	Total       int                  `json:"total"`
	Summary     string               `json:"summary"`
	LLMEnriched bool                 `json:"llm_enriched"`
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

// DiagnoseNoise inspects active custom & anomaly rules together with PostgreSQL firing/investigation
// statistics, ranks noisy/flapping rules, and produces deterministic + optional LLM-enriched recommendations.
func (s *Service) DiagnoseNoise(ctx context.Context, req NoiseDiagnoseRequest) (NoiseDiagnoseResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	var items []NoisyRuleDiagnosis

	if pack := anomaly.Active(); pack != nil && len(pack.Rules) > 0 && s.pool != nil {
		alertNames := make(map[string]string, len(pack.Rules))
		byKey := make(map[string]anomaly.Resolved, len(pack.Rules))
		for _, r := range pack.Rules {
			alertNames[r.Rule.Name] = anomaly.AlertName(r.Rule.Name)
			byKey[r.Rule.Name] = r
		}
		statsMap, err := anomalyNoise(ctx, s.pool, alertNames)
		if err != nil {
			s.log.Warn("noise diagnose: read anomaly noise", "error", err)
		} else {
			for key, stats := range statsMap {
				r := byKey[key]
				if d, noisy := diagnoseAnomalyRule(r, stats); noisy {
					items = append(items, d)
				}
			}
		}
	}

	if s.pool != nil {
		customByName := map[string]customRule{}
		if cat := activeRules.Load(); cat != nil {
			for _, cr := range cat.rules {
				customByName[cr.Name] = cr
			}
		}
		loadedByName := map[string]v1.AlertingRule{}
		if s.rules != nil {
			groups, err := s.rules.AlertRules(ctx)
			if err != nil {
				s.log.Warn("noise diagnose: read prometheus alert rules", "error", err)
			} else {
				for _, g := range groups {
					if g.Name == anomaly.GroupName {
						continue
					}
					for _, raw := range g.Rules {
						if ar, ok := raw.(v1.AlertingRule); ok {
							if _, exists := loadedByName[ar.Name]; !exists {
								loadedByName[ar.Name] = ar
							}
						}
					}
				}
			}
		}
		anomalyNames := map[string]bool{}
		if pack := anomaly.Active(); pack != nil {
			for _, r := range pack.Rules {
				anomalyNames[anomaly.AlertName(r.Rule.Name)] = true
			}
		}
		incidentNoise, err := readIncidentRuleNoise(ctx, s.pool)
		if err != nil {
			s.log.Warn("noise diagnose: read incident rule noise", "error", err)
		} else {
			for ruleName, stats := range incidentNoise {
				if anomalyNames[ruleName] {
					continue
				}
				cr, isCustom := customByName[ruleName]
				ar, hasLoaded := loadedByName[ruleName]
				if d, noisy := diagnoseStandardRule(ruleName, cr, isCustom, ar, hasLoaded, stats); noisy {
					items = append(items, d)
				}
			}
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].NoiseScore != items[j].NoiseScore {
			return items[i].NoiseScore > items[j].NoiseScore
		}
		if items[i].Firings30d != items[j].Firings30d {
			return items[i].Firings30d > items[j].Firings30d
		}
		return items[i].RuleName < items[j].RuleName
	})
	if len(items) > limit {
		items = items[:limit]
	}
	if items == nil {
		items = []NoisyRuleDiagnosis{}
	}

	res := NoiseDiagnoseResponse{
		Items: items,
		Total: len(items),
	}
	if len(items) == 0 {
		res.Summary = "过去 30 天未发现明显抖动或高误报的告警规则，当前规则信噪比表现良好。"
		return res, nil
	}
	res.Summary = fmt.Sprintf("共识别 %d 条高频抖动或高误报规则，最高噪声分 %d（%s），已为每条规则生成可一键回测的调优候选补丁。",
		len(items), items[0].NoiseScore, items[0].RuleName)

	if s.models != nil {
		if client, _, err := s.models.Default(ctx, llm.PurposeChat); err == nil {
			if enrichedSummary, enrichedMap, err := enrichNoiseWithLLM(ctx, client, items, req.Language); err == nil {
				if enrichedSummary != "" {
					res.Summary = enrichedSummary
				}
				for i := range res.Items {
					if diag, ok := enrichedMap[res.Items[i].RuleKey]; ok && diag != "" {
						res.Items[i].Diagnosis = diag
					}
				}
				res.LLMEnriched = true
			}
		}
	}
	return res, nil
}

func readIncidentRuleNoise(ctx context.Context, pool interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (map[string]AnomalyNoise, error) {
	const sql = `WITH firings AS (
		SELECT i.rule, g.starts_at, g.ends_at
		FROM incidents i
		JOIN incident_alert_generations g ON g.incident_id = i.id
		WHERE i.rule <> ''
		  AND (g.starts_at >= now() - interval '30 days' OR g.ends_at >= now() - interval '30 days')
	), firing_counts AS (
		SELECT rule,
			count(*) FILTER (WHERE starts_at BETWEEN now() - interval '7 days' AND now()) AS firings_7d,
			count(*) FILTER (WHERE starts_at BETWEEN now() - interval '30 days' AND now()) AS firings_30d,
			count(*) FILTER (WHERE ends_at BETWEEN now() - interval '30 days' AND now()) AS ended,
			COALESCE(sum(extract(epoch FROM ends_at - starts_at))
				FILTER (WHERE ends_at BETWEEN now() - interval '30 days' AND now()), 0)::float8 AS seconds
		FROM firings
		GROUP BY rule
	), latest_reports AS (
		SELECT DISTINCT ON (r.incident_id) i.rule, r.status, r.no_fault
		FROM incidents i
		JOIN investigation_reports r ON r.incident_id = i.id
		WHERE i.rule <> ''
		  AND r.finished_at BETWEEN now() - interval '30 days' AND now()
		  AND r.manual_review IS NULL
		ORDER BY r.incident_id, r.finished_at DESC, r.id DESC
	), investigations AS (
		SELECT rule, count(*) AS investigated,
			count(*) FILTER (WHERE no_fault <> '') AS no_fault,
			count(*) FILTER (WHERE status = 'confirmed') AS confirmed
		FROM latest_reports
		GROUP BY rule
	)
	SELECT f.rule, f.firings_7d, f.firings_30d, f.ended, f.seconds,
		COALESCE(i.investigated, 0), COALESCE(i.no_fault, 0), COALESCE(i.confirmed, 0)
	FROM firing_counts f
	LEFT JOIN investigations i USING (rule)
	WHERE f.firings_30d > 0`

	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	out := map[string]AnomalyNoise{}
	var rule string
	var n AnomalyNoise
	var ended int
	var seconds float64
	if _, err := pgx.ForEachRow(rows, []any{&rule, &n.Firings7d, &n.Firings30d, &ended, &seconds, &n.Investigated30d, &n.NoFault30d, &n.Confirmed30d}, func() error {
		n.AvgMinutes30d = nil
		if ended > 0 {
			mins := seconds / (60 * float64(ended))
			n.AvgMinutes30d = &mins
		}
		out[rule] = n
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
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

	var reasons []string
	var recs []NoiseRecommendation
	baseDraft := map[string]any{
		"name":            r.Rule.Name,
		"title":           r.Rule.Title,
		"category":        string(r.Rule.Category),
		"form":            string(r.Rule.Form),
		"signal":          r.Rule.Signal.Expr,
		"by":              r.Rule.Signal.By,
		"unit":            r.Rule.Signal.Unit,
		"mode":            r.Rule.Mode,
		"severity":        r.Severity,
		"for":             r.Profile.Detect.For.String(),
		"ratio":           r.Profile.Detect.Ratio,
		"baseline_window": r.Profile.Baseline.Window.String(),
	}
	if r.Rule.Family != "" {
		baseDraft["family"] = r.Rule.Family
	}
	if r.Profile.Detect.AbsoluteMin != nil {
		baseDraft["absolute_min"] = *r.Profile.Detect.AbsoluteMin
	}

	if stats.AvgMinutes30d != nil && *stats.AvgMinutes30d < 5.0 {
		reasons = append(reasons, fmt.Sprintf("平均持续仅 %.1f 分钟（短时尖刺抖动）", *stats.AvgMinutes30d))
		patch := cloneMap(baseDraft)
		nextFor := max(time.Duration(r.Profile.Detect.For)*2, 5*time.Minute)
		if nextFor > 30*time.Minute {
			nextFor = 30 * time.Minute
		}
		patch["for"] = nextFor.String()
		raw, _ := json.Marshal(patch)
		recs = append(recs, NoiseRecommendation{
			Action:         "increase_for",
			Title:          "拉长持续时间（for）过滤瞬时毛刺",
			Reason:         fmt.Sprintf("当前平均触发时长 %.1f 分钟，建议将 for 提升至 %s。", *stats.AvgMinutes30d, nextFor),
			BacktestKind:   "anomaly",
			CandidatePatch: raw,
		})
	}
	if r.Rule.Volume == nil && (r.Rule.Category == anomaly.CategoryLatency || r.Rule.Category == anomaly.CategoryErrorRate) {
		reasons = append(reasons, "缺少最小流量保护（低流量样本易误报）")
		patch := cloneMap(baseDraft)
		patch["volume"] = map[string]any{"expr": r.Rule.Signal.Expr, "min": 1.0}
		raw, _ := json.Marshal(patch)
		recs = append(recs, NoiseRecommendation{
			Action:         "add_volume_guard",
			Title:          "补充最小流量保护（volume_min）",
			Reason:         "延迟/错误率规则在低流量时段波动剧烈，建议配置最小流量门槛过滤低量误报。",
			BacktestKind:   "anomaly",
			CandidatePatch: raw,
		})
	}
	if stats.Firings7d >= 4 || stats.Firings30d >= 10 {
		reasons = append(reasons, fmt.Sprintf("近 7 天触发 %d 次 / 30 天 %d 次", stats.Firings7d, stats.Firings30d))
		patch := cloneMap(baseDraft)
		patch["ratio"] = r.Profile.Detect.Ratio * 1.25
		if r.Profile.Detect.AbsoluteMin != nil {
			patch["absolute_min"] = *r.Profile.Detect.AbsoluteMin * 1.5
		}
		raw, _ := json.Marshal(patch)
		recs = append(recs, NoiseRecommendation{
			Action:         "raise_floor",
			Title:          "提高基线倍数与绝对下限",
			Reason:         "触发频次偏高，建议适度提高 ratio 与 absolute_min 以降低日常波动告警。",
			BacktestKind:   "anomaly",
			CandidatePatch: raw,
		})
	}
	if !r.Shadow && stats.Investigated30d > 0 && falseRatio >= 0.4 {
		reasons = append(reasons, fmt.Sprintf("AI 调查确认无故障占比 %.0f%%（%d/%d）", falseRatio*100, stats.NoFault30d, stats.Investigated30d))
		patch := cloneMap(baseDraft)
		patch["mode"] = anomaly.ModeShadow
		raw, _ := json.Marshal(patch)
		recs = append(recs, NoiseRecommendation{
			Action:         "shadow_mode",
			Title:          "切回影子模式（shadow）继续观察调优",
			Reason:         "该规则近期误报率偏高，建议先切换至 shadow 模式避免干扰值班告警。",
			BacktestKind:   "anomaly",
			CandidatePatch: raw,
		})
	}
	if len(recs) == 0 {
		patch := cloneMap(baseDraft)
		patch["ratio"] = r.Profile.Detect.Ratio * 1.2
		raw, _ := json.Marshal(patch)
		recs = append(recs, NoiseRecommendation{
			Action:         "raise_floor",
			Title:          "适度放宽检测阈值",
			Reason:         "建议通过回测适当提高基线倍数以减少噪声。",
			BacktestKind:   "anomaly",
			CandidatePatch: raw,
		})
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
		Diagnosis:       strings.Join(reasons, "；"),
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
	forStr := "5m"
	if isCustom {
		source = "custom"
		key = "custom:" + cr.Name
		severity = cr.Severity
		expr = cr.Expr
		if cr.For != "" {
			forStr = cr.For
		}
	} else if hasLoaded {
		expr = strings.TrimSpace(ar.Query)
		if sev := strings.TrimSpace(string(ar.Labels["severity"])); incidentSeverity(sev) != "" {
			severity = sev
		}
		if ar.Duration > 0 {
			if d := model.Duration(time.Duration(ar.Duration * float64(time.Second))); d > 0 {
				forStr = d.String()
			}
		}
	}

	var reasons []string
	var recs []NoiseRecommendation
	if stats.AvgMinutes30d != nil && *stats.AvgMinutes30d < 5.0 {
		reasons = append(reasons, fmt.Sprintf("平均持续仅 %.1f 分钟（频繁抖动）", *stats.AvgMinutes30d))
		raw, _ := json.Marshal(map[string]any{
			"name":     ruleName,
			"expr":     expr,
			"for":      "10m",
			"severity": severity,
		})
		recs = append(recs, NoiseRecommendation{
			Action:         "increase_for",
			Title:          "延长持续时间（for）至 10m",
			Reason:         fmt.Sprintf("近 30 天平均仅持续 %.1f 分钟即恢复，延长 for 可显著降低瞬时抖动。", *stats.AvgMinutes30d),
			BacktestKind:   "custom",
			CandidatePatch: raw,
		})
	}
	if stats.Firings7d >= 4 || (stats.Investigated30d > 0 && falseRatio >= 0.4) {
		if stats.Firings7d >= 4 {
			reasons = append(reasons, fmt.Sprintf("近 7 天触发 %d 次", stats.Firings7d))
		}
		if stats.Investigated30d > 0 && falseRatio >= 0.4 {
			reasons = append(reasons, fmt.Sprintf("无故障误报占比 %.0f%%", falseRatio*100))
		}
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
	if len(recs) == 0 {
		raw, _ := json.Marshal(map[string]any{
			"name":     ruleName,
			"expr":     expr,
			"for":      forStr,
			"severity": severity,
		})
		recs = append(recs, NoiseRecommendation{
			Action:         "increase_for",
			Title:          "复核并延长持续时间",
			Reason:         "建议通过历史回测验证触发窗口，适当提高阈值或延长 for。",
			BacktestKind:   "custom",
			CandidatePatch: raw,
		})
	}
	if len(reasons) == 0 {
		reasons = append(reasons, fmt.Sprintf("近 30 天触发 %d 次", stats.Firings30d))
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
		Diagnosis:       strings.Join(reasons, "；"),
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
	category, unit, form, by, absMin := inferAnomalyShape(ruleName, signalExpr)
	patch := map[string]any{
		"name":            sanitizeAnomalyRuleName(ruleName),
		"title":           textutil.ClipRunes(ruleName+" 动态基线", 64),
		"category":        category,
		"form":            form,
		"signal":          signalExpr,
		"by":              by,
		"unit":            unit,
		"mode":            anomaly.ModeShadow,
		"severity":        severity,
		"for":             "5m",
		"ratio":           1.5,
		"absolute_min":    absMin,
		"baseline_window": "1d",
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

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func enrichNoiseWithLLM(ctx context.Context, client llm.Client, items []NoisyRuleDiagnosis, lang string) (string, map[string]string, error) {
	cCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	brief, _ := json.Marshal(items)
	sys := `你是 SRE 告警降噪专家。根据输入的告警噪声统计 JSON，输出简洁的整体总结与每条规则的一句话诊断优化建议。
只输出严格 JSON：{"summary": "...", "diagnoses": {"<rule_key>": "..."}}。`
	if strings.HasPrefix(strings.ToLower(lang), "en") {
		sys += " Respond in concise English."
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

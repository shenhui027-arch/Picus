package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/auth"
	"picus/internal/httpapi"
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
	Peak            float64           `json:"peak"`
	Labels          map[string]string `json:"labels"`
}

// BacktestResult is returned by POST /api/v1/alert-rules/backtest.
type BacktestResult struct {
	Valid                 bool                   `json:"valid"`
	Issues                []string               `json:"issues"`
	GeneratedPromQL       string                 `json:"generated_promql"`
	RecordingRules        []string               `json:"recording_rules,omitempty"`
	Window                string                 `json:"window"`
	PrometheusAvailable   bool                   `json:"prometheus_available"`
	PrometheusUnavailable bool                   `json:"prometheus_unavailable,omitempty"`
	FiringCount           int                    `json:"firing_count"`
	FiringWindows         []BacktestFiringWindow `json:"firing_windows"`
	SeriesCount           int                    `json:"series_count"`
	CardinalityRisk       string                 `json:"cardinality_risk"` // "low" | "medium" | "high"
	NoiseGrade            string                 `json:"noise_grade"`      // "low" | "medium" | "high" | "unknown"
	Summary               string                 `json:"summary"`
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
		return "24h", 24 * time.Hour, 2 * time.Minute, true
	case "6h":
		return "6h", 6 * time.Hour, time.Minute, true
	case "7d":
		return "7d", 7 * 24 * time.Hour, 10 * time.Minute, true
	default:
		return raw, 0, 0, false
	}
}

// Backtest validates a custom or anomaly rule and evaluates it over Prometheus history.
func (s *Service) Backtest(ctx context.Context, req BacktestRequest) BacktestResult {
	winLabel, winDur, step, winOK := parseBacktestWindow(req.Window)
	res := BacktestResult{
		Issues:          []string{},
		Window:          winLabel,
		FiringWindows:   []BacktestFiringWindow{},
		CardinalityRisk: "low",
		NoiseGrade:      "unknown",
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
		return s.backtestCustom(ctx, req.Rule, winLabel, winDur, step)
	case "anomaly":
		return s.backtestAnomaly(ctx, req.Rule, winLabel, winDur, step)
	default:
		res.Issues = append(res.Issues, "kind 必须是 custom 或 anomaly")
		res.Summary = "不支持的规则类型"
		return res
	}
}

func (s *Service) backtestCustom(ctx context.Context, raw json.RawMessage, winLabel string, winDur, step time.Duration) BacktestResult {
	res := BacktestResult{
		Issues:          []string{},
		Window:          winLabel,
		FiringWindows:   []BacktestFiringWindow{},
		CardinalityRisk: "low",
		NoiseGrade:      "unknown",
	}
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
	if problem != nil {
		res.Issues = append(res.Issues, problem.Message)
	}
	if _, err := parser.ParseExpr(in.Expr); err != nil && problem == nil {
		res.Issues = append(res.Issues, "PromQL 语法错误："+err.Error())
	}
	if len(res.Issues) == 0 {
		// Also validate via rulefmt.Parse (which invokes rulefmt.RuleNode.Validate).
		if _, _, err := renderRules([]ruleSpec{spec}); err != nil {
			res.Issues = append(res.Issues, err.Error())
		}
	}
	res.GeneratedPromQL = spec.Expr
	if len(res.Issues) > 0 {
		res.Summary = "规则校验未通过：" + strings.Join(res.Issues, "；")
		return res
	}
	res.Valid = true

	var forDur time.Duration
	if spec.For != "" {
		if d, err := model.ParseDuration(spec.For); err == nil {
			forDur = time.Duration(d)
		}
	}

	series, available, errMsg := s.promQueryRange(ctx, spec.Expr, winDur, step)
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
	res.SeriesCount = len(series)
	res.CardinalityRisk = classifyCardinality(res.SeriesCount)
	windows := extractCustomFiringWindows(series, forDur, step)
	res.FiringWindows = windows
	res.FiringCount = len(windows)
	res.NoiseGrade = classifyNoise(windows, winDur)
	res.Summary = formatBacktestSummary(res, "自定义规则")
	return res
}

type promSample struct {
	ts  time.Time
	val float64
}

type promSeries struct {
	labels  map[string]string
	samples []promSample
}

func (s *Service) promQueryRange(ctx context.Context, expr string, winDur, step time.Duration) ([]promSeries, bool, string) {
	source := s.prometheusSource()
	if strings.TrimSpace(source.URL) == "" {
		return nil, false, ""
	}
	qCtx, cancel := context.WithTimeout(ctx, promQueryTimeout)
	defer cancel()
	end := time.Now().Truncate(time.Second)
	start := end.Add(-winDur)
	params := url.Values{
		"query": {expr},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.Itoa(int(step.Seconds()))},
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
	if err := s.promGetJSON(qCtx, source, "/api/v1/query_range", params, &resp); err != nil {
		return nil, false, err.Error()
	}
	if resp.Status != "success" {
		return nil, false, resp.Error
	}
	out := make([]promSeries, 0, len(resp.Data.Result))
	for _, r := range resp.Data.Result {
		ps := promSeries{
			labels:  r.Metric,
			samples: make([]promSample, 0, len(r.Values)),
		}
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
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			ps.samples = append(ps.samples, promSample{
				ts:  time.Unix(int64(tsNum), int64((tsNum-math.Floor(tsNum))*1e9)).UTC(),
				val: v,
			})
		}
		if len(ps.samples) > 0 {
			out = append(out, ps)
		}
	}
	return out, true, ""
}

func extractCustomFiringWindows(series []promSeries, forDur, step time.Duration) []BacktestFiringWindow {
	maxGap := step*2 + time.Second
	var windows []BacktestFiringWindow
	for _, ps := range series {
		if len(ps.samples) == 0 {
			continue
		}
		start := ps.samples[0].ts
		prev := start
		peak := ps.samples[0].val
		flush := func() {
			dur := prev.Sub(start)
			if dur >= forDur {
				dSec := int64(dur.Seconds())
				if dSec == 0 {
					dSec = int64(step.Seconds())
				}
				windows = append(windows, BacktestFiringWindow{
					Start:           start,
					End:             prev,
					DurationSeconds: dSec,
					Peak:            peak,
					Labels:          ps.labels,
				})
			}
		}
		for i := 1; i < len(ps.samples); i++ {
			cur := ps.samples[i]
			if cur.ts.Sub(prev) > maxGap {
				flush()
				start = cur.ts
				peak = cur.val
			} else if cur.val > peak {
				peak = cur.val
			}
			prev = cur.ts
		}
		flush()
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].Start.After(windows[j].Start) })
	if len(windows) > 50 {
		windows = windows[:50]
	}
	return windows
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

func classifyNoise(windows []BacktestFiringWindow, winDur time.Duration) string {
	days := winDur.Hours() / 24.0
	if days <= 0 {
		days = 1
	}
	perDay := float64(len(windows)) / days
	shortBursts := 0
	for _, w := range windows {
		if w.DurationSeconds < 180 {
			shortBursts++
		}
	}
	switch {
	case perDay >= 6 || (len(windows) >= 4 && shortBursts*2 >= len(windows)):
		return "high"
	case perDay >= 2:
		return "medium"
	default:
		return "low"
	}
}

func formatBacktestSummary(res BacktestResult, label string) string {
	if res.FiringCount == 0 {
		return fmt.Sprintf("%s校验通过：过去 %s 内覆盖 %d 条时间序列，未触发告警（噪声评级：%s，基数风险：%s）。",
			label, res.Window, res.SeriesCount, res.NoiseGrade, res.CardinalityRisk)
	}
	return fmt.Sprintf("%s校验通过：过去 %s 内覆盖 %d 条时间序列，预计触发 %d 次告警（噪声评级：%s，基数风险：%s）。",
		label, res.Window, res.SeriesCount, res.FiringCount, res.NoiseGrade, res.CardinalityRisk)
}

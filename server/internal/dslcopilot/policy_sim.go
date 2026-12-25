package dslcopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	amlabels "github.com/prometheus/alertmanager/pkg/labels"

	"picus/internal/alertpolicy"
)

const (
	defaultLookbackDays = 7
	maxLookbackDays     = 30
	maxReplayedReal     = 200
	maxSyntheticAlerts  = 200
	maxSampleOutput     = 100
	maxSilenceMatchers  = 10
)

// SyntheticAlert is a caller-supplied alert injected alongside real historical alerts during replay.
type SyntheticAlert struct {
	Alertname string            `json:"alertname"`
	Severity  string            `json:"severity"`
	Service   string            `json:"service,omitempty"`
	Instance  string            `json:"instance,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	FiredAt   string            `json:"fired_at,omitempty"`
}

// SimulatePolicyRequest describes a dry-run simulation for policy, inhibit, silence, or interval.
type SimulatePolicyRequest struct {
	Kind            string           `json:"kind"` // "policy" | "inhibit" | "silence" | "interval"
	Candidate       json.RawMessage  `json:"candidate"`
	LookbackDays    int              `json:"lookback_days,omitempty"`
	SyntheticAlerts []SyntheticAlert `json:"synthetic_alerts,omitempty"`
}

// PolicySimSample captures the before/after effect of a candidate rule on one replayed alert.
type PolicySimSample struct {
	Alertname    string            `json:"alertname"`
	Severity     string            `json:"severity"`
	Service      string            `json:"service"`
	Labels       map[string]string `json:"labels"`
	BeforeAction string            `json:"before_action"`
	AfterAction  string            `json:"after_action"`
	MatchedRule  string            `json:"matched_rule,omitempty"`
	InhibitedBy  string            `json:"inhibited_by,omitempty"`
	Changed      bool              `json:"changed"`
}

// SimulatePolicyResponse summarizes the dry-run replay results and safety evaluation.
type SimulatePolicyResponse struct {
	Valid               bool              `json:"valid"`
	Issues              []string          `json:"issues"`
	LookbackDays        int               `json:"lookback_days"`
	TotalReplayed       int               `json:"total_replayed"`
	RealAlertCount      int               `json:"real_alert_count"`
	SyntheticCount      int               `json:"synthetic_count"`
	ReroutedCount       int               `json:"rerouted_count"`
	NewlySilencedCount  int               `json:"newly_silenced_count"`
	NewlyInhibitedCount int               `json:"newly_inhibited_count"`
	P1AffectedCount     int               `json:"p1_affected_count"`
	RiskLevel           string            `json:"risk_level"` // "low" | "medium" | "high"
	RiskWarnings        []string          `json:"risk_warnings"`
	Samples             []PolicySimSample `json:"samples"`
}

// SilenceMatcherSpec accepts either Alertmanager/Picus silence format or alertpolicy Matcher format.
type SilenceMatcherSpec struct {
	Name    string `json:"name,omitempty"`
	Label   string `json:"label,omitempty"`
	Op      string `json:"op,omitempty"`
	Value   string `json:"value"`
	IsRegex *bool  `json:"is_regex,omitempty"`
	IsEqual *bool  `json:"is_equal,omitempty"`
}

// SilenceCandidate is the structured silence candidate accepted by simulate and emitted by AI draft.
type SilenceCandidate struct {
	Comment  string               `json:"comment,omitempty"`
	Duration string               `json:"duration,omitempty"`
	StartsAt string               `json:"starts_at,omitempty"`
	EndsAt   string               `json:"ends_at,omitempty"`
	Matchers []SilenceMatcherSpec `json:"matchers"`
}

type replayedAlert struct {
	Alertname string
	Severity  string
	Service   string
	Labels    map[string]string
	FiredAt   time.Time
	Synthetic bool
}

type evalOutcome struct {
	action      string
	matchedRule string
	inhibitedBy string
	silenced    bool
	inhibited   bool
	dropped     bool
	muted       bool
}

type compiledCandidate struct {
	afterPolicies          *alertpolicy.Policies
	afterInhibits          []alertpolicy.InhibitRule
	afterIntervals         *alertpolicy.Intervals
	candidateSilence       amlabels.Matchers
	candidateIntervalName  string
	candidateInhibitTarget amlabels.Matchers
	candidateInhibitName   string
	issues                 []string
	warnings               []string
}

// SimulatePolicy replays real recent alerts and synthetic alerts against both the current active
// policy/inhibit/interval configuration and the proposed candidate, never mutating live state.
func (s *Service) SimulatePolicy(ctx context.Context, req SimulatePolicyRequest) (SimulatePolicyResponse, error) {
	kind, lookback, err := validateSimulateRequest(req)
	if err != nil {
		return SimulatePolicyResponse{}, err
	}
	res := SimulatePolicyResponse{
		LookbackDays: lookback,
		Issues:       []string{},
		RiskLevel:    "low",
		RiskWarnings: []string{},
		Samples:      []PolicySimSample{},
	}
	if len(strings.TrimSpace(string(req.Candidate))) == 0 || string(req.Candidate) == "null" {
		res.Issues = append(res.Issues, "candidate 不能为空")
		return res, nil
	}

	realAlerts, err := s.loadRecentAlerts(ctx, lookback)
	if err != nil {
		return SimulatePolicyResponse{}, fmt.Errorf("load recent alerts: %w", err)
	}
	syntheticAlerts, synIssues := s.normalizeSyntheticAlerts(req.SyntheticAlerts)
	if len(synIssues) > 0 {
		res.Issues = append(res.Issues, synIssues...)
		return res, nil
	}

	all := make([]replayedAlert, 0, len(realAlerts)+len(syntheticAlerts))
	all = append(all, realAlerts...)
	all = append(all, syntheticAlerts...)
	res.RealAlertCount = len(realAlerts)
	res.SyntheticCount = len(syntheticAlerts)
	res.TotalReplayed = len(all)

	basePolicies := currentPoliciesSnapshot()
	baseInhibits := currentInhibitsSnapshot()
	baseIntervals := currentIntervalsSnapshot()

	cand := compileCandidate(kind, req.Candidate, basePolicies, baseInhibits, baseIntervals)
	if len(cand.issues) > 0 {
		res.Issues = cand.issues
		return res, nil
	}
	res.Valid = true
	res.RiskWarnings = append(res.RiskWarnings, cand.warnings...)

	before := evaluateBatch(all, basePolicies, baseInhibits, baseIntervals, nil, "")
	after := evaluateBatch(all, cand.afterPolicies, cand.afterInhibits, cand.afterIntervals, cand.candidateSilence, cand.candidateIntervalName)

	p1Suppressed, p1TargetRisk := tallyReplayDiff(&res, kind, all, before, after, cand.candidateInhibitTarget)
	assessPolicyRisk(&res, kind, p1Suppressed, p1TargetRisk, cand.candidateInhibitName)
	return res, nil
}

func validateSimulateRequest(req SimulatePolicyRequest) (string, int, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "policy", "inhibit", "silence", "interval":
	default:
		return "", 0, invalidInput("dslcopilot.invalid_kind", "kind 必须是 policy、inhibit、silence 或 interval")
	}
	lookback := req.LookbackDays
	if lookback == 0 {
		lookback = defaultLookbackDays
	}
	if lookback < 1 || lookback > maxLookbackDays {
		return "", 0, invalidInput("dslcopilot.invalid_lookback", "lookback_days 必须在 1 到 30 之间")
	}
	if len(req.SyntheticAlerts) > maxSyntheticAlerts {
		return "", 0, invalidInput("dslcopilot.too_many_synthetic", "synthetic_alerts 数量不能超过 200")
	}
	return kind, lookback, nil
}

func tallyReplayDiff(
	res *SimulatePolicyResponse,
	kind string,
	all []replayedAlert,
	before, after []evalOutcome,
	candidateInhibitTarget amlabels.Matchers,
) (p1Suppressed, p1TargetRisk int) {
	changedSamples := make([]PolicySimSample, 0)
	unchangedSamples := make([]PolicySimSample, 0)

	for i, a := range all {
		b, af := before[i], after[i]
		changed := b.action != af.action || b.matchedRule != af.matchedRule || b.inhibitedBy != af.inhibitedBy
		p1 := isP1OrCritical(a.Severity, a.Labels)

		if changed {
			switch {
			case (af.silenced || af.muted) && !(b.silenced || b.muted):
				res.NewlySilencedCount++
			case af.inhibited && !b.inhibited:
				res.NewlyInhibitedCount++
			default:
				res.ReroutedCount++
			}
			if p1 {
				res.P1AffectedCount++
				if (af.silenced && !b.silenced) || (af.inhibited && !b.inhibited) || (af.muted && !b.muted) || (af.dropped && !b.dropped) {
					p1Suppressed++
				}
			}
		}

		if kind == "inhibit" && p1 && len(candidateInhibitTarget) > 0 && matchAll(candidateInhibitTarget, a.Labels) {
			p1TargetRisk++
		}

		sample := PolicySimSample{
			Alertname:    a.Alertname,
			Severity:     a.Severity,
			Service:      a.Service,
			Labels:       maps.Clone(a.Labels),
			BeforeAction: b.action,
			AfterAction:  af.action,
			MatchedRule:  af.matchedRule,
			InhibitedBy:  af.inhibitedBy,
			Changed:      changed,
		}
		if changed {
			changedSamples = append(changedSamples, sample)
		} else {
			unchangedSamples = append(unchangedSamples, sample)
		}
	}

	for _, sample := range changedSamples {
		if len(res.Samples) >= maxSampleOutput {
			break
		}
		res.Samples = append(res.Samples, sample)
	}
	for _, sample := range unchangedSamples {
		if len(res.Samples) >= maxSampleOutput {
			break
		}
		res.Samples = append(res.Samples, sample)
	}
	return p1Suppressed, p1TargetRisk
}

func assessPolicyRisk(res *SimulatePolicyResponse, kind string, p1Suppressed, p1TargetRisk int, candidateInhibitName string) {
	if p1Suppressed > 0 {
		res.RiskLevel = "high"
		res.RiskWarnings = append(res.RiskWarnings,
			fmt.Sprintf("高危：候选规则将导致 %d 条 P1/critical 告警被静默、抑制或丢弃，存在严重故障漏报风险", p1Suppressed))
	}
	if kind == "inhibit" && p1TargetRisk > 0 && p1Suppressed == 0 {
		res.RiskLevel = "high"
		res.RiskWarnings = append(res.RiskWarnings,
			fmt.Sprintf("高危：抑制规则 %q 的 target 条件命中了 %d 条 P1/critical 告警，当 source 条件同时触发时将抑制严重告警", candidateInhibitName, p1TargetRisk))
	}

	totalChanged := res.ReroutedCount + res.NewlySilencedCount + res.NewlyInhibitedCount
	if res.TotalReplayed >= 5 && res.NewlySilencedCount*2 > res.TotalReplayed {
		res.RiskLevel = "high"
		res.RiskWarnings = append(res.RiskWarnings,
			fmt.Sprintf("高危：超过一半的历史告警（%d/%d）将被新增静默或屏蔽，请收窄匹配条件", res.NewlySilencedCount, res.TotalReplayed))
	}

	if res.RiskLevel != "high" {
		switch {
		case res.P1AffectedCount > 0:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：%d 条 P1/critical 告警的通知路由将发生变化，请核对目标通知通道", res.P1AffectedCount))
		case res.TotalReplayed > 0 && totalChanged*5 > res.TotalReplayed:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：有 %d/%d 条回放告警受影响，建议核对受影响样例", totalChanged, res.TotalReplayed))
		case res.NewlySilencedCount >= 5 || res.NewlyInhibitedCount >= 5:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：新增静默 %d 条、新增抑制 %d 条，请确认符合预期", res.NewlySilencedCount, res.NewlyInhibitedCount))
		}
	}
}

func (s *Service) loadRecentAlerts(ctx context.Context, lookbackDays int) ([]replayedAlert, error) {
	if s.alertLoader != nil {
		return s.alertLoader(ctx, lookbackDays)
	}
	if s.deps.Pool == nil {
		return nil, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.deps.Pool.Query(queryCtx, `
		SELECT COALESCE(NULLIF(a.labels->>'alertname', ''), NULLIF(i.rule, ''), i.title),
		       i.severity,
		       COALESCE(NULLIF(a.labels->>'service', ''), i.service),
		       COALESCE(a.labels, i.labels),
		       COALESCE(a.starts_at, i.started_at)
		  FROM incidents i
		  LEFT JOIN incident_alerts a ON a.incident_id = i.id
		 WHERE COALESCE(a.starts_at, i.started_at) >= now() - make_interval(days => $1)
		 ORDER BY COALESCE(a.starts_at, i.started_at) DESC, i.id DESC
		 LIMIT $2`, lookbackDays, maxReplayedReal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]replayedAlert, 0)
	for rows.Next() {
		var (
			alertname string
			severity  string
			service   string
			labels    map[string]string
			firedAt   time.Time
		)
		if err := rows.Scan(&alertname, &severity, &service, &labels, &firedAt); err != nil {
			return nil, err
		}
		out = append(out, normalizeAlert(alertname, severity, service, "", labels, firedAt, false))
	}
	return out, rows.Err()
}

func (s *Service) normalizeSyntheticAlerts(inputs []SyntheticAlert) ([]replayedAlert, []string) {
	now := s.now()
	out := make([]replayedAlert, 0, len(inputs))
	var issues []string
	for i, in := range inputs {
		firedAt := now
		if strings.TrimSpace(in.FiredAt) != "" {
			parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(in.FiredAt))
			if err != nil {
				issues = append(issues, fmt.Sprintf("synthetic_alerts[%d].fired_at 不是合法的 RFC3339 时间", i))
				continue
			}
			firedAt = parsed
		}
		out = append(out, normalizeAlert(in.Alertname, in.Severity, in.Service, in.Instance, in.Labels, firedAt, true))
	}
	return out, issues
}

func normalizeAlert(alertname, severity, service, instance string, raw map[string]string, firedAt time.Time, synthetic bool) replayedAlert {
	lbls := make(map[string]string, len(raw)+4)
	for k, v := range raw {
		lbls[k] = v
	}
	if alertname == "" {
		alertname = lbls["alertname"]
	}
	if alertname != "" && lbls["alertname"] == "" {
		lbls["alertname"] = alertname
	}
	if severity == "" {
		severity = lbls["severity"]
	}
	if severity != "" && lbls["severity"] == "" {
		lbls["severity"] = severity
	}
	if service == "" {
		service = lbls["service"]
	}
	if service != "" && lbls["service"] == "" {
		lbls["service"] = service
	}
	if instance != "" && lbls["instance"] == "" {
		lbls["instance"] = instance
	}
	return replayedAlert{
		Alertname: alertname,
		Severity:  severity,
		Service:   service,
		Labels:    lbls,
		FiredAt:   firedAt,
		Synthetic: synthetic,
	}
}

func isP1OrCritical(severity string, labels map[string]string) bool {
	check := func(v string) bool {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "p1", "critical", "sev1", "sev-1", "fatal", "emergency", "disaster":
			return true
		default:
			return false
		}
	}
	return check(severity) || check(labels["severity"]) || check(labels["priority"])
}

func currentPoliciesSnapshot() *alertpolicy.Policies {
	if p := alertpolicy.Active(); p != nil && len(p.Entries) > 0 {
		return p
	}
	all := []string{"*"}
	p, _ := alertpolicy.Build([]alertpolicy.PolicyEntry{{Name: "default", Channels: &all}}, nil)
	return p
}

func currentInhibitsSnapshot() []alertpolicy.InhibitRule {
	return slices.Clone(alertpolicy.ActiveInhibits())
}

func currentIntervalsSnapshot() *alertpolicy.Intervals {
	if iv := alertpolicy.ActiveIntervals(); iv != nil {
		return &alertpolicy.Intervals{Entries: slices.Clone(iv.Entries)}
	}
	return &alertpolicy.Intervals{}
}

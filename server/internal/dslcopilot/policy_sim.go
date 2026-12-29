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
	"picus/internal/silences"
)

const (
	defaultLookbackDays = 7
	maxLookbackDays     = 30
	maxReplayedReal     = 200
	maxSyntheticAlerts  = 200
	maxSampleOutput     = 100
)

// SyntheticAlert is a caller-supplied alert injected alongside real historical alerts during replay.
type SyntheticAlert struct {
	Alertname string            `json:"alertname"`
	Severity  string            `json:"severity"`
	Service   string            `json:"service,omitempty"`
	Instance  string            `json:"instance,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	FiredAt   string            `json:"fired_at,omitempty"`
	EndsAt    string            `json:"ends_at,omitempty"`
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
	FiredAt      time.Time         `json:"fired_at"`
	EndsAt       *time.Time        `json:"ends_at,omitempty"`
	Unknown      bool              `json:"unknown,omitempty"`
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

// ReplayCoverage describes historical targets, independently of synthetic inputs
// and the smaller list of examples returned for display.
type ReplayCoverage struct {
	WindowStart      time.Time `json:"window_start"`
	WindowEnd        time.Time `json:"window_end"`
	RealAlertTotal   int       `json:"real_alert_total"`
	TargetsTruncated bool      `json:"targets_truncated"`
	SourcesTruncated bool      `json:"sources_truncated"`
	Complete         bool      `json:"complete"`
}

// SimulatePolicyResponse summarizes the dry-run replay results and safety evaluation.
type SimulatePolicyResponse struct {
	Valid               bool              `json:"valid"`
	Issues              []string          `json:"issues"`
	LookbackDays        int               `json:"lookback_days"`
	Coverage            *ReplayCoverage   `json:"coverage,omitempty"`
	TotalReplayed       int               `json:"total_replayed"`
	RealAlertCount      int               `json:"real_alert_count"`
	SyntheticCount      int               `json:"synthetic_count"`
	ReroutedCount       int               `json:"rerouted_count"`
	NewlySilencedCount  int               `json:"newly_silenced_count"`
	NewlyInhibitedCount int               `json:"newly_inhibited_count"`
	P1AffectedCount     int               `json:"p1_affected_count"`
	UnknownCount        int               `json:"unknown_count"`
	RiskLevel           string            `json:"risk_level"` // "low" | "medium" | "high"
	RiskWarnings        []string          `json:"risk_warnings"`
	Samples             []PolicySimSample `json:"samples"`
}

// SilenceCandidate is the structured silence candidate accepted by simulate and emitted by AI draft.
type SilenceCandidate struct {
	Comment  string                 `json:"comment,omitempty"`
	Duration string                 `json:"duration,omitempty"`
	StartsAt string                 `json:"starts_at,omitempty"`
	EndsAt   string                 `json:"ends_at,omitempty"`
	Matchers []silences.MatcherSpec `json:"matchers"`
}

type replayedAlert struct {
	Alertname string
	Severity  string
	Service   string
	Labels    map[string]string
	FiredAt   time.Time
	EndsAt    *time.Time
	// A still-firing generation is known active through the database snapshot.
	// A superseded/reconciled one only supplies an upper bound on its end.
	activeThrough time.Time
	inactiveBy    *time.Time
	Synthetic     bool
}

type evalOutcome struct {
	action      string
	matchedRule string
	inhibitedBy string
	silenced    bool
	inhibited   bool
	dropped     bool
	muted       bool
	unknown     bool
}

type compiledCandidate struct {
	afterPolicies          *alertpolicy.Policies
	afterInhibits          []alertpolicy.InhibitRule
	afterIntervals         *alertpolicy.Intervals
	candidateSilence       *replaySilence
	candidateIntervalName  string
	candidateInhibitTarget amlabels.Matchers
	candidateInhibitName   string
	issues                 []string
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
		RiskLevel:    "medium",
		RiskWarnings: []string{},
		Samples:      []PolicySimSample{},
	}
	if len(strings.TrimSpace(string(req.Candidate))) == 0 || string(req.Candidate) == "null" {
		res.Issues = append(res.Issues, "candidate 不能为空")
		return res, nil
	}

	syntheticAlerts, synIssues := s.normalizeSyntheticAlerts(req.SyntheticAlerts)
	if len(synIssues) > 0 {
		res.Issues = append(res.Issues, synIssues...)
		return res, nil
	}
	basePolicies := currentPoliciesSnapshot()
	baseInhibits := currentInhibitsSnapshot()
	baseIntervals := currentIntervalsSnapshot()

	cand := compileCandidate(kind, req.Candidate, basePolicies, baseInhibits, baseIntervals)
	if len(cand.issues) > 0 {
		res.Issues = cand.issues
		return res, nil
	}
	res.Valid = true

	beforeRules := indexInhibits(baseInhibits)
	afterRules := beforeRules
	indices := beforeRules
	if kind == "inhibit" {
		afterRules = indexInhibits(cand.afterInhibits)
		indices = append(beforeRules, afterRules...)
	}
	realAlerts, coverage, err := s.loadReplayHistory(ctx, lookback, indices)
	if err != nil {
		return SimulatePolicyResponse{}, fmt.Errorf("load recent alerts: %w", err)
	}
	for _, a := range syntheticAlerts {
		indices.add(a)
	}
	targets := append(realAlerts, syntheticAlerts...)
	res.RealAlertCount = len(realAlerts)
	res.Coverage = coverage
	res.SyntheticCount = len(syntheticAlerts)
	res.TotalReplayed = len(targets)
	before := evaluateBatch(targets, basePolicies, beforeRules, baseIntervals, nil, "")
	after := evaluateBatch(targets, cand.afterPolicies, afterRules, cand.afterIntervals, cand.candidateSilence, cand.candidateIntervalName)

	p1Suppressed, p1TargetRisk := tallyReplayDiff(&res, kind, targets, before, after, cand.candidateInhibitTarget)
	coverage.TargetsTruncated = res.RealAlertCount < coverage.RealAlertTotal
	coverage.SourcesTruncated = slices.ContainsFunc(indices, func(r *indexedInhibit) bool { return !r.incompleteFrom.IsZero() })
	coverage.Complete = res.RealAlertCount > 0 && !coverage.TargetsTruncated && !coverage.SourcesTruncated && res.UnknownCount == 0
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
	unknownSamples := make([]PolicySimSample, 0)
	unchangedSamples := make([]PolicySimSample, 0)

	for i, a := range all {
		b, af := before[i], after[i]
		unknown := b.unknown || af.unknown
		changed := !unknown && (b.action != af.action || b.matchedRule != af.matchedRule || b.inhibitedBy != af.inhibitedBy)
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
			FiredAt:      a.FiredAt,
			EndsAt:       a.EndsAt,
			Unknown:      unknown,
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
		} else if unknown {
			res.UnknownCount++
			unknownSamples = append(unknownSamples, sample)
		} else {
			unchangedSamples = append(unchangedSamples, sample)
		}
	}

	for _, samples := range [][]PolicySimSample{changedSamples, unknownSamples, unchangedSamples} {
		res.Samples = append(res.Samples, samples[:min(len(samples), maxSampleOutput-len(res.Samples))]...)
	}
	return p1Suppressed, p1TargetRisk
}

func assessPolicyRisk(res *SimulatePolicyResponse, kind string, p1Suppressed, p1TargetRisk int, candidateInhibitName string) {
	if res.Coverage.Complete {
		res.RiskLevel = "low"
	}
	if res.UnknownCount > 0 {
		res.RiskWarnings = append(res.RiskWarnings, fmt.Sprintf("有 %d 条告警的抑制源或活动时间覆盖不完整，影响未知，未计入变更统计", res.UnknownCount))
	}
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
	known := res.TotalReplayed - res.UnknownCount
	if known >= 5 && res.NewlySilencedCount*2 > known {
		res.RiskLevel = "high"
		res.RiskWarnings = append(res.RiskWarnings,
			fmt.Sprintf("高危：超过一半的可判定告警（%d/%d）将被新增静默或屏蔽，请收窄匹配条件", res.NewlySilencedCount, known))
	}

	if res.RiskLevel != "high" {
		switch {
		case res.P1AffectedCount > 0:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：%d 条 P1/critical 告警的通知路由将发生变化，请核对目标通知通道", res.P1AffectedCount))
		case known > 0 && totalChanged*5 > known:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：有 %d/%d 条可判定告警受影响，建议核对受影响样例", totalChanged, known))
		case res.NewlySilencedCount >= 5 || res.NewlyInhibitedCount >= 5:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：新增静默 %d 条、新增抑制 %d 条，请确认符合预期", res.NewlySilencedCount, res.NewlyInhibitedCount))
		}
	}
}

func (s *Service) loadReplayHistory(ctx context.Context, lookbackDays int, indices inhibitIndex) ([]replayedAlert, *ReplayCoverage, error) {
	end := s.now().UTC().Truncate(time.Microsecond)
	coverage := &ReplayCoverage{WindowStart: end.AddDate(0, 0, -lookbackDays), WindowEnd: end}
	if s.alertLoader != nil {
		recent, err := s.alertLoader(ctx, lookbackDays)
		recent = slices.Clone(recent)
		slices.SortStableFunc(recent, func(a, b replayedAlert) int { return a.FiredAt.Compare(b.FiredAt) })
		for _, a := range recent {
			indices.add(a)
		}
		slices.Reverse(recent)
		coverage.RealAlertTotal = len(recent)
		return recent[:min(len(recent), maxReplayedReal)], coverage, err
	}
	if s.deps.Pool == nil {
		return nil, coverage, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.deps.Pool.Query(queryCtx, `
		WITH history AS (
		SELECT i.id, a.fingerprint,
		       CASE WHEN a.incident_id IS NULL THEN i.severity ELSE COALESCE(a.labels->>'severity','') END AS severity,
		       COALESCE(NULLIF(a.labels->>'alertname', ''), NULLIF(i.rule, ''), i.title) AS alertname,
		       COALESCE(NULLIF(a.labels->>'service', ''), i.service) AS service,
		       COALESCE(a.labels, i.labels) AS labels,
		       COALESCE(g.starts_at, a.starts_at, i.started_at) AS fired_at,
		       CASE WHEN a.incident_id IS NULL THEN i.resolved_at
		            WHEN (g.resolved_received_at IS NOT NULL OR g.ends_at IS DISTINCT FROM g.reconciled_at)
		                 AND g.ends_at IS DISTINCT FROM g.resolved_received_at
		            THEN g.ends_at END AS ends_at,
		       COALESCE(g.superseded_at, g.reconciled_at,
		                CASE WHEN g.ends_at = g.resolved_received_at THEN g.ends_at
		                     WHEN g.starts_at IS NULL THEN a.reconciled_at END) AS inactive_by,
		       CASE WHEN (a.status = 'firing' AND COALESCE(g.starts_at, a.starts_at) = a.starts_at)
		                  OR (a.incident_id IS NULL AND i.status IN ('firing', 'acknowledged'))
		            THEN $4::timestamptz END AS active_through,
		       $1::timestamptz AS cutoff
		  FROM incidents i
		  LEFT JOIN incident_alerts a ON a.incident_id = i.id
		  LEFT JOIN incident_alert_generations g ON g.incident_id = a.incident_id AND g.fingerprint = a.fingerprint
		), ranked AS (
		    SELECT *, row_number() OVER (ORDER BY fired_at DESC, id DESC, fingerprint) AS rn,
		           count(*) FILTER (WHERE fired_at >= cutoff) OVER () AS target_total
		      FROM history
		     WHERE fired_at <= $4 AND (fired_at >= cutoff OR ($3 AND COALESCE(ends_at, inactive_by, active_through) > cutoff))
		)
		SELECT alertname, severity, service, labels, fired_at, ends_at, inactive_by, active_through,
		       fired_at >= cutoff AND rn <= $2 AS is_target, target_total
		  FROM ranked WHERE $3 OR rn <= $2 ORDER BY rn DESC`, coverage.WindowStart, maxReplayedReal, len(indices) > 0, coverage.WindowEnd)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var recent []replayedAlert
	for rows.Next() {
		var (
			alertname                         string
			severity                          string
			service                           string
			labels                            map[string]string
			firedAt                           time.Time
			endsAt, inactiveBy, activeThrough *time.Time
			isTarget                          bool
		)
		if err := rows.Scan(&alertname, &severity, &service, &labels, &firedAt, &endsAt, &inactiveBy, &activeThrough, &isTarget, &coverage.RealAlertTotal); err != nil {
			return nil, nil, err
		}
		alert := normalizeAlert(alertname, severity, service, "", labels, firedAt, false)
		alert.EndsAt, alert.inactiveBy = endsAt, inactiveBy
		if activeThrough != nil {
			alert.activeThrough = *activeThrough
		}
		indices.add(alert)
		if isTarget {
			recent = append(recent, alert)
		}
	}
	slices.Reverse(recent)
	return recent, coverage, rows.Err()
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
		alert := normalizeAlert(in.Alertname, in.Severity, in.Service, in.Instance, in.Labels, firedAt, true)
		if end := strings.TrimSpace(in.EndsAt); end != "" {
			parsed, err := time.Parse(time.RFC3339, end)
			if err != nil || !parsed.After(firedAt) {
				issues = append(issues, fmt.Sprintf("synthetic_alerts[%d].ends_at 必须为晚于 fired_at 的 RFC3339 时间", i))
				continue
			}
			alert.EndsAt = &parsed
		}
		out = append(out, alert)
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

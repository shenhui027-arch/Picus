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
	"picus/internal/incidents"
	"picus/internal/notify"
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
	FiredAt             time.Time         `json:"fired_at"`
	EndsAt              *time.Time        `json:"ends_at,omitempty"`
	Unknown             bool              `json:"unknown,omitempty"`
	Alertname           string            `json:"alertname"`
	Severity            string            `json:"severity"`
	Service             string            `json:"service"`
	Labels              map[string]string `json:"labels"`
	BeforeAction        string            `json:"before_action"`
	AfterAction         string            `json:"after_action"`
	BeforeChannelStatus string            `json:"before_channel_status,omitempty"`
	AfterChannelStatus  string            `json:"after_channel_status,omitempty"`
	MatchedRule         string            `json:"matched_rule,omitempty"`
	InhibitedBy         string            `json:"inhibited_by,omitempty"`
	Changed             bool              `json:"changed"`
}

// ReplayCoverage describes historical targets, independently of synthetic inputs
// and the smaller list of examples returned for display.
type ReplayCoverage struct {
	HistoryAvailable bool      `json:"history_available"`
	WindowStart      time.Time `json:"window_start"`
	WindowEnd        time.Time `json:"window_end"`
	RealAlertTotal   int       `json:"real_alert_total"`
	TargetsTruncated bool      `json:"targets_truncated"`
	SourcesTruncated bool      `json:"sources_truncated"`
	Complete         bool      `json:"complete"`
}

// IntervalScope identifies the live references separately from the
// hypothetical global mute used to preview an unreferenced interval.
type IntervalScope struct {
	Mode               string   `json:"mode"`
	ReferencedPolicies []string `json:"referenced_policies"`
}

// ChannelScope describes configuration only. Replay never attempts delivery.
type ChannelScope struct {
	Status           string `json:"status"`
	EnabledCount     *int   `json:"enabled_count,omitempty"`
	Truncated        bool   `json:"truncated,omitempty"`
	DeliveryVerified bool   `json:"delivery_verified"`
}

// SimulatePolicyResponse summarizes the dry-run replay results and safety evaluation.
type SimulatePolicyResponse struct {
	Valid               bool              `json:"valid"`
	Issues              []string          `json:"issues"`
	LookbackDays        int               `json:"lookback_days"`
	Coverage            *ReplayCoverage   `json:"coverage,omitempty"`
	IntervalScope       *IntervalScope    `json:"interval_scope,omitempty"`
	ChannelScope        *ChannelScope     `json:"channel_scope,omitempty"`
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
	incidents.PolicyAlert
	Synthetic bool
}

// Drafting and replay use one policy and channel snapshot. The historical
// prompt sample can be reused unless inhibition needs additional sources.
type policySnapshot struct {
	policies  *alertpolicy.Policies
	inhibits  []alertpolicy.InhibitRule
	intervals *alertpolicy.Intervals
	channels  *notify.PolicyChannels
	recent    []replayedAlert
	coverage  *ReplayCoverage
}

func currentPolicySnapshot() policySnapshot {
	return policySnapshot{policies: currentPoliciesSnapshot(), inhibits: currentInhibitsSnapshot(), intervals: currentIntervalsSnapshot()}
}

type evalOutcome struct {
	action        string
	channelStatus string
	matchedRule   string
	inhibitedBy   string
	silenced      bool
	inhibited     bool
	dropped       bool
	muted         bool
	unknown       bool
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
	return s.simulatePolicy(ctx, req, currentPolicySnapshot())
}

func (s *Service) simulatePolicy(ctx context.Context, req SimulatePolicyRequest, snapshot policySnapshot) (SimulatePolicyResponse, error) {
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
	cand := compileCandidate(kind, req.Candidate, snapshot.policies, snapshot.inhibits, snapshot.intervals)
	if len(cand.issues) > 0 {
		res.Issues = cand.issues
		return res, nil
	}
	res.Valid = true

	beforeRules := indexInhibits(snapshot.inhibits)
	afterRules := beforeRules
	indices := beforeRules
	if kind == "inhibit" {
		afterRules = indexInhibits(cand.afterInhibits)
		indices = append(beforeRules, afterRules...)
	}
	s.loadReplayData(ctx, &snapshot, lookback, indices)
	if err := ctx.Err(); err != nil {
		return SimulatePolicyResponse{}, err
	}
	coverage := snapshot.coverage
	if !coverage.HistoryAvailable {
		// Discard even positive source matches streamed before a failed read.
		for _, r := range indices {
			r.alerts, r.incompleteFrom, r.historyMissing = nil, time.Time{}, true
		}
	}
	for _, a := range syntheticAlerts {
		indices.add(a)
	}
	targets := append(snapshot.recent, syntheticAlerts...)
	res.RealAlertCount = len(snapshot.recent)
	res.Coverage = coverage
	res.SyntheticCount = len(syntheticAlerts)
	res.TotalReplayed = len(targets)

	res.ChannelScope = &ChannelScope{Status: snapshot.channels.Status()}
	if snapshot.channels != nil {
		count := snapshot.channels.EnabledCount
		res.ChannelScope.EnabledCount = &count
		res.ChannelScope.Truncated = snapshot.channels.Truncated
	}
	var globalMute string
	if kind == "interval" {
		res.IntervalScope = intervalScope(snapshot.policies, cand.candidateIntervalName)
		if res.IntervalScope.Mode == "global_assumption" {
			globalMute = cand.candidateIntervalName
		}
	}
	before := evaluateBatch(targets, snapshot.policies, beforeRules, snapshot.intervals, nil, "", snapshot.channels)
	after := evaluateBatch(targets, cand.afterPolicies, afterRules, cand.afterIntervals, cand.candidateSilence, globalMute, snapshot.channels)

	p1Suppressed, p1TargetRisk := tallyReplayDiff(&res, kind, targets, before, after, cand.candidateInhibitTarget)
	coverage.TargetsTruncated = res.RealAlertCount < coverage.RealAlertTotal
	coverage.SourcesTruncated = slices.ContainsFunc(indices, func(r *indexedInhibit) bool { return !r.incompleteFrom.IsZero() })
	coverage.Complete = res.RealAlertCount > 0 && !coverage.TargetsTruncated && !coverage.SourcesTruncated && res.UnknownCount == 0
	if coverage.Complete && globalMute == "" && res.ChannelScope.Status == "enabled" &&
		!slices.ContainsFunc(before, unavailableTarget) && !slices.ContainsFunc(after, unavailableTarget) {
		res.RiskLevel = "low"
	}
	assessPolicyRisk(&res, kind, p1Suppressed, p1TargetRisk, cand.candidateInhibitName)
	return res, nil
}

func unavailableTarget(out evalOutcome) bool {
	return out.channelStatus != "" && out.channelStatus != "enabled"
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
			FiredAt:             a.FiredAt,
			EndsAt:              a.EndsAt,
			Unknown:             unknown,
			Alertname:           a.Alertname,
			Severity:            a.Severity,
			Service:             a.Service,
			Labels:              maps.Clone(a.Labels),
			BeforeAction:        b.action,
			AfterAction:         af.action,
			BeforeChannelStatus: b.channelStatus,
			AfterChannelStatus:  af.channelStatus,
			MatchedRule:         af.matchedRule,
			InhibitedBy:         af.inhibitedBy,
			Changed:             changed,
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
	scenario := "候选规则回放"
	if res.IntervalScope != nil && res.IntervalScope.Mode == "global_assumption" {
		scenario = "全局静默假设"
	}
	if res.UnknownCount > 0 {
		res.RiskWarnings = append(res.RiskWarnings, fmt.Sprintf("有 %d 条告警的抑制源或活动时间覆盖不完整，影响未知，未计入变更统计", res.UnknownCount))
	}
	if p1Suppressed > 0 {
		res.RiskLevel = "high"
		res.RiskWarnings = append(res.RiskWarnings,
			fmt.Sprintf("高危：%s中有 %d 条 P1/critical 告警被静默、抑制或丢弃，存在严重故障漏报风险", scenario, p1Suppressed))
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
			fmt.Sprintf("高危：%s中超过一半的可判定告警（%d/%d）被新增静默或屏蔽，请收窄匹配条件", scenario, res.NewlySilencedCount, known))
	}

	if res.RiskLevel != "high" {
		switch {
		case res.P1AffectedCount > 0:
			res.RiskLevel = "medium"
			res.RiskWarnings = append(res.RiskWarnings,
				fmt.Sprintf("注意：%s中 %d 条 P1/critical 告警的通知路由发生变化，请核对目标通知通道", scenario, res.P1AffectedCount))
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

func (s *Service) loadReplayData(ctx context.Context, snapshot *policySnapshot, lookbackDays int, indices inhibitIndex) {
	if snapshot.coverage == nil {
		if s.deps.Notifications != nil {
			queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			channels, err := s.deps.Notifications.PolicyChannels(queryCtx)
			cancel()
			if err == nil {
				snapshot.channels = &channels
			} else {
				s.log.WarnContext(ctx, "读取回放通知渠道失败", "error", err)
			}
		}
		end := s.now().UTC().Truncate(time.Microsecond)
		snapshot.coverage = &ReplayCoverage{WindowStart: end.AddDate(0, 0, -lookbackDays), WindowEnd: end}
	} else if !snapshot.coverage.HistoryAvailable || len(indices) == 0 {
		return
	}
	if s.deps.History == nil {
		return
	}

	coverage := snapshot.coverage
	var recent []replayedAlert
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	total, err := s.deps.History.PolicyHistory(queryCtx, coverage.WindowStart, coverage.WindowEnd, maxReplayedReal, len(indices) > 0, func(row incidents.PolicyAlert, target bool) {
		alert := normalizeAlert(row, "", false)
		indices.add(alert)
		if target {
			recent = append(recent, alert)
		}
	})
	if err != nil {
		s.log.WarnContext(ctx, "读取回放告警历史失败", "error", err)
		snapshot.recent = nil
		coverage.RealAlertTotal, coverage.HistoryAvailable = 0, false
		return
	}
	slices.Reverse(recent)
	snapshot.recent = recent
	coverage.RealAlertTotal, coverage.HistoryAvailable = total, true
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
		alert := normalizeAlert(incidents.PolicyAlert{Alertname: in.Alertname, Severity: in.Severity,
			Service: in.Service, Labels: in.Labels, FiredAt: firedAt}, in.Instance, true)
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

func normalizeAlert(a incidents.PolicyAlert, instance string, synthetic bool) replayedAlert {
	lbls := make(map[string]string, len(a.Labels)+4)
	maps.Copy(lbls, a.Labels)
	if a.Alertname == "" {
		a.Alertname = lbls["alertname"]
	}
	if a.Alertname != "" && lbls["alertname"] == "" {
		lbls["alertname"] = a.Alertname
	}
	if a.Severity == "" {
		a.Severity = lbls["severity"]
	}
	if a.Severity != "" && lbls["severity"] == "" {
		lbls["severity"] = a.Severity
	}
	if a.Service == "" {
		a.Service = lbls["service"]
	}
	if a.Service != "" && lbls["service"] == "" {
		lbls["service"] = a.Service
	}
	if instance != "" && lbls["instance"] == "" {
		lbls["instance"] = instance
	}
	a.Labels = lbls
	return replayedAlert{PolicyAlert: a, Synthetic: synthetic}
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

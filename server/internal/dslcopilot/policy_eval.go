package dslcopilot

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	amlabels "github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"
	"gopkg.in/yaml.v3"

	"picus/internal/alertpolicy"
	"picus/internal/silences"
)

func compileCandidate(
	kind string,
	raw json.RawMessage,
	basePolicies *alertpolicy.Policies,
	baseInhibits []alertpolicy.InhibitRule,
	baseIntervals *alertpolicy.Intervals,
) compiledCandidate {
	cand := compiledCandidate{
		afterPolicies:  basePolicies,
		afterInhibits:  baseInhibits,
		afterIntervals: baseIntervals,
	}
	switch kind {
	case "policy":
		cand.afterPolicies, cand.issues = compileCandidatePolicy(raw, basePolicies, baseIntervals)
	case "inhibit":
		cand.afterInhibits, cand.candidateInhibitName, cand.candidateInhibitTarget, cand.issues = compileCandidateInhibit(raw, baseInhibits)
	case "silence":
		cand.candidateSilence, cand.issues = compileCandidateSilence(raw)
	case "interval":
		cand.afterIntervals, cand.candidateIntervalName, cand.issues = compileCandidateInterval(raw, baseIntervals)
	}
	return cand
}

func compilePolicyMatcher(m alertpolicy.Matcher) (*amlabels.Matcher, error) {
	label := strings.TrimSpace(m.Label)
	if label == "" || !model.LabelName(label).IsValidLegacy() {
		return nil, fmt.Errorf("标签名 %q 不合法", m.Label)
	}
	kind, ok := map[string]amlabels.MatchType{
		"=":  amlabels.MatchEqual,
		"!=": amlabels.MatchNotEqual,
		"=~": amlabels.MatchRegexp,
		"!~": amlabels.MatchNotRegexp,
	}[m.Op]
	if !ok {
		return nil, fmt.Errorf("操作符 %q 无效（仅支持 =, !=, =~, !~）", m.Op)
	}
	if kind == amlabels.MatchRegexp || kind == amlabels.MatchNotRegexp {
		if _, err := regexp.Compile(m.Value); err != nil {
			return nil, fmt.Errorf("正则表达式 %q 无效：%v", m.Value, err)
		}
	}
	return amlabels.NewMatcher(kind, label, m.Value)
}

func compileCandidatePolicy(raw json.RawMessage, base *alertpolicy.Policies, intervals *alertpolicy.Intervals) (*alertpolicy.Policies, []string) {
	var entry alertpolicy.PolicyEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, []string{fmt.Sprintf("policy JSON 解析失败：%v", err)}
	}
	var issues []string
	entry.Name = strings.TrimSpace(entry.Name)
	if entry.Name == "" {
		issues = append(issues, "name 不能为空")
	}
	if entry.Name != "default" && strings.TrimSpace(entry.Parent) == "" {
		entry.Parent = "default"
	}
	for i, m := range entry.Matchers {
		if _, err := compilePolicyMatcher(m); err != nil {
			issues = append(issues, fmt.Sprintf("matchers[%d]：%v", i, err))
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}

	merged := slices.Clone(base.Entries)
	replaced := false
	for i := range merged {
		if merged[i].Name == entry.Name {
			merged[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		merged = append(merged, entry)
	}
	var ivEntries []alertpolicy.IntervalEntry
	if intervals != nil {
		ivEntries = intervals.Entries
	}
	compiled, err := alertpolicy.Build(merged, ivEntries)
	if err != nil {
		return nil, []string{err.Error()}
	}
	return compiled, nil
}

func compileCandidateInhibit(raw json.RawMessage, base []alertpolicy.InhibitRule) ([]alertpolicy.InhibitRule, string, amlabels.Matchers, []string) {
	var wire struct {
		Name    string                `json:"name"`
		Source  []alertpolicy.Matcher `json:"source"`
		Target  []alertpolicy.Matcher `json:"target"`
		Equal   []string              `json:"equal,omitempty"`
		Enabled *bool                 `json:"enabled,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, "", nil, []string{fmt.Sprintf("inhibit JSON 解析失败：%v", err)}
	}
	var issues []string
	name := strings.TrimSpace(wire.Name)
	if name == "" {
		name = "candidate-inhibit"
	}
	if len(wire.Source) == 0 {
		issues = append(issues, "source 至少需要一个匹配条件")
	}
	if len(wire.Target) == 0 {
		issues = append(issues, "target 至少需要一个匹配条件")
	}
	for i, m := range wire.Source {
		if _, err := compilePolicyMatcher(m); err != nil {
			issues = append(issues, fmt.Sprintf("source[%d]：%v", i, err))
		}
	}
	var targetMatchers amlabels.Matchers
	for i, m := range wire.Target {
		compiled, err := compilePolicyMatcher(m)
		if err != nil {
			issues = append(issues, fmt.Sprintf("target[%d]：%v", i, err))
			continue
		}
		targetMatchers = append(targetMatchers, compiled)
	}
	if len(issues) > 0 {
		return nil, "", nil, issues
	}

	enabled := true
	if wire.Enabled != nil {
		enabled = *wire.Enabled
	}
	rule := alertpolicy.InhibitRule{
		Name:    name,
		Source:  wire.Source,
		Target:  wire.Target,
		Equal:   wire.Equal,
		Enabled: enabled,
	}
	merged := slices.Clone(base)
	replaced := false
	for i := range merged {
		if merged[i].Name == rule.Name {
			merged[i] = rule
			replaced = true
			break
		}
	}
	if !replaced {
		merged = append(merged, rule)
	}
	if !enabled {
		targetMatchers = nil
	}
	return merged, rule.Name, targetMatchers, nil
}

type replaySilence struct {
	matchers   amlabels.Matchers
	start, end time.Time
}

func compileCandidateSilence(raw json.RawMessage) (*replaySilence, []string) {
	var cand SilenceCandidate
	if err := json.Unmarshal(raw, &cand); err != nil {
		return nil, []string{fmt.Sprintf("silence JSON 解析失败：%v", err)}
	}
	// Validate exactly the same window and predicates that a submitted draft
	// would use, while still allowing replay against historical firing times.
	start, end, _, err := silences.ParseWindow(cand.StartsAt, cand.EndsAt, cand.Duration)
	if err != nil {
		return nil, []string{err.Error()}
	}
	matchers, err := silences.ParseMatchers(cand.Matchers)
	if err != nil {
		return nil, []string{err.Error()}
	}
	silence := &replaySilence{start: start, end: end}
	for _, spec := range matchers {
		kind := amlabels.MatchEqual
		if !spec.IsEqual {
			kind = amlabels.MatchNotEqual
		}
		m, err := amlabels.NewMatcher(kind, spec.Name, spec.Value)
		if err != nil {
			return nil, []string{err.Error()}
		}
		silence.matchers = append(silence.matchers, m)
	}
	return silence, nil
}

func compileCandidateInterval(raw json.RawMessage, base *alertpolicy.Intervals) (*alertpolicy.Intervals, string, []string) {
	var entry alertpolicy.IntervalEntry
	if err := yaml.Unmarshal(raw, &entry); err != nil {
		return nil, "", []string{fmt.Sprintf("interval 解析失败：%v", err)}
	}
	var issues []string
	entry.Name = strings.TrimSpace(entry.Name)
	if entry.Name == "" {
		issues = append(issues, "name 不能为空")
	}
	if len(entry.Times) == 0 {
		issues = append(issues, "times 不能为空，至少定义一个时间区间")
	}
	if len(issues) > 0 {
		return nil, "", issues
	}

	merged := slices.Clone(base.Entries)
	replaced := false
	for i := range merged {
		if merged[i].Name == entry.Name {
			merged[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		merged = append(merged, entry)
	}
	return &alertpolicy.Intervals{Entries: merged}, entry.Name, nil
}

// Only replay targets have a latest-N sample limit. Stream possible sources
// oldest first, separately per rule, so unrelated or later rows never evict
// earlier evidence. Above the bound only positive matches are conclusive.
const maxSourcesPerRule = 2000

type indexedInhibit struct {
	rule           alertpolicy.InhibitRule
	source, target amlabels.Matchers
	alerts         []replayedAlert
	incompleteFrom time.Time
}

type inhibitIndex []*indexedInhibit

func indexInhibits(rules []alertpolicy.InhibitRule) inhibitIndex {
	compile := func(side []alertpolicy.Matcher) amlabels.Matchers {
		var out amlabels.Matchers
		for _, m := range side {
			matcher, err := compilePolicyMatcher(m)
			if err == nil {
				out = append(out, matcher)
			}
		}
		return out
	}
	var index inhibitIndex
	for _, r := range rules {
		if r.Enabled {
			index = append(index, &indexedInhibit{rule: r, source: compile(r.Source), target: compile(r.Target)})
		}
	}
	return index
}

func (index inhibitIndex) add(a replayedAlert) {
	for _, r := range index {
		if !matchAll(r.source, a.Labels) {
			continue
		}
		if !a.Synthetic && len(r.alerts) >= maxSourcesPerRule {
			if r.incompleteFrom.IsZero() || a.FiredAt.Before(r.incompleteFrom) {
				r.incompleteFrom = a.FiredAt
			}
			continue
		}
		r.alerts = append(r.alerts, a)
	}
}

func evaluateBatch(
	targets []replayedAlert,
	policies *alertpolicy.Policies,
	inhibits inhibitIndex,
	intervals *alertpolicy.Intervals,
	candidateSilence *replaySilence,
	candidateIntervalName string,
) []evalOutcome {
	intervalReferenced := false
	if candidateIntervalName != "" && policies != nil {
		for _, e := range policies.Entries {
			if slices.Contains(e.MuteTimeIntervals, candidateIntervalName) || slices.Contains(e.ActiveTimeIntervals, candidateIntervalName) {
				intervalReferenced = true
				break
			}
		}
	}

	outcomes := make([]evalOutcome, len(targets))
	for i, alert := range targets {
		outcomes[i] = evaluateSingleAlert(alert, policies, inhibits, intervals, candidateSilence, candidateIntervalName, intervalReferenced)
	}
	return outcomes
}

func evaluateSingleAlert(
	alert replayedAlert,
	policies *alertpolicy.Policies,
	inhibits inhibitIndex,
	intervals *alertpolicy.Intervals,
	candidateSilence *replaySilence,
	candidateIntervalName string,
	intervalReferenced bool,
) evalOutcome {
	if candidateSilence != nil && !alert.FiredAt.Before(candidateSilence.start) &&
		(candidateSilence.end.IsZero() || alert.FiredAt.Before(candidateSilence.end)) && matchAll(candidateSilence.matchers, alert.Labels) {
		return evalOutcome{action: "silenced", matchedRule: "candidate_silence", silenced: true}
	}
	uncertain := false
	for _, r := range inhibits {
		if !matchAll(r.target, alert.Labels) {
			continue
		}
		if !r.incompleteFrom.IsZero() && !alert.FiredAt.Before(r.incompleteFrom) {
			uncertain = true
		}
		for _, src := range r.alerts {
			active, known := src.activeAt(alert.FiredAt)
			// Inhibits also excludes self-inhibition and enforces equal labels.
			if (!active && known) || !r.rule.Inhibits(src.Labels, alert.Labels) {
				continue
			}
			if !known {
				uncertain = true
				continue
			}
			return evalOutcome{action: "inhibited:" + r.rule.Name, inhibitedBy: r.rule.Name, inhibited: true}
		}
	}
	if uncertain {
		return evalOutcome{action: "unknown", unknown: true}
	}
	hits := policies.Route(alert.Labels)
	if len(hits) == 0 {
		return evalOutcome{action: "dropped", dropped: true}
	}

	var (
		ruleNames []string
		channels  []string
		allMuted  = true
		mutedBy   string
	)
	for _, h := range hits {
		ruleNames = append(ruleNames, h.Name)
		muted, by := intervals.Mutes(h, alert.FiredAt)
		if !muted && candidateIntervalName != "" && !intervalReferenced {
			if active, _ := intervals.Active(candidateIntervalName, alert.FiredAt); active {
				muted, by = true, candidateIntervalName
			}
		}
		if muted {
			if mutedBy == "" {
				mutedBy = by
			}
			continue
		}
		allMuted = false
		for _, ch := range h.Channels {
			if !slices.Contains(channels, ch) {
				channels = append(channels, ch)
			}
		}
		if len(h.Channels) == 0 && h.Passthrough != "" {
			ref := "passthrough:" + h.Passthrough
			if !slices.Contains(channels, ref) {
				channels = append(channels, ref)
			}
		}
	}
	out := evalOutcome{matchedRule: strings.Join(ruleNames, ",")}
	switch {
	case allMuted:
		if mutedBy != "" {
			out.action = "muted:" + mutedBy
		} else {
			out.action = "muted:outside_active_interval"
		}
		out.muted = true
	case len(channels) == 0:
		out.action = "dropped"
		out.dropped = true
	default:
		slices.Sort(channels)
		out.action = "notify:" + strings.Join(channels, ",")
	}
	return out
}

// A reported end closes [fired_at, ends_at). Supersession or reconciliation
// only says the alert was inactive by then. Absence of an end is not infinity.
func (a replayedAlert) activeAt(at time.Time) (active, known bool) {
	if at.Before(a.FiredAt) {
		return false, true
	}
	if a.EndsAt != nil {
		return at.Before(*a.EndsAt), true
	}
	if a.inactiveBy != nil && !at.Before(*a.inactiveBy) {
		return false, true
	}
	if at.Equal(a.FiredAt) || !at.After(a.activeThrough) {
		return true, true
	}
	return false, false
}

func matchAll(matchers amlabels.Matchers, values map[string]string) bool {
	for _, m := range matchers {
		if !m.Matches(values[m.Name]) {
			return false
		}
	}
	return true
}

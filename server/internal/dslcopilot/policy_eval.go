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
		cand.candidateSilence, cand.issues, cand.warnings = compileCandidateSilence(raw)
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

func compileCandidateSilence(raw json.RawMessage) (amlabels.Matchers, []string, []string) {
	var cand SilenceCandidate
	if err := json.Unmarshal(raw, &cand); err != nil {
		return nil, []string{fmt.Sprintf("silence JSON 解析失败：%v", err)}, nil
	}
	var issues, warnings []string
	if len(cand.Matchers) == 0 || len(cand.Matchers) > maxSilenceMatchers {
		issues = append(issues, fmt.Sprintf("matchers 数量必须在 1 到 %d 之间", maxSilenceMatchers))
	}
	if cand.Duration != "" {
		if d, err := model.ParseDuration(cand.Duration); err != nil || d <= 0 {
			issues = append(issues, fmt.Sprintf("duration %q 不是合法的正时长", cand.Duration))
		} else if time.Duration(d) > 90*24*time.Hour {
			issues = append(issues, "静默时长不能超过 90d")
		}
	}
	if cand.StartsAt != "" {
		if _, err := time.Parse(time.RFC3339, cand.StartsAt); err != nil {
			issues = append(issues, "starts_at 必须为 RFC3339 格式")
		}
	}
	if cand.EndsAt != "" {
		if _, err := time.Parse(time.RFC3339, cand.EndsAt); err != nil {
			issues = append(issues, "ends_at 必须为 RFC3339 格式")
		}
	}

	var compiled amlabels.Matchers
	hasPositive := false
	for i, spec := range cand.Matchers {
		m, positive, warn, errMsg := compileSilenceMatcher(i, spec)
		if errMsg != "" {
			issues = append(issues, errMsg)
			continue
		}
		if warn != "" {
			warnings = append(warnings, warn)
		}
		if positive {
			hasPositive = true
		}
		compiled = append(compiled, m)
	}
	if len(cand.Matchers) > 0 && !hasPositive {
		issues = append(issues, "至少需要一个正向匹配条件（= 或 =~），避免匹配所有告警")
	}
	return compiled, issues, warnings
}

func compileSilenceMatcher(idx int, spec SilenceMatcherSpec) (*amlabels.Matcher, bool, string, string) {
	label := strings.TrimSpace(spec.Name)
	if label == "" {
		label = strings.TrimSpace(spec.Label)
	}
	if label == "" || !model.LabelName(label).IsValidLegacy() {
		return nil, false, "", fmt.Sprintf("matchers[%d]：标签名 %q 不合法", idx, label)
	}
	op := strings.TrimSpace(spec.Op)
	var kind amlabels.MatchType
	switch op {
	case "=":
		kind = amlabels.MatchEqual
	case "!=":
		kind = amlabels.MatchNotEqual
	case "=~":
		kind = amlabels.MatchRegexp
	case "!~":
		kind = amlabels.MatchNotRegexp
	case "":
		isEq := spec.IsEqual == nil || *spec.IsEqual
		isRe := spec.IsRegex != nil && *spec.IsRegex
		switch {
		case isEq && !isRe:
			kind = amlabels.MatchEqual
		case !isEq && !isRe:
			kind = amlabels.MatchNotEqual
		case isEq && isRe:
			kind = amlabels.MatchRegexp
		default:
			kind = amlabels.MatchNotRegexp
		}
	default:
		return nil, false, "", fmt.Sprintf("matchers[%d]：操作符 %q 无效", idx, op)
	}
	var warn string
	if kind == amlabels.MatchRegexp || kind == amlabels.MatchNotRegexp {
		re, err := regexp.Compile(spec.Value)
		if err != nil {
			return nil, false, "", fmt.Sprintf("matchers[%d]：正则表达式 %q 无效：%v", idx, spec.Value, err)
		}
		if kind == amlabels.MatchRegexp && re.MatchString("") && (spec.Value == ".*" || spec.Value == ".+") {
			warn = fmt.Sprintf("警告：静默条件 %s=~%q 过于宽泛，可能匹配全部告警", label, spec.Value)
		}
	} else if spec.Value == "" {
		return nil, false, "", fmt.Sprintf("matchers[%d]：标签值不能为空", idx)
	}
	m, err := amlabels.NewMatcher(kind, label, spec.Value)
	if err != nil {
		return nil, false, "", fmt.Sprintf("matchers[%d]：%v", idx, err)
	}
	positive := kind == amlabels.MatchEqual || kind == amlabels.MatchRegexp
	return m, positive, warn, ""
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

func evaluateBatch(
	alerts []replayedAlert,
	policies *alertpolicy.Policies,
	inhibits []alertpolicy.InhibitRule,
	intervals *alertpolicy.Intervals,
	candidateSilence amlabels.Matchers,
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

	outcomes := make([]evalOutcome, len(alerts))
	for i, alert := range alerts {
		outcomes[i] = evaluateSingleAlert(i, alert, alerts, policies, inhibits, intervals, candidateSilence, candidateIntervalName, intervalReferenced)
	}
	return outcomes
}

func evaluateSingleAlert(
	idx int,
	alert replayedAlert,
	all []replayedAlert,
	policies *alertpolicy.Policies,
	inhibits []alertpolicy.InhibitRule,
	intervals *alertpolicy.Intervals,
	candidateSilence amlabels.Matchers,
	candidateIntervalName string,
	intervalReferenced bool,
) evalOutcome {
	if len(candidateSilence) > 0 && matchAll(candidateSilence, alert.Labels) {
		return evalOutcome{action: "silenced", matchedRule: "candidate_silence", silenced: true}
	}
	for _, rule := range inhibits {
		if !rule.Enabled {
			continue
		}
		for j, src := range all {
			if idx == j {
				continue
			}
			if rule.Inhibits(src.Labels, alert.Labels) {
				return evalOutcome{action: "inhibited:" + rule.Name, inhibitedBy: rule.Name, inhibited: true}
			}
		}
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

func matchAll(matchers amlabels.Matchers, values map[string]string) bool {
	for _, m := range matchers {
		if !m.Matches(values[m.Name]) {
			return false
		}
	}
	return true
}

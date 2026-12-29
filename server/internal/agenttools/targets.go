package agenttools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func targetOf(labels map[string]string) (agent.Target, bool) {
	out := make(map[string]string)
	hasObject := false
	for key, value := range labels {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if incidents.IsObjectLabel(key) {
			hasObject = true
			out[key] = value
		} else if incidents.IsScopeLabel(key) {
			out[key] = value
		}
	}
	if !hasObject {
		return agent.Target{}, false
	}
	return agent.Target{Labels: out}, true
}

func appendTarget(targets []agent.Target, labels map[string]string) []agent.Target {
	if target, ok := targetOf(labels); ok {
		return append(targets, target)
	}
	return targets
}

// Equalities within a selector constrain the same target. Only separate
// vector selectors and literal alternatives describe different targets.
func selectorTargets(matchers []*labels.Matcher) []agent.Target {
	values := make(map[string][]string)
	for _, matcher := range matchers {
		if !incidents.IsScopeLabel(matcher.Name) && !incidents.IsObjectLabel(matcher.Name) {
			continue
		}
		if matcher.Type == labels.MatchEqual {
			values[matcher.Name] = []string{matcher.Value}
			continue
		}
		if matcher.Type != labels.MatchRegexp || values[matcher.Name] != nil {
			continue
		}
		options := strings.Split(matcher.Value, "|")
		for _, value := range options {
			if value == "" || regexp.QuoteMeta(value) != value {
				options = nil
				break
			}
		}
		if len(options) > 0 {
			values[matcher.Name] = options
		}
	}
	// Repeated matchers on a label are a conjunction, including exclusions.
	for _, matcher := range matchers {
		if options, ok := values[matcher.Name]; ok {
			values[matcher.Name] = slices.DeleteFunc(options, func(v string) bool { return !matcher.Matches(v) })
		}
	}
	// A large product of alternatives must not create a partial target that
	// drops the constraints on a host or service. Leave it unverified instead.
	const maxSelectorTargets = 256
	count := 1
	for _, options := range values {
		if len(options) == 0 || len(options) > maxSelectorTargets/count {
			return nil
		}
		count *= len(options)
	}
	var targets []agent.Target
	keys := sortedKeys(values)
	scoped := make(map[string]string, len(keys))
	var expand func(int)
	expand = func(i int) {
		if i == len(keys) {
			targets = appendTarget(targets, scoped)
			return
		}
		key := keys[i]
		for _, value := range values[key] {
			scoped[key] = value
			expand(i + 1)
		}
	}
	expand(0)
	return targets
}

// dedupeTargets sorts by the label set, which JSON encodes with sorted map keys.
func dedupeTargets(targets []agent.Target) []agent.Target {
	byLabels := make(map[string]agent.Target, len(targets))
	for _, target := range targets {
		key, _ := json.Marshal(target.Labels)
		byLabels[string(key)] = target
	}
	var out []agent.Target
	for _, key := range sortedKeys(byLabels) {
		out = append(out, byLabels[key])
	}
	return out
}

// logSelectorTargets uses only the stream selector, leaving the line pipeline unread.
func logSelectorTargets(query string) []agent.Target {
	start := strings.IndexByte(query, '{')
	if start < 0 {
		return nil
	}
	var quote rune
	escaped := false
	for i, r := range query[start:] {
		switch {
		case escaped:
			escaped = false
		case quote != 0:
			if r == '\\' && quote != '`' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'' || r == '`':
			quote = r
		case r == '}':
			matchers, err := parser.ParseMetricSelector(query[start : start+i+1])
			if err != nil {
				return nil
			}
			return selectorTargets(matchers)
		}
	}
	return nil
}

// withTargets records identity alongside the window on each successful result path.
func (w window) withTargets(targets []agent.Target) func(agent.ToolResult, error) (agent.ToolResult, error) {
	targets = dedupeTargets(targets)
	return func(res agent.ToolResult, err error) (agent.ToolResult, error) {
		if err == nil && res.Observation != agent.ObservationNoData {
			res.Targets = targets
		}
		return w.withSpan(res, err)
	}
}

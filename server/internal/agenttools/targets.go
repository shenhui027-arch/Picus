package agenttools

import (
	"encoding/json"
	"regexp"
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

// selectorTargets reads positive object names and exact scopes from one selector.
func selectorTargets(matchers []*labels.Matcher) []agent.Target {
	scoped := make(map[string]string)
	for _, matcher := range matchers {
		if matcher.Type == labels.MatchEqual && incidents.IsScopeLabel(matcher.Name) {
			scoped[matcher.Name] = matcher.Value
		}
	}
	var targets []agent.Target
	for _, matcher := range matchers {
		if !incidents.IsObjectLabel(matcher.Name) {
			continue
		}
		values := []string{matcher.Value}
		switch matcher.Type {
		case labels.MatchEqual:
		case labels.MatchRegexp:
			values = strings.Split(matcher.Value, "|")
			for _, value := range values {
				if value == "" || regexp.QuoteMeta(value) != value {
					values = nil
					break
				}
			}
		default:
			continue
		}
		for _, value := range values {
			scoped[matcher.Name] = value
			targets = appendTarget(targets, scoped)
		}
		delete(scoped, matcher.Name)
	}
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

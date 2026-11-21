package alertpolicy

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/prometheus/common/model"
	"picus/internal/catalog"
)

func tryPolicies(root string, input json.RawMessage) (any, error) {
	var in struct {
		Labels map[string]*string `json:"labels"`
		At     *string            `json:"at"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if len(in.Labels) == 0 {
		return nil, &catalog.TryInputError{Field: "labels", Message: "请填写至少一个标签"}
	}
	values := make(map[string]string, len(in.Labels))
	for name, value := range in.Labels {
		if value == nil {
			return nil, &catalog.TryInputError{Field: "labels", Message: "标签值必须为字符串"}
		}
		values[name] = *value
	}
	at := time.Now()
	if in.At != nil {
		var err error
		at, err = time.Parse(time.RFC3339, *in.At)
		if err != nil {
			return nil, &catalog.TryInputError{Field: "at", Message: "时间须为 RFC3339 格式"}
		}
	}
	intervals := ActiveIntervals()
	policies, err := resolvePolicies(root, "builtin/"+policyDir+"/*.yaml", intervals)
	if err != nil {
		return nil, err
	}
	parents := make(map[string]string, len(policies.Entries))
	for _, entry := range policies.Entries {
		parents[entry.Name] = entry.Parent
	}
	hits := make([]map[string]any, 0)
	for _, hit := range policies.Route(values) {
		var path []string
		for name := hit.Name; name != ""; name = parents[name] {
			path = append(path, name)
		}
		slices.Reverse(path)
		muted, by := intervals.Mutes(hit, at)
		repeat := ""
		if hit.RepeatInterval > 0 {
			repeat = model.Duration(hit.RepeatInterval).String()
		}
		hits = append(hits, map[string]any{
			"name":            hit.Name,
			"path":            path,
			"channels":        append([]string{}, hit.Channels...),
			"passthrough":     hit.Passthrough,
			"repeat_interval": repeat,
			"group_by":        append([]string{}, hit.GroupBy...),
			"muted":           muted,
			"muted_by":        by,
			"outside_active":  muted && by == "",
		})
	}
	inhibitedBy := make([]map[string]any, 0)
	for _, rule := range ActiveInhibits() {
		if !rule.Enabled {
			continue
		}
		targetMatches := true
		for _, matcher := range rule.Target {
			m, _ := matcher.compile()
			if !m.Matches(values[m.Name]) {
				targetMatches = false
				break
			}
		}
		if targetMatches {
			inhibitedBy = append(inhibitedBy, map[string]any{
				"rule": rule.Name, "source": append([]Matcher{}, rule.Source...), "equal": append([]string{}, rule.Equal...),
			})
		}
	}
	return map[string]any{"hits": hits, "inhibited_by": inhibitedBy}, nil
}

func tryInhibits(root string, input json.RawMessage) (any, error) {
	var in struct {
		Source map[string]*string `json:"source"`
		Target map[string]*string `json:"target"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	var source, target map[string]string
	for _, side := range []struct {
		field  string
		labels map[string]*string
		values *map[string]string
	}{{"source", in.Source, &source}, {"target", in.Target, &target}} {
		if len(side.labels) == 0 {
			return nil, &catalog.TryInputError{Field: side.field, Message: "请填写至少一个标签"}
		}
		values := make(map[string]string, len(side.labels))
		for name, value := range side.labels {
			if value == nil {
				return nil, &catalog.TryInputError{Field: side.field, Message: "标签值必须为字符串"}
			}
			values[name] = *value
		}
		*side.values = values
	}
	entries, _, err := resolveInhibits(root, "builtin/"+inhibitDir+"/*.yaml")
	if err != nil {
		return nil, err
	}
	sideMatches := func(matchers []Matcher, values map[string]string) bool {
		for _, matcher := range matchers {
			m, _ := matcher.compile()
			if !m.Matches(values[m.Name]) {
				return false
			}
		}
		return true
	}
	rules := make([]map[string]any, 0, len(entries))
	for _, rule := range entries {
		equalMismatch := make([]string, 0)
		for _, name := range rule.Equal {
			a, hasSource := source[name]
			b, hasTarget := target[name]
			if a != b || hasSource != hasTarget {
				equalMismatch = append(equalMismatch, name)
			}
		}
		enabled := rule.Enabled
		rule.Enabled = true
		rules = append(rules, map[string]any{
			"name":           rule.Name,
			"enabled":        enabled,
			"inhibited":      rule.Inhibits(source, target),
			"source_matches": sideMatches(rule.Source, source),
			"target_matches": sideMatches(rule.Target, target),
			"equal_mismatch": equalMismatch,
		})
	}
	return map[string]any{"rules": rules}, nil
}

func tryIntervals(root string, input json.RawMessage) (any, error) {
	in := &struct {
		At   *string `json:"at"`
		Days int     `json:"days"`
	}{Days: 7}
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, &catalog.TryInputError{Field: "input", Message: "试用输入须为 JSON 对象"}
	}
	if in.Days < 1 || in.Days > 14 {
		return nil, &catalog.TryInputError{Field: "days", Message: "天数须为 1 到 14 之间的整数"}
	}
	at := time.Now()
	if in.At != nil {
		var err error
		at, err = time.Parse(time.RFC3339, *in.At)
		if err != nil {
			return nil, &catalog.TryInputError{Field: "at", Message: "时间须为 RFC3339 格式"}
		}
	}
	entries, _, err := resolveIntervals(root, "builtin/"+intervalDir+"/*.yaml")
	if err != nil {
		return nil, err
	}
	end := at.Add(time.Duration(in.Days) * 24 * time.Hour)
	intervals := make([]map[string]any, 0, len(entries))
	for i, entry := range entries {
		interval := Intervals{Entries: entries[i : i+1]}
		active, _ := interval.Active(entry.Name, at)
		upcoming := make([]map[string]time.Time, 0)
		var start time.Time
		open := false
		for t := at; t.Before(end); t = t.Truncate(time.Minute).Add(time.Minute) {
			current, _ := interval.Active(entry.Name, t)
			if current == open {
				continue
			}
			open = current
			if current {
				location := time.UTC
				if entry.Location != nil {
					location = entry.Location.Location
				} else {
					for _, spec := range entry.Times {
						if spec.ContainsTime(t.UTC()) {
							if spec.Location != nil {
								location = spec.Location.Location
							}
							break
						}
					}
				}
				start = t.In(location)
				continue
			}
			upcoming = append(upcoming, map[string]time.Time{"start": start, "end": t.In(start.Location())})
			if len(upcoming) == 50 {
				break
			}
		}
		if open {
			upcoming = append(upcoming, map[string]time.Time{"start": start, "end": end.In(start.Location())})
		}
		intervals = append(intervals, map[string]any{"name": entry.Name, "active": active, "upcoming": upcoming})
	}
	return map[string]any{"intervals": intervals}, nil
}

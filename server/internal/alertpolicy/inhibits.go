package alertpolicy

import (
	"fmt"
	"sync/atomic"

	"github.com/prometheus/alertmanager/pkg/labels"
	"picus/internal/catalog"
)

const inhibitDir = "inhibit-rules"

type InhibitRule struct {
	Name    string          `yaml:"name" json:"name"`
	Source  []Matcher       `yaml:"source" json:"source"`
	Target  []Matcher       `yaml:"target" json:"target"`
	Equal   []string        `yaml:"equal,omitempty" json:"equal,omitempty"`
	Enabled bool            `yaml:"enabled" json:"enabled"`
	Samples []inhibitSample `yaml:"samples,omitempty" json:"samples,omitempty"`
}

type InhibitEntry = InhibitRule

type inhibitSample struct {
	Source          map[string]string `yaml:"source" json:"source"`
	Target          map[string]string `yaml:"target" json:"target"`
	ExpectInhibited *bool             `yaml:"expect_inhibited" json:"expect_inhibited"`
}

var activeInhibits atomic.Pointer[[]InhibitEntry]
var builtinInhibits []InhibitEntry

// ActiveInhibits returns the current rules, including disabled rules. The snapshot is read-only.
func ActiveInhibits() []InhibitEntry {
	if entries := activeInhibits.Load(); entries != nil {
		return *entries
	}
	return builtinInhibits
}

func (r InhibitRule) Inhibits(source, target map[string]string) bool {
	if !r.Enabled {
		return false
	}
	sides := [2]labels.Matchers{}
	for i, side := range [][]Matcher{r.Source, r.Target} {
		for _, matcher := range side {
			m, ok := matcher.compile()
			if !ok {
				return false
			}
			sides[i] = append(sides[i], m)
		}
	}
	if !matches(sides[0], source) || !matches(sides[1], target) {
		return false
	}
	if matches(sides[1], source) && matches(sides[0], target) {
		return false
	}
	for _, name := range r.Equal {
		if source[name] != target[name] {
			return false
		}
	}
	return true
}

func resolveInhibits(root, pattern string) ([]InhibitEntry, func(), error) {
	items, err := loadEntries(root, inhibitDir, pattern, func(e InhibitEntry) string { return e.Name })
	if err != nil {
		return nil, nil, err
	}
	var issues catalog.Errors
	for _, item := range items {
		rule := item.Value
		if len(rule.Source)+len(rule.Target) == 0 {
			issues.Add(item.Error("source", "source 和 target 合计必须至少有一项匹配条件"))
		}
		for _, side := range []struct {
			field    string
			matchers []Matcher
		}{{"source", rule.Source}, {"target", rule.Target}} {
			for i, matcher := range side.matchers {
				if _, ok := matcher.compile(); !ok {
					issues.Add(item.Error(fmt.Sprintf("%s[%d]", side.field, i), "标签、操作符或正则表达式无效"))
				}
			}
		}
		for i, sample := range rule.Samples {
			path := fmt.Sprintf("samples[%d].expect_inhibited", i)
			if sample.ExpectInhibited == nil {
				issues.Add(item.Error(path, "请填写预期的抑制结果"))
			} else if got := rule.Inhibits(sample.Source, sample.Target); got != *sample.ExpectInhibited {
				issues.Add(item.Error(path, "抑制结果为 %t，期望 %t", got, *sample.ExpectInhibited))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, nil, err
	}
	entries := catalog.Values(items)
	return entries, func() { activeInhibits.Store(&entries) }, nil
}

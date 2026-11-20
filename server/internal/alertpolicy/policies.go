package alertpolicy

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"
	"picus/internal/catalog"
)

const policyDir = "notification-policies"

type PolicyEntry struct {
	Name                string         `yaml:"name" json:"name"`
	Parent              string         `yaml:"parent,omitempty" json:"parent,omitempty"`
	Order               int            `yaml:"order,omitempty" json:"order,omitempty"`
	Matchers            []Matcher      `yaml:"matchers,omitempty" json:"matchers,omitempty"`
	Channels            *[]string      `yaml:"channels,omitempty" json:"channels,omitempty"`
	Passthrough         string         `yaml:"passthrough,omitempty" json:"passthrough,omitempty"`
	Continue            bool           `yaml:"continue,omitempty" json:"continue,omitempty"`
	GroupBy             []string       `yaml:"group_by,omitempty" json:"group_by,omitempty"`
	GroupWait           string         `yaml:"group_wait,omitempty" json:"group_wait,omitempty"`
	GroupInterval       string         `yaml:"group_interval,omitempty" json:"group_interval,omitempty"`
	RepeatInterval      string         `yaml:"repeat_interval,omitempty" json:"repeat_interval,omitempty"`
	ActiveTimeIntervals []string       `yaml:"active_time_intervals,omitempty" json:"active_time_intervals,omitempty"`
	MuteTimeIntervals   []string       `yaml:"mute_time_intervals,omitempty" json:"mute_time_intervals,omitempty"`
	Samples             []policySample `yaml:"samples,omitempty" json:"samples,omitempty"`
}

type policySample struct {
	Labels         map[string]string `yaml:"labels" json:"labels"`
	ExpectChannels *[]string         `yaml:"expect_channels" json:"expect_channels"`
}

type Hit struct {
	Name                string
	Channels            []string
	Passthrough         string
	GroupBy             []string
	GroupWait           time.Duration
	GroupInterval       time.Duration
	RepeatInterval      time.Duration // 0: no reminder while the alert keeps firing
	ActiveTimeIntervals []string
	MuteTimeIntervals   []string
}

// Policies contains the effective entries in catalog order. Treat an active snapshot as read-only.
type Policies struct {
	Entries []PolicyEntry
	root    *policyNode
}

type policyNode struct {
	entry    PolicyEntry
	hit      Hit
	matchers labels.Matchers
	children []*policyNode
}

var activePolicies atomic.Pointer[Policies]

func Active() *Policies { return activePolicies.Load() }

func Route(values map[string]string) []Hit { return Active().Route(values) }

func (p *Policies) Route(values map[string]string) []Hit {
	if p == nil {
		return nil
	}
	root := p.root
	if root == nil {
		items := make([]catalog.Item[PolicyEntry], 0, len(p.Entries))
		for _, entry := range p.Entries {
			items = append(items, catalog.Item[PolicyEntry]{File: entry.Name, Index: -1, Value: entry})
		}
		compiled, err := compilePolicies(items, nil)
		if err != nil {
			return nil
		}
		root = compiled.root
	}
	return root.route(values, nil)
}

func (n *policyNode) route(values map[string]string, hits []Hit) []Hit {
	if !matches(n.matchers, values) {
		return hits
	}
	start := len(hits)
	for _, child := range n.children {
		before := len(hits)
		hits = child.route(values, hits)
		if len(hits) != before && !child.entry.Continue {
			break
		}
	}
	if len(hits) == start {
		hit := n.hit
		hit.Channels = slices.Clone(hit.Channels)
		hit.GroupBy = slices.Clone(hit.GroupBy)
		hit.ActiveTimeIntervals = slices.Clone(hit.ActiveTimeIntervals)
		hit.MuteTimeIntervals = slices.Clone(hit.MuteTimeIntervals)
		hits = append(hits, hit)
	}
	return hits
}

func resolvePolicies(root, pattern string, intervals *Intervals) (*Policies, error) {
	items, err := loadEntries(root, policyDir, pattern, func(e PolicyEntry) string { return e.Name })
	if err != nil {
		return nil, err
	}
	if intervals == nil {
		// On startup and in catalog check, the supplied root is the initial effective catalog.
		// Editing a single domain stages only that domain, so live edits use the active snapshot.
		items, err := loadEntries(root, intervalDir, "builtin/time-intervals/*.yaml", func(e IntervalEntry) string { return e.Name })
		if err != nil {
			return nil, err
		}
		intervals = &Intervals{Entries: catalog.Values(items)}
	}
	policies, err := compilePolicies(items, intervals)
	if err != nil {
		return nil, err
	}
	var issues catalog.Errors
	for _, item := range items {
		for i, sample := range item.Value.Samples {
			var channels []string
			for _, hit := range policies.Route(sample.Labels) {
				channels = catalog.AppendUnique(channels, hit.Channels, func(channel string) string { return channel })
			}
			path := fmt.Sprintf("samples[%d].expect_channels", i)
			if sample.ExpectChannels == nil {
				issues.Add(item.Error(path, "请填写预期通道，空列表表示无通知"))
			} else if !slices.Equal(channels, *sample.ExpectChannels) {
				issues.Add(item.Error(path, "命中通道 %q，期望 %q", channels, *sample.ExpectChannels))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return policies, nil
}

func compilePolicies(items []catalog.Item[PolicyEntry], intervals *Intervals) (*Policies, error) {
	nodes := make(map[string]*policyNode, len(items))
	locations := make(map[string]catalog.Item[PolicyEntry], len(items))
	for _, item := range items {
		e := item.Value
		if _, exists := nodes[e.Name]; exists {
			return nil, item.Error("name", "策略名称重复")
		}
		nodes[e.Name] = &policyNode{entry: e}
		locations[e.Name] = item
	}
	root := nodes["default"]
	if root == nil {
		return nil, catalog.FieldError{Path: "$.name", Message: "缺少根节点 default"}
	}
	var issues catalog.Errors
	for _, item := range items {
		e := item.Value
		node := nodes[e.Name]
		if node == root {
			if e.Parent != "" {
				issues.Add(item.Error("parent", "根节点的父节点必须为空"))
			}
			if len(e.Matchers) != 0 {
				issues.Add(item.Error("matchers", "根节点不能设置匹配条件"))
			}
		} else if parent := nodes[e.Parent]; e.Parent == "" || parent == nil {
			issues.Add(item.Error("parent", "父节点 %q 不存在", e.Parent))
		} else {
			parent.children = append(parent.children, node)
		}
		for i, matcher := range e.Matchers {
			compiled, ok := matcher.compile()
			if !ok {
				issues.Add(item.Error(fmt.Sprintf("matchers[%d]", i), "标签、操作符或正则表达式无效"))
				continue
			}
			node.matchers = append(node.matchers, compiled)
		}
		seenGroups := make(map[string]bool, len(e.GroupBy))
		for i, group := range e.GroupBy {
			if strings.TrimSpace(group) == "" || seenGroups[group] || (group == "..." && len(e.GroupBy) != 1) {
				issues.Add(item.Error(fmt.Sprintf("group_by[%d]", i), "分组标签为空、重复或与 ... 混用"))
			}
			seenGroups[group] = true
		}
		if intervals == nil {
			continue
		}
		for _, refs := range []struct {
			field string
			names []string
		}{{"active_time_intervals", e.ActiveTimeIntervals}, {"mute_time_intervals", e.MuteTimeIntervals}} {
			for i, name := range refs.names {
				if !slices.ContainsFunc(intervals.Entries, func(e IntervalEntry) bool { return e.Name == name }) {
					issues.Add(item.Error(fmt.Sprintf("%s[%d]", refs.field, i), "时间窗 %q 不存在", name))
				}
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	var apply func(*policyNode, Hit)
	visited := make(map[string]bool, len(nodes))
	apply = func(node *policyNode, inherited Hit) {
		e := node.entry
		hit := inherited
		hit.Name = e.Name
		if e.Channels != nil {
			hit.Channels = *e.Channels
			hit.Passthrough = ""
		}
		if e.Passthrough != "" {
			hit.Passthrough = e.Passthrough
		}
		if len(e.GroupBy) != 0 {
			hit.GroupBy = e.GroupBy
		}
		for _, timer := range []struct {
			field, value string
			dst          *time.Duration
		}{
			{"group_wait", e.GroupWait, &hit.GroupWait},
			{"group_interval", e.GroupInterval, &hit.GroupInterval},
			{"repeat_interval", e.RepeatInterval, &hit.RepeatInterval},
		} {
			if timer.value == "" {
				continue
			}
			d, err := model.ParseDuration(timer.value)
			if err != nil || (d == 0 && timer.field != "group_wait") {
				issues.Add(locations[e.Name].Error(timer.field, "时长无效"))
				continue
			}
			*timer.dst = time.Duration(d)
		}
		hit.ActiveTimeIntervals = e.ActiveTimeIntervals
		hit.MuteTimeIntervals = e.MuteTimeIntervals
		node.hit = hit
		visited[e.Name] = true
		slices.SortFunc(node.children, func(a, b *policyNode) int {
			return cmp.Or(cmp.Compare(a.entry.Order, b.entry.Order), strings.Compare(a.entry.Name, b.entry.Name))
		})
		for _, child := range node.children {
			apply(child, hit)
		}
	}
	// Alertmanager's own timers for the passthrough copy; Picus itself reminds only where a policy
	// sets repeat_interval (RepeatInterval 0: told once per alert cycle, as before policies existed).
	apply(root, Hit{GroupWait: 30 * time.Second, GroupInterval: 5 * time.Minute})
	for _, item := range items {
		if !visited[item.Value.Name] {
			issues.Add(item.Error("parent", "父节点链存在循环，未连接到 default"))
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return &Policies{Entries: catalog.Values(items), root: root}, nil
}

// Build makes a policy tree from entries that are not (yet) the active catalog: an import being
// previewed, or a configuration being generated from it. Intervals check the names the entries refer to.
func Build(entries []PolicyEntry, intervals []IntervalEntry) (*Policies, error) {
	items := make([]catalog.Item[PolicyEntry], len(entries))
	for i, e := range entries {
		items[i] = catalog.Item[PolicyEntry]{File: e.Name, Index: -1, Value: e}
	}
	return compilePolicies(items, &Intervals{Entries: intervals})
}

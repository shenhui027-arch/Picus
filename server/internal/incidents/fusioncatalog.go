package incidents

import (
	"embed"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync/atomic"

	"picus/internal/catalog"
)

// The rule name globs and labels fusion reads are knowledge that grows with the ecosystem, so they
// are a catalog: the built-in entries under fusioncatalog/ plus the site's catalog.d/fusion/. The
// weights and thresholds stay in application.yaml (config.Fusion).

//go:embed fusioncatalog/*.yaml
var fusionBuiltin embed.FS

const fusionDir = "fusion"

// fusionEntry is one catalog entry. Site entries with the name of an earlier one add to its lists.
type fusionEntry struct {
	Name string `yaml:"name"`
	// HostRules are rule name globs (path.Match) of faults of the host itself, which can group with
	// services running there. Otherwise, sharing a host alone is weak evidence.
	HostRules []string `yaml:"host_rules"`
	// PeerLabels name a group of peers (a replica set, a workload): two objects carrying the same
	// value, in the same namespace and cluster (both labels equal or both absent), are one group.
	PeerLabels []string `yaml:"peer_labels"`
	// SharedLabels only add a little each: they say the two are near each other, not one fault.
	SharedLabels []string       `yaml:"shared_labels"`
	Samples      []fusionSample `yaml:"samples"`
}

// fusionSample is a rule name and whether it is a host fault, or a label and whether it is a peer
// or a shared label, as the merged catalog decides.
type fusionSample struct {
	Rule           string `yaml:"rule"`
	ExpectHostRule *bool  `yaml:"expect_host_rule"`
	Label          string `yaml:"label"`
	ExpectPeer     *bool  `yaml:"expect_peer"`
	ExpectShared   *bool  `yaml:"expect_shared"`
}

// fusionRules is the union of every entry's lists, in catalog order.
type fusionRules struct {
	hostRules, peerLabels, sharedLabels []string
}

// hostRule says whether an alert of this rule is about the host itself.
func (r *fusionRules) hostRule(rule string) bool {
	for _, pattern := range r.hostRules {
		if matched, _ := path.Match(pattern, rule); matched {
			return true
		}
	}
	return false
}

func (r *fusionRules) peer(label string) bool   { return slices.Contains(r.peerLabels, label) }
func (r *fusionRules) shared(label string) bool { return slices.Contains(r.sharedLabels, label) }

var activeFusion atomic.Pointer[fusionRules]

// currentFusion is the active catalog: the built-in one until catalog.Activate adds the site's.
func currentFusion() *fusionRules { return activeFusion.Load() }

func init() {
	base, err := loadFusionBuiltin()
	if err != nil {
		panic(err)
	}
	rules, err := mergeFusion(base, nil)
	if err != nil {
		panic(err)
	}
	activeFusion.Store(rules)
	key := catalog.KeyField("name")
	catalog.Register(catalog.Domain{
		Name: "告警融合", Dir: fusionDir, Build: buildFusion, Key: key, Apply: catalog.Hot,
		Fields: []catalog.FieldRule{
			{Path: "name", Merge: "fixed", Note: "已有告警融合条目的键不能修改。"},
			{Path: "host_rules", Merge: "append", Note: "主机故障规则只追加，不能删除下层规则。"},
			{Path: "peer_labels", Merge: "append", Note: "同组标签只追加，不能删除下层标签。"},
			{Path: "shared_labels", Merge: "append", Note: "辅助标签只追加，不能删除下层标签。"},
		},
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(fusionBuiltin, "fusioncatalog/*.yaml", key) },
		Effective: func(root string) ([]catalog.Doc, error) {
			_, entries, err := resolveFusionSite(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(entries, func(e fusionEntry) string { return e.Name })
		},
	})
}

func buildFusion(root string) (func(), error) {
	rules, _, err := resolveFusionSite(root)
	if err != nil {
		return nil, err
	}
	return func() { activeFusion.Store(rules) }, nil
}

func resolveFusionSite(root string) (*fusionRules, []fusionEntry, error) {
	base, err := loadFusionBuiltin()
	if err != nil {
		return nil, nil, err
	}
	site, err := catalog.LoadSite[fusionEntry](root, fusionDir)
	if err != nil {
		return nil, nil, err
	}
	return resolveFusion(base, site)
}

// loadFusionBuiltin reads and checks the built-in entries.
func loadFusionBuiltin() ([]catalog.File[fusionEntry], error) {
	files, err := catalog.Load[fusionEntry](fusionBuiltin, "fusioncatalog/*.yaml")
	if err != nil {
		return nil, err
	}
	var issues catalog.Errors
	for _, f := range files {
		checkFusionEntry(f.Value, func(p, format string, args ...any) {
			if p != "" {
				p = "." + p
			}
			issues.Add(catalog.FieldError{File: f.Name, Path: "$" + p, Message: fmt.Sprintf(format, args...)})
		})
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return files, nil
}

// mergeFusion adds the site entries to the built-in ones by name, each list keeping its order and
// taking new values at its end, and checks the samples of the site entries against the result.
func mergeFusion(base []catalog.File[fusionEntry], site []catalog.Item[fusionEntry]) (*fusionRules, error) {
	rules, _, err := resolveFusion(base, site)
	return rules, err
}

func resolveFusion(base []catalog.File[fusionEntry], site []catalog.Item[fusionEntry]) (*fusionRules, []fusionEntry, error) {
	var issues catalog.Errors
	for _, item := range site {
		checkFusionEntry(item.Value, func(p, format string, args ...any) { issues.Add(item.Error(p, format, args...)) })
	}
	if err := issues.Err(); err != nil {
		return nil, nil, err
	}
	entries := make([]fusionEntry, 0, len(base))
	for _, f := range base {
		entries = append(entries, f.Value)
	}
	same := func(s string) string { return s }
	entries, err := catalog.Merge(entries, catalog.Values(site), func(e fusionEntry) string { return e.Name },
		func(current, addition fusionEntry, exists bool, _ int) (fusionEntry, error) {
			if !exists {
				return addition, nil
			}
			current.HostRules = catalog.AppendUnique(current.HostRules, addition.HostRules, same)
			current.PeerLabels = catalog.AppendUnique(current.PeerLabels, addition.PeerLabels, same)
			current.SharedLabels = catalog.AppendUnique(current.SharedLabels, addition.SharedLabels, same)
			return current, nil
		})
	if err != nil {
		return nil, nil, err
	}
	rules := &fusionRules{}
	for _, e := range entries {
		rules.hostRules = catalog.AppendUnique(rules.hostRules, e.HostRules, same)
		rules.peerLabels = catalog.AppendUnique(rules.peerLabels, e.PeerLabels, same)
		rules.sharedLabels = catalog.AppendUnique(rules.sharedLabels, e.SharedLabels, same)
	}
	// A site entry need not carry samples; those it carries must hold for the merged catalog.
	for _, item := range site {
		for i, s := range item.Value.Samples {
			if err := rules.check(s); err != nil {
				issues.Add(item.Error(fmt.Sprintf("samples[%d]", i), "%v", err))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, nil, err
	}
	return rules, entries, nil
}

// checkFusionEntry reports what is wrong with one entry, by field path.
func checkFusionEntry(e fusionEntry, fail func(path, format string, args ...any)) {
	if strings.TrimSpace(e.Name) == "" {
		fail("name", "不能为空")
	}
	if len(e.HostRules) == 0 && len(e.PeerLabels) == 0 && len(e.SharedLabels) == 0 {
		fail("", "host_rules、peer_labels、shared_labels 至少写一项")
	}
	for i, pattern := range e.HostRules {
		if _, err := path.Match(pattern, ""); strings.TrimSpace(pattern) == "" || err != nil {
			fail(fmt.Sprintf("host_rules[%d]", i), "%q 不是合法的通配模式", pattern)
		}
	}
	for _, list := range [...]struct {
		field  string
		labels []string
	}{{"peer_labels", e.PeerLabels}, {"shared_labels", e.SharedLabels}} {
		for i, label := range list.labels {
			if strings.TrimSpace(label) == "" || label != strings.TrimSpace(label) {
				fail(fmt.Sprintf("%s[%d]", list.field, i), "标签名不能为空或带首尾空白：%q", label)
			}
		}
	}
	for i, s := range e.Samples {
		p := fmt.Sprintf("samples[%d]", i)
		switch {
		case (s.Rule == "") == (s.Label == ""):
			fail(p, "rule 和 label 必须且只能写一个")
		case s.Rule != "" && s.ExpectHostRule == nil:
			fail(p, "写了 rule 就要写 expect_host_rule")
		case s.Rule != "" && (s.ExpectPeer != nil || s.ExpectShared != nil):
			fail(p, "expect_peer、expect_shared 只用于 label")
		case s.Label != "" && s.ExpectPeer == nil && s.ExpectShared == nil:
			fail(p, "写了 label 就要写 expect_peer 或 expect_shared")
		case s.Label != "" && s.ExpectHostRule != nil:
			fail(p, "expect_host_rule 只用于 rule")
		}
	}
}

// check runs one sample through the judgments fusion makes.
func (r *fusionRules) check(s fusionSample) error {
	var wrong []string
	if s.ExpectHostRule != nil && r.hostRule(s.Rule) != *s.ExpectHostRule {
		wrong = append(wrong, fmt.Sprintf("规则 %s 算主机级故障为 %t，期望 %t", s.Rule, !*s.ExpectHostRule, *s.ExpectHostRule))
	}
	if s.ExpectPeer != nil && r.peer(s.Label) != *s.ExpectPeer {
		wrong = append(wrong, fmt.Sprintf("标签 %s 算同组标签为 %t，期望 %t", s.Label, !*s.ExpectPeer, *s.ExpectPeer))
	}
	if s.ExpectShared != nil && r.shared(s.Label) != *s.ExpectShared {
		wrong = append(wrong, fmt.Sprintf("标签 %s 算辅助标签为 %t，期望 %t", s.Label, !*s.ExpectShared, *s.ExpectShared))
	}
	if len(wrong) > 0 {
		return fmt.Errorf("%s", strings.Join(wrong, "；"))
	}
	return nil
}

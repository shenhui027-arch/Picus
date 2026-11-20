package alertpolicy

import (
	"embed"
	"strings"

	"github.com/prometheus/alertmanager/pkg/labels"

	"picus/internal/catalog"
)

//go:embed builtin/notification-policies/*.yaml builtin/inhibit-rules/*.yaml builtin/time-intervals/*.yaml
var builtin embed.FS

type Matcher struct {
	Label string `yaml:"label" json:"label"`
	Op    string `yaml:"op" json:"op"`
	Value string `yaml:"value" json:"value"`
}

func (m Matcher) compile() (*labels.Matcher, bool) {
	kind, ok := map[string]labels.MatchType{
		"=": labels.MatchEqual, "!=": labels.MatchNotEqual,
		"=~": labels.MatchRegexp, "!~": labels.MatchNotRegexp,
	}[m.Op]
	if !ok || strings.TrimSpace(m.Label) == "" {
		return nil, false
	}
	compiled, err := labels.NewMatcher(kind, m.Label, m.Value)
	return compiled, err == nil
}

func matches(matchers labels.Matchers, values map[string]string) bool {
	for _, m := range matchers {
		if !m.Matches(values[m.Name]) {
			return false
		}
	}
	return true
}

func init() {
	register("静默时段", intervalDir, func(e IntervalEntry) string { return e.Name }, resolveIntervals, nil)
	register("抑制规则", inhibitDir, func(e InhibitEntry) string { return e.Name }, resolveInhibits, nil)
	register("通知策略", policyDir, func(e PolicyEntry) string { return e.Name }, resolvePolicies, []catalog.FieldRule{
		{Path: "name", Merge: "fixed", Note: "策略名称是条目键。"},
		{Path: "parent", Merge: "fixed", Note: "根节点 default 的父节点固定为空。"},
		{Path: "passthrough", Merge: "fixed", Note: "透传接收器由 Alertmanager 导入写入。"},
	})
	_, activate, err := resolvePolicies("", "builtin/"+policyDir+"/*.yaml")
	if err != nil {
		panic(err)
	}
	activate()
}

func register[T any](name, dir string, keyOf func(T) string,
	resolve func(string, string) ([]T, func(), error), fields []catalog.FieldRule,
) {
	pattern := "builtin/" + dir + "/*.yaml"
	key := catalog.KeyField("name")
	catalog.Register(catalog.Domain{
		Name: name, Dir: dir, Key: key, Apply: catalog.Hot, WriteRole: "operator", Fields: fields,
		Build: func(root string) (func(), error) {
			_, activate, err := resolve(root, pattern)
			return activate, err
		},
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtin, pattern, key) },
		Effective: func(root string) ([]catalog.Doc, error) {
			entries, _, err := resolve(root, pattern)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(entries, keyOf)
		},
	})
}

func loadEntries[T any](root, dir, pattern string, keyOf func(T) string) ([]catalog.Item[T], error) {
	files, err := catalog.Load[T](builtin, pattern)
	if err != nil {
		return nil, err
	}
	base := make([]catalog.Item[T], 0, len(files))
	for _, file := range files {
		base = append(base, catalog.Item[T]{File: file.Name, Layer: "builtin", Index: -1, Value: file.Value})
	}
	if root == "" {
		return base, nil
	}
	site, err := catalog.LoadSite[T](root, dir)
	if err != nil {
		return nil, err
	}
	return catalog.Merge(base, site, func(item catalog.Item[T]) string { return keyOf(item.Value) },
		func(_, addition catalog.Item[T], _ bool, _ int) (catalog.Item[T], error) {
			if strings.TrimSpace(keyOf(addition.Value)) == "" {
				return addition, addition.Error("name", "不能为空")
			}
			return addition, nil
		})
}

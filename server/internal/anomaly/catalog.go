package anomaly

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

// Site directories under catalog.d.
const (
	ProfilesDir = "anomaly-profiles"
	RulesDir    = "anomaly-rules"
)

const (
	profilesFile = "builtin/profiles.yaml"
	rulesFile    = "builtin/rules.yaml"
)

//go:embed builtin/*.yaml
var builtinFS embed.FS

var (
	active    atomic.Pointer[Pack]
	publisher atomic.Pointer[func(context.Context) error]
	// sourceCheck validates Rule.Source against the metric dialects (registered by package
	// telemetry, which this package must not import). Nil skips the check.
	sourceCheck atomic.Pointer[func(Source) error]
)

// Active is the pack in force: the built-in catalog until catalog.Activate adds the site's.
func Active() *Pack { return active.Load() }

// UsePublisher sets what delivers the pack after a catalog change (alertrules.Service.publish).
// alertrules.New calls it; without it a change only updates Active.
func UsePublisher(fn func(context.Context) error) {
	if fn == nil {
		publisher.Store(nil)
		return
	}
	publisher.Store(&fn)
}

// UseSourceCheck sets how Rule.Source is checked against the metric dialects (package telemetry).
func UseSourceCheck(fn func(Source) error) {
	if fn == nil {
		sourceCheck.Store(nil)
		return
	}
	sourceCheck.Store(&fn)
}

func publish(ctx context.Context) error {
	if fn := publisher.Load(); fn != nil {
		return (*fn)(ctx)
	}
	return nil
}

var (
	profileKey = catalog.KeyField("category")
	ruleKey    = catalog.KeyField("name")
)

// Merge policies of a site entry onto an existing one, by dotted path ("*" matches one segment).
// A path not listed is replaced. Fixed paths may be repeated with the same value only.
var (
	profileFields = []catalog.FieldRule{
		{Path: "category", Merge: "fixed", Note: "已有类别的键不能修改。"},
		{Path: "onset_kind", Merge: "fixed", Note: "调查检测器按哪种指标判断由内置决定。"},
		{Path: "severity", Merge: "replace"},
		{Path: "baseline.*", Merge: "replace"},
		{Path: "seasonal.*", Merge: "replace"},
		{Path: "detect.*", Merge: "replace", Note: "for、absolute_min 同时用于调查里的检测器。"},
		{Path: "onset.*", Merge: "replace", Note: "只影响调查里的检测器。"},
		{Path: "exclude_metrics", Merge: "append", Note: "排除的指标只追加，不能删除下层已有项。"},
	}
	ruleFields = []catalog.FieldRule{
		{Path: "name", Merge: "fixed", Note: "更改名称请新建规则。"},
		{Path: "category", Merge: "fixed", Note: "已有规则的该字段不能修改。"},
		{Path: "form", Merge: "fixed", Note: "已有规则的该字段不能修改。"},
		{Path: "family", Merge: "fixed", Note: "已有规则的该字段不能修改。"},
		{Path: "source", Merge: "fixed", Note: "已有规则的该字段不能修改。"},
		{Path: "signal", Merge: "fixed", Note: "已有规则的信号不能修改；要换写法请新建规则并停用这条。"},
		{Path: "volume.expr", Merge: "fixed", Note: "已有规则的该字段不能修改。"},
		{Path: "volume.min", Merge: "replace"},
		{Path: "enabled", Merge: "replace"},
		{Path: "mode", Merge: "replace"},
		{Path: "severity", Merge: "replace"},
		{Path: "detect.*", Merge: "replace", Note: "覆盖所属类别的同名参数。"},
		{Path: "weekly", Merge: "replace"},
		{Path: "title", Merge: "replace"},
		{Path: "summary", Merge: "replace"},
		{Path: "description", Merge: "replace"},
	}
)

func init() {
	pack, _, _, err := resolve("")
	if err != nil {
		panic(err)
	}
	active.Store(pack)
	build := func(root string) (func(), error) {
		pack, _, _, err := resolve(root)
		if err != nil {
			return nil, err
		}
		return func() { active.Store(pack) }, nil
	}
	catalog.Register(catalog.Domain{
		Name: "异常检测参数", Dir: ProfilesDir, Key: profileKey, Apply: catalog.Hot, WriteRole: "admin",
		Fields: profileFields, Build: build, Publish: publish,
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtinFS, profilesFile, profileKey) },
		Effective: func(root string) ([]catalog.Doc, error) {
			_, profiles, _, err := resolve(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(profiles, func(p Profile) string { return string(p.Category) })
		},
	})
	catalog.Register(catalog.Domain{
		Name: "异常检测规则", Dir: RulesDir, Key: ruleKey, Apply: catalog.Hot, WriteRole: "admin",
		Fields: ruleFields, Build: build, Publish: publish,
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtinFS, rulesFile, ruleKey) },
		Effective: func(root string) ([]catalog.Doc, error) {
			_, _, rules, err := resolve(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(rules, func(r Rule) string { return r.Name })
		},
	})
}

// ResolveRule applies and validates exactly the overrides supported by a catalog rule.
// It does not publish or modify this pack.
func (p *Pack) ResolveRule(rule Rule) (Resolved, error) {
	if !validMode(rule.Mode) {
		return Resolved{}, fieldErr("mode", "运行模式应为 active 或 shadow")
	}
	resolved, err := resolveRule(rule, p.Profiles)
	if err == nil {
		err = validateRule(resolved)
	}
	return resolved, err
}

// resolve loads the built-in entries and, when root is set, the site's, merges them by key, checks
// them and resolves every rule against its profile. Nothing is activated.
func resolve(root string) (*Pack, []Profile, []Rule, error) {
	profiles, err := mergeEntries[Profile](root, ProfilesDir, profilesFile, "category", profileFields)
	if err != nil {
		return nil, nil, nil, err
	}
	rules, err := mergeEntries[Rule](root, RulesDir, rulesFile, "name", ruleFields)
	if err != nil {
		return nil, nil, nil, err
	}
	var issues catalog.Errors
	byCategory := make(map[Category]Profile, len(profiles))
	for _, p := range profiles {
		if err := validateProfile(p.value); err != nil {
			issues.Add(p.at(err))
			continue
		}
		byCategory[p.value.Category] = p.value
	}
	pack := &Pack{Profiles: byCategory}
	alerts := make(map[string]string)
	for _, r := range rules {
		resolved, err := pack.ResolveRule(r.value)
		if err == nil {
			name := AlertName(r.value.Name)
			if other, taken := alerts[name]; taken {
				err = fieldErr("name", "告警名 %s 与规则 %s 重复", name, other)
			}
			alerts[name] = r.value.Name
		}
		if err != nil {
			issues.Add(r.at(err))
			continue
		}
		resolved.CatalogLayers = r.layers
		pack.Rules = append(pack.Rules, resolved)
	}
	if err := issues.Err(); err != nil {
		return nil, nil, nil, err
	}
	slices.SortFunc(pack.Rules, func(a, b Resolved) int { return strings.Compare(a.Rule.Name, b.Rule.Name) })
	return pack, values(profiles), values(rules), nil
}

// entry is a merged entry and where its last change came from, for error messages.
type entry[T any] struct {
	value  T
	file   string                        // built-in file when no site item changed it
	item   *catalog.Item[map[string]any] // the last site item that changed it
	layers []string
}

func (e entry[T]) at(err error) error {
	path, message := "", err.Error()
	if f, ok := err.(catalog.FieldError); ok {
		path, message = strings.TrimPrefix(strings.TrimPrefix(f.Path, "$"), "."), f.Message
	}
	if e.item != nil {
		return e.item.Error(path, "%s", message)
	}
	p := "$"
	if path != "" {
		p += "." + path
	}
	return catalog.FieldError{File: e.file, Path: p, Message: message}
}

func values[T any](entries []entry[T]) []T {
	out := make([]T, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.value)
	}
	return out
}

// mergeEntries reads the built-in list file and the site entries of dir, merges each site entry onto
// the built-in one with the same key field following rules (a new key is a new entry), and decodes
// the results strictly into T.
func mergeEntries[T any](root, dir, builtinFile, keyField string, rules []catalog.FieldRule) ([]entry[T], error) {
	builtin, err := catalog.Load[[]map[string]any](builtinFS, builtinFile)
	if err != nil {
		return nil, err
	}
	type raw struct {
		fields map[string]any
		file   string
		item   *catalog.Item[map[string]any]
		layers []string
	}
	var base []raw
	for _, f := range builtin {
		for _, fields := range f.Value {
			base = append(base, raw{fields: fields, file: f.Name, layers: []string{"builtin"}})
		}
	}
	var site []catalog.Item[map[string]any]
	if root != "" {
		if site, err = catalog.LoadSite[map[string]any](root, dir); err != nil {
			return nil, err
		}
	}
	additions := make([]raw, 0, len(site))
	for i := range site {
		additions = append(additions, raw{fields: site[i].Value, item: &site[i], layers: []string{site[i].Layer}})
	}
	key := func(r raw) string { s, _ := r.fields[keyField].(string); return s }
	merged, err := catalog.Merge(base, additions, key, func(current, addition raw, exists bool, _ int) (raw, error) {
		if key(addition) == "" {
			return raw{}, addition.item.Error(keyField, "请输入条目键")
		}
		if !exists {
			return addition, nil
		}
		fields, err := mergeFields(current.fields, addition.fields, "", rules)
		if err != nil {
			if f, ok := err.(catalog.FieldError); ok {
				return raw{}, addition.item.Error(strings.TrimPrefix(f.Path, "$."), "%s", f.Message)
			}
			return raw{}, addition.item.Error("", "%v", err)
		}
		layers := current.layers
		if layers[len(layers)-1] != addition.item.Layer {
			layers = append(layers, addition.item.Layer)
		}
		return raw{fields: fields, file: current.file, item: addition.item, layers: layers}, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]entry[T], 0, len(merged))
	var issues catalog.Errors
	for _, r := range merged {
		e := entry[T]{file: r.file, item: r.item, layers: r.layers}
		value, err := decodeStrict[T](r.fields)
		if err != nil {
			issues.Add(e.at(fieldErr("", "%v", err)))
			continue
		}
		e.value = value
		out = append(out, e)
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// mergeFields applies patch onto base by the field rules: mappings merge key by key, lists under an
// "append" rule take the new values at their end, fixed fields may only repeat their value, and
// anything else is replaced.
func mergeFields(base, patch map[string]any, prefix string, rules []catalog.FieldRule) (map[string]any, error) {
	out := maps.Clone(base)
	for _, name := range slices.Sorted(maps.Keys(patch)) {
		value := patch[name]
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		switch policy(path, rules) {
		case "fixed":
			if current, ok := out[name]; ok && !sameYAML(current, value) {
				return nil, fieldErr(path, "已有条目的该字段不能修改")
			}
			out[name] = value
		case "append":
			current, _ := out[name].([]any)
			added, ok := value.([]any)
			if !ok {
				return nil, fieldErr(path, "应为列表")
			}
			for _, v := range added {
				if !slices.ContainsFunc(current, func(c any) bool { return sameYAML(c, v) }) {
					current = append(current, v)
				}
			}
			out[name] = current
		default:
			current, isMap := out[name].(map[string]any)
			next, nextMap := value.(map[string]any)
			if isMap && nextMap {
				merged, err := mergeFields(current, next, path, rules)
				if err != nil {
					return nil, err
				}
				out[name] = merged
				continue
			}
			out[name] = value
		}
	}
	return out, nil
}

func policy(path string, rules []catalog.FieldRule) string {
	parts := strings.Split(path, ".")
	for _, r := range rules {
		pattern := strings.Split(r.Path, ".")
		if len(pattern) != len(parts) {
			continue
		}
		match := true
		for i := range parts {
			if pattern[i] != "*" && pattern[i] != parts[i] {
				match = false
				break
			}
		}
		if match {
			return r.Merge
		}
	}
	return "replace"
}

func sameYAML(a, b any) bool {
	x, errA := yaml.Marshal(a)
	y, errB := yaml.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

func decodeStrict[T any](fields map[string]any) (T, error) {
	var value T
	data, err := yaml.Marshal(fields)
	if err != nil {
		return value, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err = dec.Decode(&value)
	return value, err
}

func fieldErr(path, format string, args ...any) catalog.FieldError {
	p := "$"
	if path != "" {
		p += "." + path
	}
	return catalog.FieldError{Path: p, Message: fmt.Sprintf(format, args...)}
}

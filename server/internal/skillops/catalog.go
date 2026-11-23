// Package skillops provides the versioned read-only operations available to skills.
package skillops

import (
	"embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"picus/internal/catalog"
	"picus/internal/skilltool"
)

const SiteDir = "skill-ops"
const opsPattern = "ops/*.yaml"

//go:embed ops/*.yaml
var files embed.FS

// Op is one active operation and its ordered variants.
type Op struct {
	ID, Component, Name, Title, TitleZhTW, TitleEn, Intent string
	TimeoutSeconds, MaxOutputKB, MaxRows                   int
	NormalPattern                                          string
	Params                                                 []skilltool.Param
	Requires                                               []skilltool.Precheck
	Variants                                               []skilltool.Variant
}

// Tool builds the run-time declaration of op (Kind op).
func (o Op) Tool() skilltool.Tool {
	return skilltool.Tool{
		Name: o.Name, Component: o.Component, Title: o.Title, TitleZhTW: o.TitleZhTW, TitleEn: o.TitleEn,
		Description: o.Intent, Params: o.Params, TimeoutSeconds: o.TimeoutSeconds, MaxOutputKB: o.MaxOutputKB, MaxRows: o.MaxRows,
		NormalPattern: o.NormalPattern, Op: &skilltool.Operation{Name: o.Name, Requires: o.Requires, Variants: o.Variants},
	}
}

type entry struct {
	ID             string                `yaml:"id"`
	Component      *string               `yaml:"component,omitempty"`
	Title          *string               `yaml:"title,omitempty"`
	TitleZhTW      *string               `yaml:"title.zh-TW,omitempty"`
	TitleEn        *string               `yaml:"title.en,omitempty"`
	Intent         *string               `yaml:"intent,omitempty"`
	TimeoutSeconds *int                  `yaml:"timeout_seconds,omitempty"`
	MaxOutputKB    *int                  `yaml:"max_output_kb,omitempty"`
	MaxRows        *int                  `yaml:"max_rows,omitempty"`
	NormalPattern  *string               `yaml:"normal_pattern,omitempty"`
	Params         *[]skilltool.Param    `yaml:"params,omitempty"`
	Requires       *[]skilltool.Precheck `yaml:"requires,omitempty"`
	Variants       []variantEntry        `yaml:"variants,omitempty"`
	Disable        *bool                 `yaml:"disable,omitempty"`
}

type variantEntry struct {
	Versions          string               `yaml:"versions,omitempty"`
	When              map[string]string    `yaml:"when,omitempty"`
	Requires          []skilltool.Precheck `yaml:"requires,omitempty"`
	skilltool.Request `yaml:",inline"`
}

func value[T any](v *T) T {
	if v != nil {
		return *v
	}
	var empty T
	return empty
}

func (e entry) op() Op {
	_, name, _ := strings.Cut(e.ID, ".")
	o := Op{ID: e.ID, Name: name, Component: value(e.Component), Title: value(e.Title), TitleZhTW: value(e.TitleZhTW),
		TitleEn: value(e.TitleEn), Intent: value(e.Intent), TimeoutSeconds: value(e.TimeoutSeconds),
		MaxOutputKB: value(e.MaxOutputKB), MaxRows: value(e.MaxRows), NormalPattern: value(e.NormalPattern), Params: value(e.Params), Requires: value(e.Requires)}
	for _, v := range e.Variants {
		o.Variants = append(o.Variants, skilltool.Variant{Versions: v.Versions, When: v.When, Requires: v.Requires, Request: v.Request})
	}
	return o
}

type directory struct {
	entries     []entry
	byComponent map[string][]Op
}

var loadBuiltinOnce = sync.OnceValues(loadBuiltin)
var active atomic.Pointer[directory]
var key = catalog.KeyField("id")

func init() {
	catalog.Register(catalog.Domain{
		Name: "技能操作", Dir: SiteDir, Key: key, Apply: catalog.Hot, Build: build,
		Builtin:   func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(files, opsPattern, key) },
		Effective: effectiveDocs,
		Fields: []catalog.FieldRule{
			{Path: "component", Merge: "fixed", Note: "组件与操作 ID 的前缀一致。"},
			{Path: "params", Merge: "replace", Note: "提供参数列表时整体替换。"},
			{Path: "requires", Merge: "replace", Note: "提供操作级前置检查时整体替换。"},
			{Path: "variants", Merge: "append", Note: "现场变体放在内置变体前，按列表顺序选择。"},
		},
	})
}

// Ops returns the active operations of component, in catalog order.
func Ops(component string) []Op {
	current := active.Load()
	if current == nil {
		var err error
		current, err = loadBuiltinOnce()
		if err != nil {
			panic(err)
		}
	}
	out := slices.Clone(current.byComponent[component])
	for i := range out {
		out[i].Params = slices.Clone(out[i].Params)
		for j := range out[i].Params {
			out[i].Params[j].Values = slices.Clone(out[i].Params[j].Values)
		}
		out[i].Requires = clonePrechecks(out[i].Requires)
		out[i].Variants = slices.Clone(out[i].Variants)
		for j := range out[i].Variants {
			v := &out[i].Variants[j]
			v.When = maps.Clone(v.When)
			v.Requires = clonePrechecks(v.Requires)
			v.Request = cloneRequest(v.Request)
		}
	}
	return out
}

func clonePrechecks(checks []skilltool.Precheck) []skilltool.Precheck {
	out := slices.Clone(checks)
	for i := range out {
		out[i].Request = cloneRequest(out[i].Request)
	}
	return out
}

func cloneRequest(r skilltool.Request) skilltool.Request {
	if r.SQL != nil {
		sql := *r.SQL
		r.SQL = &sql
	}
	r.Redis = slices.Clone(r.Redis)
	if r.Kafka != nil {
		kafka := *r.Kafka
		kafka.Params = maps.Clone(kafka.Params)
		r.Kafka = &kafka
	}
	if r.HTTP != nil {
		http := *r.HTTP
		http.Query = maps.Clone(http.Query)
		r.HTTP = &http
	}
	if r.MongoDB != nil {
		mongo := *r.MongoDB
		r.MongoDB = &mongo
	}
	if r.Etcd != nil {
		etcd := *r.Etcd
		r.Etcd = &etcd
	}
	if r.RocketMQ != nil {
		rocket := *r.RocketMQ
		rocket.ExtFields = maps.Clone(rocket.ExtFields)
		r.RocketMQ = &rocket
	}
	if r.Keepalived != nil {
		keepalived := *r.Keepalived
		r.Keepalived = &keepalived
	}
	return r
}

func index(entries []entry) *directory {
	d := &directory{entries: entries, byComponent: make(map[string][]Op)}
	for _, e := range entries {
		if !value(e.Disable) {
			op := e.op()
			d.byComponent[op.Component] = append(d.byComponent[op.Component], op)
		}
	}
	return d
}

func build(root string) (func(), error) {
	d, err := loadSite(root)
	if err != nil {
		return nil, err
	}
	return func() { active.Store(d) }, nil
}

func effectiveDocs(root string) ([]catalog.Doc, error) {
	d, err := loadSite(root)
	if err != nil {
		return nil, err
	}
	return catalog.ValueDocs(d.entries, entryKey)
}

func entryKey(e entry) string { return e.ID }

func loadBuiltin() (*directory, error) {
	packs, err := catalog.Load[[]entry](files, opsPattern)
	if err != nil {
		return nil, err
	}
	var issues catalog.Errors
	var entries []entry
	seen := make(map[string]bool)
	for _, file := range packs {
		for i, e := range file.Value {
			item := catalog.Item[entry]{File: file.Name, Index: i, Value: e}
			if seen[e.ID] {
				issues.Add(item.Error("id", "操作 ID 重复"))
			}
			seen[e.ID] = true
			if e.Disable != nil {
				issues.Add(item.Error("disable", "内置操作不能填写 disable"))
			}
			issues.Add(validate(item, e))
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("内置技能操作目录为空")
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return index(entries), nil
}

func loadSite(root string) (*directory, error) {
	base, err := loadBuiltinOnce()
	if err != nil || root == "" {
		return base, err
	}
	items, err := catalog.LoadSite[entry](root, SiteDir)
	if err != nil {
		return nil, err
	}
	builtin := make(map[string]bool)
	for _, item := range base.entries {
		builtin[item.ID] = true
	}
	seen := make(map[[2]string]bool)
	entries, err := catalog.Merge(base.entries, catalog.Values(items), entryKey,
		func(current, incoming entry, exists bool, i int) (entry, error) {
			item := items[i]
			layerID := [2]string{item.Layer, incoming.ID}
			if seen[layerID] {
				return entry{}, item.Error("id", "同一层的操作 ID 重复")
			}
			seen[layerID] = true
			if value(incoming.Disable) && !builtin[incoming.ID] {
				return entry{}, item.Error("disable", "只能禁用内置操作")
			}
			merged := incoming
			if exists {
				merged = merge(current, incoming)
			}
			return merged, validate(item, merged)
		})
	if err != nil {
		return nil, err
	}
	return index(entries), nil
}

func merge(e, add entry) entry {
	replace(&e.Component, add.Component)
	replace(&e.Title, add.Title)
	replace(&e.TitleZhTW, add.TitleZhTW)
	replace(&e.TitleEn, add.TitleEn)
	replace(&e.Intent, add.Intent)
	replace(&e.TimeoutSeconds, add.TimeoutSeconds)
	replace(&e.MaxOutputKB, add.MaxOutputKB)
	replace(&e.MaxRows, add.MaxRows)
	replace(&e.NormalPattern, add.NormalPattern)
	replace(&e.Params, add.Params)
	replace(&e.Requires, add.Requires)
	replace(&e.Disable, add.Disable)
	e.Variants = append(slices.Clone(add.Variants), e.Variants...)
	return e
}

func replace[T any](current **T, incoming *T) {
	if incoming != nil {
		*current = incoming
	}
}

var opName = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)

func validate(item catalog.Item[entry], e entry) error {
	o := e.op()
	component, _, _ := strings.Cut(e.ID, ".")
	if _, ok := skilltool.LookupComponent(o.Component); !ok {
		return item.Error("component", "未知组件或缺少组件名")
	}
	if component != o.Component || !opName.MatchString(o.Name) {
		return item.Error("id", "操作 ID 必须是组件名加操作名，操作名以小写字母开头，长度为 2–40")
	}
	if len(e.Variants) == 0 {
		return item.Error("variants", "至少需要一个变体")
	}
	tool := o.Tool()
	var issues catalog.Errors
	for _, problem := range skilltool.Check(skilltool.Manifest{Version: skilltool.ManifestVersion, Tools: []skilltool.Tool{tool}}) {
		issues.Add(item.Error(catalogField(problem.Field), "操作声明无效：%s", problem.Reason))
	}
	if err := issues.Err(); err != nil {
		return err
	}
	if v := skilltool.CheckReadOnly(tool); v != nil {
		return item.Error(catalogField(v.Field), "只读规则 %s：%s", v.Rule, v.Reason)
	}
	return nil
}

func catalogField(field string) string {
	switch field {
	case "description":
		return "intent"
	case "name":
		return "id"
	default:
		return strings.TrimPrefix(field, "op.")
	}
}

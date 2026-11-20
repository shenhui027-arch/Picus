// Package toolsets is the catalog of the tools an investigation has in full from its first turn
// (agent.Request.Resident). Every investigation of one kind of alert gets the same set, so a
// service's prompt cache serves its turns; the tools left out are declared in one line each and
// loaded when the model needs them (load_tools).
//
// The catalog is a list of rules, one built-in YAML file each, plus the site's additions under
// catalog.d/toolsets. A tool is on demand when some rule lists it under on_demand and no rule the
// alert matches lists it under resident; every other tool is resident, a tool added later among
// them. A rule's on_demand applies to every alert; its resident only to the alerts it matches.
package toolsets

import (
	"embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"picus/internal/agent"
	"picus/internal/catalog"
	"picus/internal/incidents"
)

// Rule is one entry of the catalog: a built-in file, or an entry of a site file.
type Rule struct {
	// ID names the rule; a site entry with the ID of an existing rule adds to it.
	ID    string `yaml:"id"`
	Match Match  `yaml:"match"`
	// Resident are the tools made resident on the alerts Match matches.
	Resident []string `yaml:"resident"`
	// OnDemand are the tools that start declared only, unless a rule the alert matches makes them resident.
	OnDemand []string `yaml:"on_demand"`
	Samples  []Sample `yaml:"samples"`
}

// A tool is named by its name, or by "mcp:<server>" for every tool of that MCP server
// (agent.Tool.Source) and "mcp:*" for the tools of every MCP server.

// Match tells the alerts a rule is for: it matches an alert when any one of its conditions holds.
// An empty Match matches no alert.
type Match struct {
	ObjectKinds []string          `yaml:"object_kinds"` // the incident's object kind is one of these
	HasLabels   []string          `yaml:"has_labels"`   // the alert carries one of these labels, not blank
	Labels      map[string]string `yaml:"labels"`       // the alert carries one of these labels with exactly this value
}

// Sample is an alert and what the whole catalog makes of it: each tool under Resident is resident
// and each under OnDemand is on demand (named as in Rule).
type Sample struct {
	ObjectKind string            `yaml:"object_kind"`
	Labels     map[string]string `yaml:"labels"`
	Resident   []string          `yaml:"resident"`
	OnDemand   []string          `yaml:"on_demand"`
}

// Set is a resolved catalog: the built-in rules with the site's additions merged in. It is immutable.
type Set struct {
	rules []Rule
}

// SiteDir is the sub-directory of the site catalog root (catalog.d) holding the site's additions.
const SiteDir = "toolsets"

//go:embed *.yaml
var builtins embed.FS

var builtin = sync.OnceValues(loadBuiltin)

var active atomic.Pointer[Set]

// The built-in catalog is active until startup activates the one with the site additions.
func init() {
	s, err := Builtin()
	if err != nil {
		panic(err)
	}
	active.Store(s)
	key := catalog.KeyField("id")
	catalog.Register(catalog.Domain{
		Name: "调查常驻工具", Dir: SiteDir, Build: build, Key: key, Apply: catalog.Hot,
		Fields: []catalog.FieldRule{
			{Path: "id", Merge: "fixed", Note: "已有工具集的键不能修改。"},
			{Path: "resident", Merge: "append", Note: "常驻工具只追加。"},
			{Path: "on_demand", Merge: "append", Note: "按需工具只追加。"},
			{Path: "match.object_kinds", Merge: "append", Note: "对象种类只追加。"},
			{Path: "match.has_labels", Merge: "append", Note: "要求存在的标签只追加。"},
			{Path: "match.labels", Merge: "patch", Note: "按标签名合并，已有名称的标签值可覆盖。"},
			{Path: "samples", Merge: "append", Note: "工具集样例只追加。"},
		},
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtins, "*.yaml", key) },
		Effective: func(root string) ([]catalog.Doc, error) {
			s, err := buildSet(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(s.rules, func(r Rule) string { return r.ID })
		},
	})
}

// Active returns the catalog in use: the built-in one, with the site additions once activated.
func Active() *Set { return active.Load() }

// Use makes s the active catalog; startup does it through the catalog registry, tests directly.
func Use(s *Set) { active.Store(s) }

// Builtin returns the shared, immutable catalog shipped with the server.
func Builtin() (*Set, error) { return builtin() }

// BuiltinFiles reads the built-in rules with their embedded file names.
func BuiltinFiles() ([]catalog.File[Rule], error) {
	return catalog.Load[Rule](builtins, "*.yaml")
}

// build reads the site additions under root/toolsets onto the built-in catalog; activating it
// makes the result the one investigations use. root "" is the built-in catalog alone.
func build(root string) (func(), error) {
	s, err := buildSet(root)
	if err != nil {
		return nil, err
	}
	return func() { Use(s) }, nil
}

func buildSet(root string) (*Set, error) {
	s, err := Builtin()
	if err != nil {
		return nil, err
	}
	if root == "" {
		return s, nil
	}
	items, err := catalog.LoadSite[Rule](root, SiteDir)
	if err != nil {
		return nil, err
	}
	// Every entry is checked on its own first; the valid ones are merged and their samples checked
	// against the result, so one run reports every problem of the site files.
	var issues catalog.Errors
	known := map[string]bool{}
	for _, r := range s.rules {
		known[r.ID] = true
	}
	var valid []catalog.Item[Rule]
	for _, item := range items {
		// An entry with a known id only adds to that rule, so it may carry just a match or just tools.
		err := validate(item.Value, known[item.Value.ID], item.Error)
		known[item.Value.ID] = true
		if err != nil {
			issues.Add(err)
			continue
		}
		valid = append(valid, item)
	}

	rules, err := catalog.Merge(s.rules, catalog.Values(valid), func(r Rule) string { return r.ID }, mergeRule)
	if err != nil {
		return nil, err
	}
	s = &Set{rules: rules}
	for _, item := range valid {
		for i, sample := range item.Value.Samples {
			if err := s.Check(sample); err != nil {
				issues.Add(item.Error(fmt.Sprintf("samples[%d]", i), "%v", err))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// loadBuiltin reads, validates and resolves the built-in files; their samples are checked by the tests.
func loadBuiltin() (*Set, error) {
	files, err := BuiltinFiles()
	if err != nil {
		return nil, err
	}
	rules := make([]Rule, 0, len(files))
	seen := make(map[string]bool, len(files))
	var issues catalog.Errors
	for _, file := range files {
		fieldError := func(path, format string, args ...any) catalog.FieldError {
			return catalog.FieldError{File: file.Name, Path: "$." + path, Message: fmt.Sprintf(format, args...)}
		}
		rule := file.Value
		issues.Add(validate(rule, false, fieldError))
		if file.Name != rule.ID+".yaml" {
			issues.Add(fieldError("id", "文件名必须为 %q", rule.ID+".yaml"))
		}
		if seen[rule.ID] {
			issues.Add(fieldError("id", "内置规则 id %q 重复", rule.ID))
		}
		seen[rule.ID] = true
		rules = append(rules, rule)
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return &Set{rules: rules}, nil
}

// Resident names the tools of tools an investigation of inc has in full from the start, in the
// order of tools.
func (s *Set) Resident(inc incidents.Incident, tools []agent.Tool) []string {
	var onDemand, resident []string
	for _, rule := range s.rules {
		onDemand = append(onDemand, rule.OnDemand...)
		if matchesIncident(rule.Match, inc) {
			resident = append(resident, rule.Resident...)
		}
	}

	names := []string{}
	for _, tool := range tools {
		if !includesTool(onDemand, tool) || includesTool(resident, tool) {
			names = append(names, tool.Name)
		}
	}
	return names
}

// Check tells whether the catalog makes of the sample's alert what the sample says; nil when it does.
func (s *Set) Check(sample Sample) error {
	inc := incidents.Incident{ObjectKind: sample.ObjectKind, Labels: sample.Labels}
	names := slices.Concat(sample.Resident, sample.OnDemand)
	tools := make([]agent.Tool, 0, len(names))
	for _, name := range names {
		tool := agent.Tool{Name: name, Source: "builtin"}
		if server, ok := strings.CutPrefix(name, "mcp:"); ok {
			tool.Name = "mcp_" + server + "__sample"
			tool.Source = name
		}
		tools = append(tools, tool)
	}

	resident := s.Resident(inc, tools)
	var issues catalog.Errors
	for i, tool := range tools {
		got := slices.Contains(resident, tool.Name)
		want := i < len(sample.Resident)
		switch {
		case want && !got:
			issues.Add(fmt.Errorf("%s 应常驻，实际按需", names[i]))
		case !want && got:
			issues.Add(fmt.Errorf("%s 应按需，实际常驻", names[i]))
		}
	}
	return issues.Err()
}

func mergeRule(current, addition Rule, exists bool, _ int) (Rule, error) {
	if !exists {
		return addition, nil
	}
	key := func(value string) string { return value }
	current.Resident = catalog.AppendUnique(current.Resident, addition.Resident, key)
	current.OnDemand = catalog.AppendUnique(current.OnDemand, addition.OnDemand, key)
	current.Match.ObjectKinds = catalog.AppendUnique(current.Match.ObjectKinds, addition.Match.ObjectKinds, key)
	current.Match.HasLabels = catalog.AppendUnique(current.Match.HasLabels, addition.Match.HasLabels, key)
	if len(addition.Match.Labels) > 0 {
		labels := make(map[string]string, len(current.Match.Labels)+len(addition.Match.Labels))
		maps.Copy(labels, current.Match.Labels)
		maps.Copy(labels, addition.Match.Labels)
		current.Match.Labels = labels
	}
	current.Samples = slices.Concat(current.Samples, addition.Samples)
	return current, nil
}

func matchesIncident(match Match, inc incidents.Incident) bool {
	if slices.Contains(match.ObjectKinds, inc.ObjectKind) {
		return true
	}
	for _, key := range match.HasLabels {
		if strings.TrimSpace(inc.Labels[key]) != "" {
			return true
		}
	}
	for key, value := range match.Labels {
		if inc.Labels[key] == value {
			return true
		}
	}
	return false
}

func includesTool(names []string, tool agent.Tool) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		switch {
		case name == "mcp:*":
			return strings.HasPrefix(tool.Source, "mcp:")
		case strings.HasPrefix(name, "mcp:"):
			return tool.Source == name
		default:
			return tool.Name == name
		}
	})
}

var (
	ruleIDPattern   = regexp.MustCompile(`^[a-z0-9_-]+$`)
	toolNamePattern = regexp.MustCompile(`^[a-z0-9_]+$`)
	objectKinds     = []string{
		incidents.ObjectPod, incidents.ObjectWorkload, incidents.ObjectService,
		incidents.ObjectContainer, incidents.ObjectProcess, incidents.ObjectUnit,
		incidents.ObjectHost, incidents.ObjectInstance, incidents.ObjectDevice,
	}
)

// validate checks one rule. extends: the rule adds to an existing one of the same id, which has
// its own tools and match already.
func validate(rule Rule, extends bool, fieldError func(string, string, ...any) catalog.FieldError) error {
	var issues catalog.Errors
	report := func(path, format string, args ...any) {
		issues.Add(fieldError(path, format, args...))
	}
	if !ruleIDPattern.MatchString(rule.ID) {
		report("id", "必填，只能包含小写字母、数字、_ 和 -")
	}
	match := rule.Match
	if !extends {
		if len(rule.Resident) == 0 && len(rule.OnDemand) == 0 {
			report("resident", "resident 和 on_demand 至少填写一项")
		}
		if len(rule.Resident) > 0 && len(match.ObjectKinds) == 0 && len(match.HasLabels) == 0 && len(match.Labels) == 0 {
			report("match", "填写 resident 时必须指定至少一个匹配条件")
		}
	}
	validateToolNames(rule.Resident, "resident", false, report)
	validateToolNames(rule.OnDemand, "on_demand", false, report)
	for i, kind := range match.ObjectKinds {
		if !slices.Contains(objectKinds, kind) {
			report(fmt.Sprintf("match.object_kinds[%d]", i), "未知对象种类 %q", kind)
		}
	}
	for i, label := range match.HasLabels {
		if label == "" || strings.ContainsFunc(label, unicode.IsSpace) {
			report(fmt.Sprintf("match.has_labels[%d]", i), "标签名不能为空或含有空白")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(match.Labels)) {
		if key == "" || match.Labels[key] == "" {
			report(fmt.Sprintf("match.labels[%q]", key), "标签的键和值都不能为空")
		}
	}
	for i, sample := range rule.Samples {
		path := fmt.Sprintf("samples[%d]", i)
		if sample.ObjectKind != "" && !slices.Contains(objectKinds, sample.ObjectKind) {
			report(path+".object_kind", "未知对象种类 %q", sample.ObjectKind)
		}
		if len(sample.Resident) == 0 && len(sample.OnDemand) == 0 {
			report(path+".resident", "resident 和 on_demand 至少填写一项")
		}
		validateToolNames(sample.Resident, path+".resident", true, report)
		validateToolNames(sample.OnDemand, path+".on_demand", true, report)
		for j, name := range sample.OnDemand {
			if slices.Contains(sample.Resident, name) {
				report(fmt.Sprintf("%s.on_demand[%d]", path, j), "工具 %q 也出现在 resident 中", name)
			}
		}
	}
	return issues.Err()
}

func validateToolNames(names []string, path string, sample bool, report func(string, string, ...any)) {
	seen := make(map[string]bool, len(names))
	for i, name := range names {
		field := fmt.Sprintf("%s[%d]", path, i)
		if server, ok := strings.CutPrefix(name, "mcp:"); ok {
			switch {
			case server == "", strings.ContainsFunc(server, unicode.IsSpace), server != "*" && strings.Contains(server, "*"):
				report(field, "无效的 MCP 工具名 %q", name)
			case sample && server == "*":
				report(field, "样例不能使用 mcp:*")
			}
		} else if !toolNamePattern.MatchString(name) {
			report(field, "普通工具名 %q 不能为空，只能包含小写字母、数字和 _", name)
		}
		if seen[name] {
			report(field, "工具 %q 重复", name)
		}
		seen[name] = true
	}
}

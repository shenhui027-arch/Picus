package changeskill

import (
	"embed"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"picus/internal/catalog"
	"picus/internal/skillops"
	"picus/internal/skilltool"
)

// The denoising rules and the per-component knowledge (version probes, action mappings, handling
// plans) grow with the ecosystem, so they are a catalog: the built-in entries under catalog/ plus
// the site's catalog.d/change-skill/. The code below only holds the algorithms.

//go:embed catalog/*.yaml
var builtinFiles embed.FS

// SiteDir is the catalog.d sub-directory of the site additions.
const SiteDir = "change-skill"

// CommonEntry is the name of the entry whose rules apply to every component.
const CommonEntry = "common"

// Command classes (CommandRule.Class and the keys of CommandRule.Subcommands).
const (
	ClassBrowse   = "browse"   // no side effect; folded out of the candidates
	ClassCwd      = "cwd"      // changes directory; becomes the working directory of later steps
	ClassObserve  = "observe"  // reads; kept as a check when it proves something, else folded
	ClassWrite    = "write"    // has a side effect; kept and mapped to an action
	ClassIdentity = "identity" // su, ssh, docker exec, an interactive client: never turned into a step
	ClassEdit     = "edit"     // interactive editor: intent only through a config diff, for a person
	ClassUnknown  = "unknown"  // nothing matched, or masked, or compound: for a person
)

// Evidence kinds a kept observation proves (CommandRule.Evidence values).
const (
	EvidenceVersion = "version"
	EvidenceHealth  = "health"
	EvidenceConfig  = "config"
)

// Probe kinds (Probe.Kind). Every one is a fixed, read-only probe; PR 3 runs them through the
// Edge. A plan can only name probes of its component's entry.
const (
	ProbePackage    = "package"     // rpm -q / dpkg-query of PackageParam, exact version
	ProbeBinary     = "binary"      // a fixed absolute Path with fixed Args (-v, --version, -t)
	ProbeSkillOp    = "skill_op"    // a read-only skill operation (internal/skillops) by Op
	ProbeReleaseDir = "release_dir" // a trusted release file under a registered install root
	ProbeUnitActive = "unit_active" // systemctl is-active of UnitParam
)

// Entry is one catalog entry: CommonEntry, or a component type ("nginx", "redis", "kafka").
// A site entry with the name of an earlier one appends to its lists; scalars it sets replace.
type Entry struct {
	Name  string `yaml:"name" json:"name"`
	Title string `yaml:"title,omitempty" json:"title,omitempty"`

	// Wrappers are prefixes stripped before classifying (sudo, time, nohup). CommonEntry only.
	Wrappers []string `yaml:"wrappers,omitempty" json:"wrappers,omitempty"`
	// TempPaths: a write whose targets are all under one of these moves to side evidence.
	TempPaths []string `yaml:"temp_paths,omitempty" json:"temp_paths,omitempty"`
	// Commands classify commands. Component rules are tried before the common ones.
	Commands []CommandRule `yaml:"commands,omitempty" json:"commands,omitempty"`

	// Units, Packages, ConfigRoots and InstallRoots bound the values the skill's parameters may
	// take: a plan parameter of kind unit must be an enum within Units, and so on.
	Units        []string     `yaml:"units,omitempty" json:"units,omitempty"`
	Packages     []string     `yaml:"packages,omitempty" json:"packages,omitempty"`
	ConfigRoots  []ConfigRoot `yaml:"config_roots,omitempty" json:"config_roots,omitempty"`
	InstallRoots []string     `yaml:"install_roots,omitempty" json:"install_roots,omitempty"`

	// Versions are the version probes, Checks the other read-only checks a plan may assert.
	Versions []Probe `yaml:"versions,omitempty" json:"versions,omitempty"`
	Checks   []Probe `yaml:"checks,omitempty" json:"checks,omitempty"`
	// Actions map write commands to allowlisted actions.
	Actions []ActionMapping `yaml:"actions,omitempty" json:"actions,omitempty"`
	// Plans are the handling plans per change kind.
	Plans []HandlingPlan `yaml:"plans,omitempty" json:"plans,omitempty"`
}

// CommandRule classifies the commands of some programs.
type CommandRule struct {
	// Programs are base names after the wrappers are stripped ("systemctl", "kafka-topics.sh").
	Programs []string `yaml:"programs" json:"programs"`
	// Class is the class when no subcommand matches (ClassUnknown when empty).
	Class string `yaml:"class,omitempty" json:"class,omitempty"`
	// Subcommands maps a class to the subcommands that have it. A subcommand is the first word
	// after the options (and their values, OptionsWithValue) at position SubcommandAt among the
	// non-option words; an entry of two words ("CONFIG SET") is tried before one word.
	Subcommands      map[string][]string `yaml:"subcommands,omitempty" json:"subcommands,omitempty"`
	SubcommandAt     int                 `yaml:"subcommand_at,omitempty" json:"subcommand_at,omitempty"`
	OptionsWithValue []string            `yaml:"options_with_value,omitempty" json:"options_with_value,omitempty"`
	CaseInsensitive  bool                `yaml:"case_insensitive,omitempty" json:"case_insensitive,omitempty"`
	// WriteArgs are options that make the command a write whatever its class ("sed -i").
	WriteArgs []string `yaml:"write_args,omitempty" json:"write_args,omitempty"`
	// InteractiveWithoutArgs: with no subcommand the program is an interactive client (ClassIdentity).
	InteractiveWithoutArgs bool `yaml:"interactive_without_args,omitempty" json:"interactive_without_args,omitempty"`
	// Evidence maps a subcommand ("*" for any) to what an observation of it proves: such an
	// observation is kept as a check even when it is not next to a write.
	Evidence map[string]string `yaml:"evidence,omitempty" json:"evidence,omitempty"`
}

// ConfigRoot is a host-local key and the paths it may stand for.
type ConfigRoot struct {
	Key   string   `yaml:"key" json:"key"`
	Paths []string `yaml:"paths" json:"paths"`
}

// Probe is a fixed read-only probe. Which fields apply depends on Kind.
type Probe struct {
	ID   string `yaml:"id" json:"id"`
	Kind string `yaml:"kind" json:"kind"`
	// ProbePackage, ProbeUnitActive, ProbeReleaseDir: the plan parameter giving the target.
	PackageParam string `yaml:"package_param,omitempty" json:"package_param,omitempty"`
	UnitParam    string `yaml:"unit_param,omitempty" json:"unit_param,omitempty"`
	RootParam    string `yaml:"root_param,omitempty" json:"root_param,omitempty"`
	// ProbeBinary: a fixed absolute path and fixed arguments, never taken from a command or a model.
	Path       string   `yaml:"path,omitempty" json:"path,omitempty"`
	Args       []string `yaml:"args,omitempty" json:"args,omitempty"`
	ExpectExit *int     `yaml:"expect_exit,omitempty" json:"expect_exit,omitempty"`
	// ProbeSkillOp: the skill operation id and fixed parameter values.
	Op       string            `yaml:"op,omitempty" json:"op,omitempty"`
	OpParams map[string]string `yaml:"op_params,omitempty" json:"op_params,omitempty"`
	Field    string            `yaml:"field,omitempty" json:"field,omitempty"`
	// ExpectEmpty: the check passes when the operation returns nothing.
	ExpectEmpty bool `yaml:"expect_empty,omitempty" json:"expect_empty,omitempty"`
	// ProbeReleaseDir: a glob under the root and the version pattern of the file name.
	Glob string `yaml:"glob,omitempty" json:"glob,omitempty"`
	// Pattern extracts the version (first group) from the output or file name.
	Pattern string `yaml:"pattern,omitempty" json:"pattern,omitempty"`
}

// ActionMapping turns a write command into an allowlisted action. Action may name an action the
// action catalog does not have yet: steps mapped to it are not executable (ValidatePlan).
type ActionMapping struct {
	Name   string         `yaml:"name" json:"name"`
	Title  string         `yaml:"title,omitempty" json:"title,omitempty"`
	Match  CommandMatch   `yaml:"match" json:"match"`
	Action string         `yaml:"action" json:"action"`
	Params map[string]Arg `yaml:"params,omitempty" json:"params,omitempty"`
	// Prechecks and Verify are probe ids (Versions or Checks) the step must assert before and after.
	Prechecks []string `yaml:"prechecks,omitempty" json:"prechecks,omitempty"`
	Verify    []string `yaml:"verify,omitempty" json:"verify,omitempty"`
	Rollback  Rollback `yaml:"rollback" json:"rollback"`
}

// CommandMatch says which classified commands a mapping takes.
type CommandMatch struct {
	Programs    []string `yaml:"programs,omitempty" json:"programs,omitempty"`
	Subcommands []string `yaml:"subcommands,omitempty" json:"subcommands,omitempty"`
	// Args must all appear among the words after the subcommand ("nginx -s reload").
	Args []string `yaml:"args,omitempty" json:"args,omitempty"`
	// Classes match by class instead of program (an editor, any write).
	Classes []string `yaml:"classes,omitempty" json:"classes,omitempty"`
	// ConfigRoot: the command's path arguments must fall under this config root key's paths.
	ConfigRoot string `yaml:"config_root,omitempty" json:"config_root,omitempty"`
}

// Arg is where an action parameter comes from: a plan parameter (by name).
type Arg struct {
	Param string `yaml:"param" json:"param"`
}

// Rollback of a mapped step specifies an action, manual instructions, or why no undo is needed.
type Rollback struct {
	Action       string `yaml:"action,omitempty" json:"action,omitempty"`
	SwapVersions bool   `yaml:"swap_versions,omitempty" json:"swap_versions,omitempty"`
	Manual       string `yaml:"manual,omitempty" json:"manual,omitempty"`
	None         string `yaml:"none,omitempty" json:"none,omitempty"`
}

func validRollback(action, manual, none string) bool {
	switch {
	case action != "":
		return manual == "" && none == ""
	case manual != "":
		return none == "" && strings.TrimSpace(manual) != ""
	default:
		return strings.TrimSpace(none) != ""
	}
}

// HandlingPlan is how one kind of change is carried out on this component.
type HandlingPlan struct {
	Kind           string     `yaml:"kind" json:"kind"` // upgrade, config_change
	Roles          []PlanRole `yaml:"roles" json:"roles"`
	Order          string     `yaml:"order" json:"order"` // canary_first, replicas_first
	ObserveSeconds int        `yaml:"observe_seconds" json:"observe_seconds"`
	Prechecks      []string   `yaml:"prechecks" json:"prechecks"`
	Verify         []string   `yaml:"verify" json:"verify"`
	RollbackOrder  []string   `yaml:"rollback_order" json:"rollback_order"`
	Manual         string     `yaml:"manual,omitempty" json:"manual,omitempty"`
}

// Rules is the merged catalog: the common entry and the components by name.
type Rules struct {
	Common     Entry
	Components map[string]Entry
}

// Component returns the merged entry of a component type, false when the catalog has none.
func (r *Rules) Component(name string) (Entry, bool) {
	e, ok := r.Components[name]
	return e, ok
}

var active atomic.Pointer[Rules]

var builtin = sync.OnceValue(func() *Rules {
	rules, _, err := loadBuiltin()
	if err != nil {
		panic(err)
	}
	return rules
})
var entryKey = catalog.KeyField("name")

const builtinPattern = "catalog/*.yaml"

var (
	actionIDPattern = regexp.MustCompile(`^[a-z]+(\.[a-z_]+)+$`)
	roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

func shellMeta(s string) bool { return strings.ContainsAny(s, ";|&$<>`\r\n\x00") }

// Current is the active catalog: the built-in one until the site's is activated.
func Current() *Rules {
	if rules := active.Load(); rules != nil {
		return rules
	}
	return builtin()
}

func loadBuiltin() (*Rules, []Entry, error) {
	files, err := catalog.Load[Entry](builtinFiles, builtinPattern)
	if err != nil {
		return nil, nil, err
	}
	entries := make([]Entry, 0, len(files))
	for _, file := range files {
		entries = append(entries, file.Value)
	}
	rules, err := mergeEntries(entries, nil)
	if err == nil {
		err = checkRules(rules)
	}
	return rules, entries, err
}

func resolveSite(root string) (*Rules, []Entry, error) {
	_, base, err := loadBuiltin()
	if err != nil {
		return nil, nil, err
	}
	site, err := catalog.LoadSite[Entry](root, SiteDir)
	if err != nil {
		return nil, nil, err
	}
	rules, err := mergeEntries(base, catalog.Values(site))
	if err == nil {
		err = checkRules(rules)
	}
	if err != nil {
		var field catalog.FieldError
		if errors.As(err, &field) {
			for i := len(site) - 1; i >= 0; i-- {
				if site[i].Value.Name == field.File {
					return nil, nil, site[i].Error(strings.TrimPrefix(field.Path, "$."), "%s", field.Message)
				}
			}
		}
		return nil, nil, err
	}
	entries := []Entry{rules.Common}
	for _, name := range slices.Sorted(maps.Keys(rules.Components)) {
		entries = append(entries, rules.Components[name])
	}
	return rules, entries, nil
}

func mergeEntries(base, site []Entry) (*Rules, error) {
	for _, e := range site {
		if e.Name == CommonEntry && (e.Title != "" || len(e.Units)+len(e.Packages)+len(e.ConfigRoots)+
			len(e.InstallRoots)+len(e.Versions)+len(e.Checks)+len(e.Actions)+len(e.Plans) != 0) {
			return nil, catalog.FieldError{File: e.Name, Path: "$.name", Message: "common 只允许配置 wrappers、temp_paths、commands"}
		}
	}
	rules := &Rules{Components: map[string]Entry{}}
	for _, e := range slices.Concat(base, site) {
		if e.Name == "" {
			return nil, catalog.FieldError{Path: "$.name", Message: "目录条目名称不能为空"}
		}
		dst := rules.Components[e.Name]
		if e.Name == CommonEntry {
			dst = rules.Common
		}
		dst.Name = e.Name
		if e.Title != "" {
			dst.Title = e.Title
		}
		dst.Commands = append(dst.Commands, e.Commands...)
		dst.Wrappers = append(dst.Wrappers, e.Wrappers...)
		dst.TempPaths = append(dst.TempPaths, e.TempPaths...)
		dst.Units = append(dst.Units, e.Units...)
		dst.Packages = append(dst.Packages, e.Packages...)
		dst.InstallRoots = catalog.AppendUnique(dst.InstallRoots, e.InstallRoots, func(s string) string { return s })
		dst.ConfigRoots = mergeBy(dst.ConfigRoots, e.ConfigRoots, func(r ConfigRoot) string { return r.Key })
		dst.Versions = mergeBy(dst.Versions, e.Versions, func(p Probe) string { return p.ID })
		dst.Checks = mergeBy(dst.Checks, e.Checks, func(p Probe) string { return p.ID })
		dst.Actions = mergeBy(dst.Actions, e.Actions, func(a ActionMapping) string { return a.Name })
		dst.Plans = mergeBy(dst.Plans, e.Plans, func(p HandlingPlan) string { return p.Kind })
		if e.Name == CommonEntry {
			rules.Common = dst
		} else {
			rules.Components[e.Name] = dst
		}
	}
	return rules, nil
}

func mergeBy[T any](base, additions []T, key func(T) string) []T {
	merged, _ := catalog.Merge(base, additions, key, func(_ T, next T, _ bool, _ int) (T, error) {
		return next, nil
	})
	return merged
}

func checkRules(r *Rules) error {
	entries := []Entry{r.Common}
	for _, name := range slices.Sorted(maps.Keys(r.Components)) {
		entries = append(entries, r.Components[name])
	}
	classes := []string{ClassBrowse, ClassCwd, ClassObserve, ClassWrite, ClassIdentity, ClassEdit, ClassUnknown}
	for _, e := range entries {
		fail := func(field, message string) error {
			return catalog.FieldError{File: e.Name, Path: "$." + field, Message: message}
		}
		for i, c := range e.Commands {
			field := fmt.Sprintf("commands[%d]", i)
			if c.Class != "" && !slices.Contains(classes, c.Class) {
				return fail(field+".class", "命令分类无效")
			}
			for class := range c.Subcommands {
				if !slices.Contains(classes, class) {
					return fail(field+".subcommands."+class, "命令分类无效")
				}
			}
			if len(c.Programs) == 0 || slices.ContainsFunc(c.Programs, func(p string) bool {
				return p == "" || strings.ContainsAny(p, "/\\ \t\r\n")
			}) {
				return fail(field+".programs", "须填写程序名")
			}
		}
		probes := map[string]bool{}
		for _, list := range []struct {
			field string
			items []Probe
		}{{"versions", e.Versions}, {"checks", e.Checks}} {
			for i, p := range list.items {
				field := fmt.Sprintf("%s[%d]", list.field, i)
				if probes[p.ID] || !strings.HasPrefix(p.ID, e.Name+".") || p.ID == e.Name+"." {
					return fail(field+".id", "探测 ID 重复或不属于该组件")
				}
				probes[p.ID] = true
				badField, message := checkProbe(e, p)
				if badField != "" {
					return fail(field+"."+badField, message)
				}
			}
		}
		unknownProbe := func(id string) bool { return !probes[id] }
		for i, a := range e.Actions {
			field := fmt.Sprintf("actions[%d]", i)
			if !actionIDPattern.MatchString(a.Action) {
				return fail(field+".action", "动作 ID 无效")
			}
			for name, arg := range a.Params {
				if !slices.Contains(e.InstallRoots, arg.Param) &&
					!slices.Contains([]string{"unit", "package", "from_version", "to_version"}, arg.Param) &&
					!slices.ContainsFunc(e.ConfigRoots, func(root ConfigRoot) bool { return root.Key == arg.Param }) {
					return fail(field+".params."+name, "引用的计划参数未登记")
				}
			}
			if !validRollback(a.Rollback.Action, a.Rollback.Manual, a.Rollback.None) ||
				a.Rollback.Action != "" && !actionIDPattern.MatchString(a.Rollback.Action) {
				return fail(field+".rollback", "回滚须指定一个动作、人工说明或无需回滚的原因")
			}
			if slices.ContainsFunc(slices.Concat(a.Prechecks, a.Verify), unknownProbe) {
				return fail(field, "前置或验证探测未登记")
			}
		}
		for i, p := range e.Plans {
			field := fmt.Sprintf("plans[%d]", i)
			if p.Kind != "upgrade" && p.Kind != "config_change" {
				return fail(field+".kind", "处置计划类型无效")
			}
			if !slices.ContainsFunc(p.Roles, func(r PlanRole) bool { return r.MinNodes >= 1 }) ||
				slices.ContainsFunc(p.Roles, func(r PlanRole) bool { return r.MinNodes < 0 || !roleNamePattern.MatchString(r.Name) }) {
				return fail(field+".roles", "角色名称或最少节点数无效")
			}
			if p.ObserveSeconds < 0 || p.ObserveSeconds > 3600 {
				return fail(field+".observe_seconds", "观察时间须在 0 到 3600 秒之间")
			}
			if slices.ContainsFunc(slices.Concat(p.Prechecks, p.Verify), unknownProbe) {
				return fail(field, "前置或验证探测未登记")
			}
		}
	}
	return nil
}

func checkProbe(e Entry, p Probe) (string, string) {
	if p.Pattern != "" || p.Kind == ProbeReleaseDir {
		re, err := regexp.Compile(p.Pattern)
		if err != nil || re.NumSubexp() != 1 {
			return "pattern", "版本表达式须有一个捕获组"
		}
	}
	switch p.Kind {
	case ProbeBinary:
		if !path.IsAbs(p.Path) || path.Clean(p.Path) != p.Path || shellMeta(p.Path) {
			return "path", "程序须使用规范的绝对路径"
		}
		if slices.ContainsFunc(p.Args, shellMeta) {
			return "args", "探测参数不能包含 shell 元字符"
		}
	case ProbePackage:
		if p.PackageParam == "" {
			return "package_param", "缺少发行包参数"
		}
	case ProbeUnitActive:
		if p.UnitParam == "" {
			return "unit_param", "缺少服务单元参数"
		}
	case ProbeReleaseDir:
		if !slices.Contains(e.InstallRoots, p.RootParam) {
			return "root_param", "安装根键未登记"
		}
		if p.Glob == "" || path.IsAbs(p.Glob) || slices.Contains(strings.Split(p.Glob, "/"), "..") {
			return "glob", "须填写安装根内的相对模式"
		}
	case ProbeSkillOp:
		ops := skillops.Ops(e.Name)
		idx := slices.IndexFunc(ops, func(op skillops.Op) bool { return op.ID == p.Op })
		if idx < 0 {
			return "op", "只读技能操作未登记"
		}
		for name := range p.OpParams {
			if !slices.ContainsFunc(ops[idx].Params, func(param skilltool.Param) bool { return param.Name == name }) {
				return "op_params." + name, "技能操作无此参数"
			}
		}
	default:
		return "kind", "探测类型无效"
	}
	return "", ""
}

func init() {
	active.Store(Current())
	catalog.Register(catalog.Domain{
		Name: "变更提炼", Dir: SiteDir, Build: build, Key: entryKey, Apply: catalog.Hot, WriteRole: "admin",
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtinFiles, builtinPattern, entryKey) },
		Effective: func(root string) ([]catalog.Doc, error) {
			_, entries, err := resolveSite(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(entries, func(e Entry) string { return e.Name })
		},
		Fields: []catalog.FieldRule{
			{Path: "name", Merge: "fixed"}, {Path: "commands", Merge: "append"},
			{Path: "units", Merge: "append"}, {Path: "packages", Merge: "append"},
			{Path: "config_roots", Merge: "append", Note: "同键替换"},
			{Path: "install_roots", Merge: "append"},
			{Path: "versions", Merge: "patch", Note: "按 ID 合并"},
			{Path: "checks", Merge: "patch", Note: "按 ID 合并"},
			{Path: "actions", Merge: "patch", Note: "按名称合并"},
			{Path: "plans", Merge: "patch", Note: "按类型合并"},
		},
	})
}

func build(root string) (func(), error) {
	rules, _, err := resolveSite(root)
	return func() { active.Store(rules) }, err
}

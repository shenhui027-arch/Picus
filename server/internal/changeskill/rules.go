package changeskill

import (
	"embed"
	"sync/atomic"

	"picus/internal/catalog"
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

// Rollback of a mapped step: an action (with the versions swapped for a package switch), or a
// manual instruction. One of the two is required.
type Rollback struct {
	Action       string `yaml:"action,omitempty" json:"action,omitempty"`
	SwapVersions bool   `yaml:"swap_versions,omitempty" json:"swap_versions,omitempty"`
	Manual       string `yaml:"manual,omitempty" json:"manual,omitempty"`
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

// Current is the active catalog: the built-in one until the site's is activated.
func Current() *Rules {
	// TODO(codex): return active.Load(); when nil (before init finished, or in a test that never
	// activated a site catalog) load the built-in once with loadBuiltin and panic on error, like
	// skillops.Ops does.
	return &Rules{Components: map[string]Entry{}}
}

// loadBuiltin parses catalog/*.yaml (each file one Entry) and checks it with checkRules.
func loadBuiltin() (*Rules, []Entry, error) {
	// TODO(codex): read builtinFiles with catalog.BuiltinDocs(builtinFiles, "catalog/*.yaml",
	// catalog.KeyField("name")), decode each doc strictly (yaml.Decoder.KnownFields(true)) into
	// Entry, merge with mergeEntries(nil, entries), check with checkRules. Return the merged
	// Rules and the entries in file order (for Effective).
	return nil, nil, nil
}

// resolveSite merges the site files under root/SiteDir over the built-in entries.
func resolveSite(root string) (*Rules, []Entry, error) {
	// TODO(codex): like incidents.resolveFusionSite: load the built-in entries, read the site files
	// with catalog.LoadSite for this domain (layers: top-level files sorted by name, then ui/),
	// decode strictly, mergeEntries(builtin, site), checkRules. Errors carry file and field path
	// (catalog.FieldError).
	return nil, nil, nil
}

// mergeEntries applies later entries over earlier ones of the same name: lists are appended
// (Commands, Units, Packages, ConfigRoots by Key, Versions/Checks by ID, Actions by Name, Plans by
// Kind: an entry with an existing key replaces that element), set scalars replace.
func mergeEntries(base, site []Entry) (*Rules, error) {
	// TODO(codex): build Rules{Common: the CommonEntry, Components: the rest by Name}. A site
	// entry named CommonEntry may only add Wrappers, TempPaths and Commands (error otherwise).
	return nil, nil
}

// checkRules validates the merged catalog. Errors name the entry and the field.
//   - every class in Commands is one of the Class* constants; programs are non-empty base names
//     without "/" or spaces;
//   - probe ids are unique within an entry and prefixed "<name>."; Kind is a Probe* constant and
//     has its fields (binary: absolute clean Path, no shell metacharacters in Args; skill_op: Op
//     exists in skillops.Ops(name) and OpParams are its parameters; release_dir: RootParam in
//     InstallRoots, Glob relative without ".."; Pattern compiles with exactly one group);
//   - each ActionMapping: Action matches ^[a-z]+(\.[a-z_]+)+$ (registered or not), Params refer to
//     the parameter names a plan can have (unit, package, from_version, to_version, a ConfigRoots
//     key, an InstallRoots key), Prechecks/Verify are probe ids of the entry, Rollback has exactly
//     one of Action or Manual;
//   - each HandlingPlan: Kind upgrade|config_change, at least one role with min_nodes >= 1, role
//     names ^[a-z][a-z0-9-]{0,31}$, probe ids exist, ObserveSeconds 0..3600.
func checkRules(r *Rules) error {
	// TODO(codex): implement the checks above.
	return nil
}

func init() {
	// TODO(codex): load the built-in catalog (panic on error, it ships with the product), store it
	// in active, and register the domain like internal/incidents/fusioncatalog.go:
	//
	//	catalog.Register(catalog.Domain{Name: "变更提炼", Dir: SiteDir, Build: build, Key: key,
	//		Apply: catalog.Hot, WriteRole: "admin", Builtin: ..., Effective: ..., Fields: [...]})
	//
	// Fields: name fixed; commands/units/packages/config_roots/install_roots append; versions,
	// checks, actions, plans merge by id/name/kind. Add deploy/catalog.d/change-skill/ with an
	// example file whose content is all comments (cmd/picus TestEveryEditableDomainShipsItsSiteDirectory)
	// and a row in deploy/catalog.d/README.md.
	_ = catalog.Hot
}

// build is catalog.Domain.Build: resolve the site and return the activation.
func build(root string) (func(), error) {
	// TODO(codex): rules, _, err := resolveSite(root); return func() { active.Store(rules) }, err.
	return func() {}, nil
}

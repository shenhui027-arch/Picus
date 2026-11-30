// Package changeskill distils a closed change record into a skill draft and takes it through
// review (docs/设计/变更沉淀成技能.md §3, milestone PR 2 "能提炼和发布").
//
// The pipeline is fixed: the change's structured command events are denoised by rules (Denoise),
// a model proposes a plan from the denoised steps only (Propose), the plan is checked against the
// action catalog and the component's entry (ValidatePlan), and the package is rendered from the
// plan (Render). Nothing a person or the model writes becomes a file directly: an edit changes the
// plan, the package is rendered again. A plan can only name registered fixed actions with typed
// parameters; there is no field for a script, a command or a shell.
//
// A draft is published by an admin other than its author; publishing freezes the content by its
// digest. Running a published skill (PR 3) is NOT part of this package.
package changeskill

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/llm"
	"picus/internal/skills"
)

// Status of a revision.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusArchived  = "archived"
)

// Phases of a step, in the order a plan lists them.
const (
	PhasePrecheck     = "precheck"      // read-only checks before anything is written
	PhaseVersionCheck = "version_check" // the source version on every host
	PhaseChange       = "change"        // one allowlisted action, or a manual step
	PhaseVerify       = "verify"        // read-only assertions after the change
)

// Parameter kinds of a plan (params.yaml). Each is bounded by the component's entry.
const (
	ParamUnit    = "unit"     // enum within Entry.Units
	ParamPackage = "package"  // enum within Entry.Packages
	ParamVersion = "version"  // from_version / to_version, from Plan.VersionPairs
	ParamPathKey = "path_key" // a ConfigRoots or InstallRoots key, resolved on the host
	ParamInt     = "int"      // Min..Max, within the action parameter's own bounds
	ParamEnum    = "enum"     // Values
)

// Finding rules. Level error makes the draft not executable; it never blocks saving a draft.
const (
	RuleSchema             = "schema"              // the plan does not parse or misses a field
	RuleActionUnregistered = "action-unregistered" // actioncatalog has no such action
	RuleActionNotMapped    = "action-not-mapped"   // registered, but not an action of this component
	RuleParamUnknown       = "param-unknown"       // not a parameter of the action / not declared
	RuleParamOutOfRange    = "param-out-of-range"  // a value or a declared range the action refuses
	RuleScript             = "script"              // any attempt to carry a script or command line
	RuleProbeUnknown       = "probe-unknown"       // a check that is not a probe of the entry
	RuleEvidenceMissing    = "evidence-missing"    // a change step without evidence ids
	RuleEvidenceUnknown    = "evidence-unknown"    // an evidence id not in the draft's evidence
	RuleRollbackMissing    = "rollback-missing"    // a change step with no rollback entry
	RuleRoleUnknown        = "role-unknown"        // a step of a role the plan does not declare
	RuleVersionPair        = "version-pair"        // no version pair, or one outside the change
	RuleManualStep         = "manual-step"         // warning: a step left to a person
	RuleSourceNotSuccess   = "source-not-success"  // the change was not labelled success
	RuleGap                = "gap"                 // warning: the change has capture gaps
)

// Finding levels.
const (
	LevelError   = "error"
	LevelWarning = "warning"
)

// Finding is one result of ValidatePlan.
type Finding struct {
	Rule    string `json:"rule"`
	Level   string `json:"level"`
	Step    string `json:"step,omitempty"`  // PlanStep.ID
	Field   string `json:"field,omitempty"` // e.g. "params.unit"
	Message string `json:"message"`         // zh-CN, for logs and the API; the UI translates Rule
}

// EvidenceRef points a step at one command record and the replay moment it happened at.
type EvidenceRef struct {
	EventID   int64     `json:"event_id"`
	WindowID  int64     `json:"window_id"`
	SessionID int64     `json:"session_id"`
	DeviceID  int64     `json:"device_id"`
	Seq       int       `json:"seq"`
	StartedAt time.Time `json:"started_at"`
	// OffsetMs is StartedAt minus the session's start: where the replay seeks to.
	OffsetMs int64 `json:"offset_ms"`
}

// Plan is the structured skill a draft holds: what the model proposes and a person edits. The
// package files are rendered from it (Render). JSON shape = the model's output schema.
type Plan struct {
	Name        string `json:"name"`  // skill directory name, ^[a-z0-9]+(-[a-z0-9]+)*$, <= 64
	Title       string `json:"title"` // metadata title
	Description string `json:"description"`
	Component   string `json:"component"`
	Kind        string `json:"kind"` // HandlingPlan.Kind: upgrade, config_change
	// Summary, Risks and Manual are the Markdown sections of SKILL.md.
	Summary      string        `json:"summary"`
	Risks        []string      `json:"risks"`
	Manual       []string      `json:"manual"`
	Roles        []PlanRole    `json:"roles"`
	Params       []PlanParam   `json:"params"`
	VersionPairs []VersionPair `json:"version_pairs"`
	Steps        []PlanStep    `json:"steps"`
	// ConfigEdits holds the reviewed configuration input by config.apply step ID.
	ConfigEdits map[string]ConfigEdit `json:"config_edits,omitempty"`
	// Rollback lists, in execution order, how each change step is undone.
	Rollback []RollbackStep `json:"rollback"`
	// OpenQuestions are what the model could not settle from the evidence; shown to the reviewer.
	OpenQuestions []string `json:"open_questions"`
}

// SwitchesVersion reports whether the plan can change the installed package version.
func (p Plan) SwitchesVersion() bool {
	return slices.ContainsFunc(p.Steps, func(s PlanStep) bool { return s.Action == "package.switch_version" }) ||
		slices.ContainsFunc(p.Rollback, func(s RollbackStep) bool { return s.Action == "package.switch_version" })
}

type ConfigEdit struct {
	File   string `json:"file"`
	Format string `json:"format"`
	Fields string `json:"fields"` // canonical JSON object of field names and string values
}

// PlanRole is a role hosts are bound to when the skill runs.
type PlanRole struct {
	Name     string `json:"name" yaml:"name"`
	MinNodes int    `json:"min_nodes" yaml:"min_nodes"`
	Order    int    `json:"order" yaml:"order,omitempty"` // 1 runs first
	// SourceDevices are the recorded devices the role was inferred from (provenance only; never
	// rendered into the package with names).
	SourceDevices []int64 `json:"source_devices,omitempty" yaml:"-"`
}

// PlanParam is one typed parameter of the skill.
type PlanParam struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // Param* constant
	Values   []string `json:"values,omitempty"`
	Min      *int     `json:"min,omitempty"`
	Max      *int     `json:"max,omitempty"`
	Default  string   `json:"default,omitempty"`
	Required bool     `json:"required"`
}

// VersionPair is a reviewed source -> target combination the skill applies to.
type VersionPair struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// PlanStep is one ordered step. A change step has an Action (with Params) or is Manual; a check
// step names Probes. Params values are literals or "{{param}}" references to Plan.Params.
type PlanStep struct {
	ID        string            `json:"id"` // s1, s2, ...
	Phase     string            `json:"phase"`
	Role      string            `json:"role"`
	Title     string            `json:"title"`
	Action    string            `json:"action,omitempty"`
	Params    map[string]string `json:"params,omitempty"`
	Probes    []string          `json:"probes,omitempty"`
	Manual    string            `json:"manual,omitempty"`
	Evidence  []int64           `json:"evidence"` // change event ids
	DependsOn []string          `json:"depends_on,omitempty"`
	// Executable is set by ValidatePlan, never trusted from input.
	Executable bool `json:"executable"`
}

// RollbackStep describes how to undo one change step or why no undo is needed.
type RollbackStep struct {
	ForStep string            `json:"for_step"`
	Action  string            `json:"action,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
	Manual  string            `json:"manual,omitempty"`
	None    string            `json:"none,omitempty"`
}

// Summary is a revision as lists show it.
type Summary struct {
	ID             int64      `json:"id"`
	SkillName      string     `json:"skill_name"`
	Revision       int        `json:"revision"`
	Title          string     `json:"title"`
	Component      string     `json:"component"`
	Status         string     `json:"status"`
	Executable     bool       `json:"executable"`
	SourceChangeID *int64     `json:"source_change_id"` // nil once the change record is purged
	SourceOutcome  string     `json:"source_outcome"`
	Author         string     `json:"author"` // display name
	AuthorID       int64      `json:"-"`
	Reviewer       string     `json:"reviewer,omitempty"`
	ContentDigest  string     `json:"content_digest"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	PublishedAt    *time.Time `json:"published_at,omitempty"`
	ArchivedAt     *time.Time `json:"archived_at,omitempty"`
	// ExpiresAt is when an unpublished draft is purged (UpdatedAt + draft retention).
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	ErrorCount   int        `json:"error_count"`
	WarningCount int        `json:"warning_count"`
}

// Draft is a revision with everything the review page needs.
type Draft struct {
	Summary
	Plan        Plan              `json:"plan"`
	Evidence    DenoiseResult     `json:"evidence"`
	Findings    []Finding         `json:"findings"`
	Files       map[string]string `json:"files"` // rendered package, path -> text
	Model       string            `json:"model"`
	ArchiveNote string            `json:"archive_note,omitempty"`
	// CanPublish / CanEdit / CanArchive are for the asking user.
	CanPublish bool `json:"can_publish"`
	CanEdit    bool `json:"can_edit"`
	CanArchive bool `json:"can_archive"`
}

// ExtractRequest is what POST /api/v1/changes/{id}/skill-drafts takes.
type ExtractRequest struct {
	// Component is the component type of the entry to use; empty takes the change's component.
	Component string `json:"component"`
	// Kind is the HandlingPlan kind; empty lets the model choose among the entry's plans.
	Kind string `json:"kind"`
}

// UpdateRequest is what PUT /api/v1/change-skills/{id} takes: the whole edited plan.
type UpdateRequest struct {
	Plan Plan `json:"plan"`
}

// PublishRequest is what POST /api/v1/change-skills/{id}/publish takes. Digest is the digest the
// reviewer saw; a draft edited since is refused.
type PublishRequest struct {
	Digest string `json:"digest"`
}

// ArchiveRequest is what POST /api/v1/change-skills/{id}/archive takes.
type ArchiveRequest struct {
	Note string `json:"note"`
}

// Options configure the module (application.yaml changes.*).
type Options struct {
	// DraftRetentionDays: drafts not updated for this long are deleted; default 30.
	DraftRetentionDays int
	// ProposeTimeout bounds one model call; default 2 minutes.
	ProposeTimeout time.Duration
}

// ChangeSource reads a change for extraction without auditing a view (changes.Module).
type ChangeSource interface {
	Snapshot(ctx context.Context, id int64) (changes.Snapshot, error)
}

// Models picks the model a draft is proposed with (llm.Service).
type Models interface {
	Default(ctx context.Context, purpose string) (llm.Client, llm.Model, error)
}

// Library is the skill directory a published revision is installed into (skills.Module).
type Library interface {
	// CheckPackage runs the shared skill checker on a rendered package.
	CheckPackage(name string, files map[string][]byte) []skills.Finding
	// InstallFromChange writes a published package into the user skill directory, replacing an
	// earlier revision of the same change skill; a skill of that name not from a change is refused.
	InstallFromChange(ctx context.Context, actor auth.User, name string, files map[string][]byte) error
}

// Module owns change skill revisions. Construct with New; register routes with Register.
type Module struct {
	pool    *pgxpool.Pool
	changes ChangeSource
	models  Models
	library Library
	opts    Options
	now     func() time.Time
}

// New returns the module with defaults for zero Options.
func New(pool *pgxpool.Pool, source ChangeSource, models Models, library Library, opts Options) *Module {
	if opts.DraftRetentionDays <= 0 {
		opts.DraftRetentionDays = 30
	}
	if opts.ProposeTimeout <= 0 {
		opts.ProposeTimeout = 2 * time.Minute
	}
	return &Module{pool: pool, changes: source, models: models, library: library, opts: opts, now: time.Now}
}

var (
	ErrChangeOpen    = errors.New("change is still open")
	ErrNoComponent   = errors.New("no catalog entry for the component")
	ErrNoModel       = llm.ErrNoModel
	ErrNotDraft      = errors.New("revision is not a draft")
	ErrSelfPublish   = errors.New("the author cannot publish their own draft")
	ErrDigestChanged = errors.New("the draft changed since it was reviewed")
	ErrNotEditor     = errors.New("only the author can edit a draft")
	ErrNotArchiver   = errors.New("only an admin or the draft's author can archive")
	ErrNameTaken     = errors.New("a skill of that name exists and is not from a change")
	ErrProposal      = errors.New("the model's proposal could not be read")
)

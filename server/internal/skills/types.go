// Package skills keeps the written methods ("skills") an assistant can load while it works on a
// problem. A skill is a directory with a SKILL.md, laid out as the Agent Skills specification
// (agentskills.io) has it: YAML front matter with name and description, a Markdown body, and
// optional scripts/, references/ and assets/ beside it. The directories are the only place skills
// live: one ships with the product and is read-only, the others belong to the site, and what the
// console creates, edits or uploads is written there. They are read again every few seconds.
//
// Loading is progressive: the system prompt lists name and description, load_skill answers the
// body, and the files beside it are read one at a time when the model asks.
//
// A skill can bring its own read-only tools, declared in tools.yaml and run by the Edge.
package skills

import (
	"time"

	"picus/internal/skilltool"
)

const (
	SourceBuiltin = "builtin" // the directory shipped with the product
	SourceUser    = "user"    // a directory of the site

	skillFile = "SKILL.md"

	LevelError   = "error"   // the skill is refused (upload, save) or skipped (directory load)
	LevelWarning = "warning" // shown, never blocks loading the skill
)

// Limits. Those of name, description and compatibility are the specification's.
const (
	maxName          = 64
	maxDescription   = 1024
	maxCompatibility = 500
	maxBodyRunes     = 60000 // SKILL.md after the front matter
	adviseBodyLines  = 500   // past this the body should move detail into references/

	maxZipBytes     = 5 << 20  // an uploaded archive
	maxPackageBytes = 20 << 20 // its files, unpacked
	maxPackageFiles = 200
	maxFileBytes    = 2 << 20  // one file of a package
	maxReadBytes    = 64 << 10 // one file as load_skill answers it
)

// Keys of Meta.Metadata that Picus reads. A skill written for another product simply has none.
const (
	metaTitle    = "title"       // the name people see; "title.<lang>" for zh-TW and en
	metaCategory = "category"    // groups skills in the console
	metaTools    = "picus-tools" // suggested platform tools, separated by spaces
	// "description.<lang>" is the description shown in that language.
)

// Meta is the front matter of SKILL.md with the fields of the specification.
type Meta struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  string            `yaml:"allowed-tools,omitempty"`
	// Extra holds fields this version does not know (other products add their own). They are
	// kept when the console rewrites the file.
	Extra map[string]any `yaml:",inline"`
}

// Package is one skill as its directory holds it.
type Package struct {
	Meta  Meta
	Body  string   // SKILL.md after the front matter, trimmed
	Files []string // every other file: slash-separated paths relative to the skill, sorted
	Tools []declaredTool
}

// Finding is one result of checking a skill against the rules (validate.go).
type Finding struct {
	Rule  string `json:"rule"`  // stable id, e.g. "name-format"
	Level string `json:"level"` // LevelError or LevelWarning
	File  string `json:"file"`  // path inside the skill, e.g. "SKILL.md"; "" for the package as a whole
	Field string `json:"field,omitempty"`
	Line  int    `json:"line,omitempty"` // 1-based line of File, when known
	// Message says what is wrong and how to fix it, in zh-CN, zh-TW and en.
	Message map[string]string `json:"message"`
}

// Skill is a skill as the API shows it. Lists leave Instructions and Findings out.
type Skill struct {
	Name        string `json:"name"`
	Title       string `json:"title"` // metadata title, or the name
	Description string `json:"description"`
	// DisplayTitle and DisplayDescription are Title and Description in the language asked for.
	DisplayTitle       string      `json:"display_title"`
	DisplayDescription string      `json:"display_description"`
	Category           string      `json:"category"`
	Tools              []string    `json:"tools"`
	SkillTools         []SkillTool `json:"skill_tools"`
	Source             string      `json:"source"`
	OverridesBuiltin   bool        `json:"overrides_builtin"` // a user skill with the name of a built-in one
	// ChangeRevision is the change skill revision a published change installed this skill from
	// ("来自变更"); 0 for every other skill.
	ChangeRevision int64      `json:"change_revision,omitempty"`
	Enabled        bool       `json:"enabled"`
	Uses           int64      `json:"uses"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	UpdatedAt      time.Time  `json:"updated_at"` // when SKILL.md was last written
	Files          []string   `json:"files"`
	Instructions   string     `json:"instructions,omitempty"`
	Findings       []Finding  `json:"findings,omitempty"`
}

// SkillTool is a tool declaration and its effective state as the API shows them.
type SkillTool struct {
	Name           string                  `json:"name"`
	Title          string                  `json:"title"`
	Description    string                  `json:"description"`
	Component      string                  `json:"component"`
	Kind           string                  `json:"kind"`
	Runtimes       []string                `json:"runtimes"`
	TimeoutSeconds int                     `json:"timeout_seconds"`
	MaxOutputKB    int                     `json:"max_output_kb"`
	Params         []SkillToolParam        `json:"params"`
	Content        string                  `json:"content"`
	ScriptFile     string                  `json:"script_file"`
	Hash           string                  `json:"hash"`
	Enabled        bool                    `json:"enabled"`
	Stale          bool                    `json:"stale"`
	Checks         []skilltool.LintFinding `json:"checks"`
	Blocked        bool                    `json:"blocked"`
	UpdatedBy      string                  `json:"updated_by"`
	UpdatedAt      *time.Time              `json:"updated_at"`
	Runs           int                     `json:"runs"`
	LastRunAt      *time.Time              `json:"last_run_at"`
}

// SkillToolParam is the parameter declaration as the API shows it.
type SkillToolParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Description string   `json:"description"`
	Pattern     string   `json:"pattern"`
	Min         int      `json:"min"`
	Max         int      `json:"max"`
	Values      []string `json:"values"`
	Default     string   `json:"default"`
}

// Input is what the console's editor sends: the fields it shows of one SKILL.md.
type Input struct {
	Name         string   `json:"name"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Category     string   `json:"category"`
	Tools        []string `json:"tools"`
	Instructions string   `json:"instructions"`
}

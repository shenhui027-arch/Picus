// Package skilltool is the read-only tools a skill can bring with it: what a declaration looks
// like, and the rules it has to pass. Both the server and picus-edge import it, as they do
// actioncatalog: the server checks a declaration when a skill is loaded, and the Edge checks it
// again on its own before running anything.
//
// A tool is never a command line. It is a program with an argument list (or a script, or an
// operation the Edge implements itself) whose only variable parts are parameters of a declared
// type; nothing goes through a shell.
package skilltool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// File is the declaration file of a skill, beside SKILL.md.
const File = "tools.yaml"

// ManifestVersion is the only tools.yaml version this build reads.
const ManifestVersion = 1

// Kinds of tool, by what runs.
const (
	KindCommand    = "command" // a program and its arguments
	KindScript     = "script"  // a file under scripts/, fed to an interpreter
	KindBuiltin    = "builtin" // an operation the Edge implements itself
	KindOp         = "op"
	KindDiagnostic = "diagnostic"
)

// Parameter types.
const (
	TypeString = "string" // must match Param.Pattern
	TypeInt    = "int"    // a decimal integer between Min and Max
	TypeEnum   = "enum"   // one of Param.Values
	TypeBool   = "bool"
	TypeText   = "text"
)

// Runtime forms a tool applies to.
const (
	RuntimeProcess   = "process"
	RuntimeContainer = "container"
	RuntimePod       = "pod"
)

// Limits and defaults of a declaration.
const (
	MaxTools           = 20
	MaxParams          = 8
	MaxArgs            = 40
	MaxDescription     = 600
	DefaultTimeout     = 10 // seconds
	MaxTimeout         = 45 // below the 60 seconds an agent gives one tool call
	DefaultOutputKB    = 64
	MaxOutputKB        = 256
	DefaultRows        = 200
	MaxRows            = 1000
	MaxScriptBytes     = 64 << 10
	MaxPatternLength   = 200
	MaxEnumValues      = 30
	AddressPlaceholder = "address" // {{address}}: filled by the Edge, never by the model
)

// Components a tool may name. Each has a read-only policy and a kind of connection.
const (
	ComponentKafka     = "kafka"
	ComponentZooKeeper = "zookeeper"
	ComponentRedis     = "redis"
	ComponentMySQL     = "mysql"
	ComponentPostgres  = "postgres"
)

// Interpreters a script may ask for.
var Interpreters = []string{"sh"}

// Manifest is tools.yaml.
type Manifest struct {
	Version int    `yaml:"version" json:"version"`
	Tools   []Tool `yaml:"tools" json:"tools"`
}

// Tool is one declared tool. Exactly one of Command, Script, Builtin, Op and Diagnostic is set.
type Tool struct {
	Name string `yaml:"name" json:"name"` // ^[a-z][a-z0-9_]{1,39}$, unique in the skill
	// Title is what people see; TitleZhTW and TitleEn are its translations. Empty shows Name.
	Title       string `yaml:"title,omitempty" json:"title,omitempty"`
	TitleZhTW   string `yaml:"title.zh-TW,omitempty" json:"title.zh-TW,omitempty"`
	TitleEn     string `yaml:"title.en,omitempty" json:"title.en,omitempty"`
	Description string `yaml:"description" json:"description"` // for the model: what it returns and when to use it
	Component   string `yaml:"component" json:"component"`
	// Runtimes are the forms it applies to; empty means all three.
	Runtimes       []string `yaml:"runtimes,omitempty" json:"runtimes,omitempty"`
	TimeoutSeconds int      `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"` // 0: DefaultTimeout
	MaxOutputKB    int      `yaml:"max_output_kb,omitempty" json:"max_output_kb,omitempty"`     // 0: DefaultOutputKB
	MaxRows        int      `yaml:"max_rows,omitempty" json:"max_rows,omitempty"`               // 0: DefaultRows
	Params         []Param  `yaml:"params,omitempty" json:"params,omitempty"`
	// NormalPattern, when the whole trimmed output matches it, means the call found nothing worth
	// reading: the model is given one sentence instead of the output.
	NormalPattern string      `yaml:"normal_pattern,omitempty" json:"normal_pattern,omitempty"`
	Command       *Command    `yaml:"command,omitempty" json:"command,omitempty"`
	Script        *Script     `yaml:"script,omitempty" json:"script,omitempty"`
	Builtin       *Builtin    `yaml:"builtin,omitempty" json:"builtin,omitempty"`
	Op            *Operation  `yaml:"-" json:"op,omitempty"`
	Diagnostic    *Diagnostic `yaml:"-" json:"diagnostic,omitempty"`
}

// Param is one argument the model gives.
type Param struct {
	Name        string   `yaml:"name" json:"name"` // ^[a-z][a-z0-9_]{0,31}$; "address" is reserved
	Type        string   `yaml:"type" json:"type"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Required    bool     `yaml:"required,omitempty" json:"required,omitempty"`
	Pattern     string   `yaml:"pattern,omitempty" json:"pattern,omitempty"` // TypeString: required, anchored at both ends
	Min         int      `yaml:"min,omitempty" json:"min,omitempty"`         // TypeInt
	Max         int      `yaml:"max,omitempty" json:"max,omitempty"`         // TypeInt: required, Max >= Min
	Values      []string `yaml:"values,omitempty" json:"values,omitempty"`   // TypeEnum
	// Default is used when the model leaves an optional parameter out. Without one, the argument
	// (and, for an option that takes a value, the option before it) is left out as a pair: see Command.Args.
	Default string `yaml:"default,omitempty" json:"default,omitempty"`
}

// Command is a program and its arguments, run without a shell.
type Command struct {
	// Programs are file names (no slash), interpreted natively on the host, or probed in order in a container.
	Programs []string `yaml:"programs" json:"programs"`
	// Args are literals or "{{param}}" placeholders. A placeholder takes a whole element. When an
	// optional parameter without a default was not given, its element is dropped, together with
	// the element before it when that one is an option (starts with "-" and is not "--").
	Args []string `yaml:"args" json:"args"`
}

// Script is a file of the skill fed to an interpreter on its standard input.
type Script struct {
	File        string   `yaml:"file" json:"file"` // scripts/<name>, a regular UTF-8 file of the skill
	Interpreter string   `yaml:"interpreter" json:"interpreter"`
	Args        []string `yaml:"args,omitempty" json:"args,omitempty"` // as Command.Args
}

// Builtin is an operation the Edge implements itself.
type Builtin struct {
	Name string            `yaml:"name" json:"name"` // e.g. "zookeeper.four_letter"
	Args map[string]string `yaml:"args,omitempty" json:"args,omitempty"`
}

// Kind says which kind the tool is, "" for a declaration that is none or several.
func (t Tool) Kind() string {
	set := 0
	kind := ""
	if t.Command != nil {
		set, kind = set+1, KindCommand
	}
	if t.Script != nil {
		set, kind = set+1, KindScript
	}
	if t.Builtin != nil {
		set, kind = set+1, KindBuiltin
	}
	if t.Op != nil {
		set, kind = set+1, KindOp
	}
	if t.Diagnostic != nil {
		set, kind = set+1, KindDiagnostic
	}
	if set != 1 {
		return ""
	}
	return kind
}

// Hash identifies what would run: the declaration and, for a script tool, the script's bytes.
// Enabling a tool is bound to it, so a changed declaration or script has to be enabled again.
func (t Tool) Hash(script []byte) string {
	// Struct fields marshal in declaration order and map keys sorted, so the encoding is stable.
	spec, _ := json.Marshal(t)
	h := sha256.New()
	h.Write(spec)
	h.Write([]byte{0})
	h.Write(script)
	return hex.EncodeToString(h.Sum(nil))
}

// Problem is one thing wrong with a declaration. Tool is "" for the manifest as a whole.
type Problem struct {
	Tool   string
	Field  string // e.g. "params.group.pattern", "command.args[3]"
	Reason string // short, in English, never quoting more than a name
}

// Check validates the structure of a manifest: names, types, ranges, placeholders. It does not
// judge whether a tool is read-only: that is the policy's job (policy.go).
func Check(m Manifest) []Problem {
	var problems []Problem
	add := func(tool, field, reason string) {
		problems = append(problems, Problem{Tool: tool, Field: field, Reason: reason})
	}
	if m.Version != ManifestVersion {
		add("", "version", fmt.Sprintf("must be %d", ManifestVersion))
	}
	if len(m.Tools) == 0 || len(m.Tools) > MaxTools {
		add("", "tools", fmt.Sprintf("must contain 1 to %d tools", MaxTools))
	}

	componentPattern := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	toolNamePattern := regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	paramNamePattern := regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	enumPattern := regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	programPattern := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	scriptPattern := regexp.MustCompile(`^scripts/[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	builtinPattern := regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	placeholderPattern := regexp.MustCompile(`^\{\{([a-z][a-z0-9_]*)\}\}`)

	names := make(map[string]bool)
	for i, t := range m.Tools {
		tool := t.Name
		if !toolNamePattern.MatchString(tool) {
			tool = fmt.Sprintf("#%d", i)
			add(tool, "name", "invalid tool name")
		} else if names[tool] {
			add(tool, "name", "duplicate tool name")
		} else {
			names[tool] = true
		}
		if strings.TrimSpace(t.Description) == "" {
			add(tool, "description", "must not be blank")
		}
		if utf8.RuneCountInString(t.Description) > MaxDescription {
			add(tool, "description", fmt.Sprintf("must be at most %d characters", MaxDescription))
		}
		// Scripts may use their own component names or leave the component empty.
		if !slices.Contains(Components, t.Component) &&
			(t.Kind() != KindScript || t.Component != "" && !componentPattern.MatchString(t.Component)) {
			add(tool, "component", "unknown component")
		}
		runtimes := make(map[string]bool)
		for j, runtime := range t.Runtimes {
			field := fmt.Sprintf("runtimes[%d]", j)
			switch runtime {
			case RuntimeProcess, RuntimeContainer, RuntimePod:
			default:
				add(tool, field, "unknown runtime")
			}
			if runtimes[runtime] {
				add(tool, field, "duplicate runtime")
			}
			runtimes[runtime] = true
		}
		if t.TimeoutSeconds < 0 || t.TimeoutSeconds > MaxTimeout {
			add(tool, "timeout_seconds", fmt.Sprintf("must be between 0 and %d", MaxTimeout))
		}
		if t.MaxOutputKB < 0 || t.MaxOutputKB > MaxOutputKB {
			add(tool, "max_output_kb", fmt.Sprintf("must be between 0 and %d", MaxOutputKB))
		}
		if t.MaxRows < 0 || t.MaxRows > MaxRows {
			add(tool, "max_rows", fmt.Sprintf("must be 0 (default) or between 1 and %d", MaxRows))
		}
		if t.Kind() == "" {
			add(tool, "kind", "set exactly one of command, script, builtin, op and diagnostic")
		}
		if len(t.NormalPattern) > MaxPatternLength {
			add(tool, "normal_pattern", fmt.Sprintf("must be at most %d bytes", MaxPatternLength))
		} else if t.NormalPattern != "" {
			if _, err := regexp.Compile(t.NormalPattern); err != nil {
				add(tool, "normal_pattern", "invalid regular expression")
			}
		}

		if len(t.Params) > MaxParams {
			add(tool, "params", fmt.Sprintf("must contain at most %d parameters", MaxParams))
		}
		params := make(map[string]Param)
		for j, p := range t.Params {
			field := "params." + p.Name
			if !paramNamePattern.MatchString(p.Name) {
				field = fmt.Sprintf("params.#%d", j)
				add(tool, field+".name", "invalid parameter name")
			} else if p.Name == AddressPlaceholder {
				add(tool, field+".name", "reserved parameter name")
			} else if _, declared := params[p.Name]; declared {
				add(tool, field+".name", "duplicate parameter name")
			} else {
				params[p.Name] = p
			}

			switch p.Type {
			case TypeString:
				switch {
				case len(p.Pattern) > MaxPatternLength:
					add(tool, field+".pattern", fmt.Sprintf("must be at most %d bytes", MaxPatternLength))
				case !strings.HasPrefix(p.Pattern, "^") || !strings.HasSuffix(p.Pattern, "$"):
					add(tool, field+".pattern", "must begin with ^ and end with $")
				default:
					if _, err := regexp.Compile(p.Pattern); err != nil {
						add(tool, field+".pattern", "invalid regular expression")
					}
				}
			case TypeInt:
				if p.Max < p.Min || p.Max == 0 && p.Min == 0 {
					add(tool, field+".max", "set a range with max at least min")
				}
			case TypeEnum:
				if len(p.Values) == 0 || len(p.Values) > MaxEnumValues {
					add(tool, field+".values", fmt.Sprintf("must contain 1 to %d values", MaxEnumValues))
				}
				values := make(map[string]bool)
				for k, value := range p.Values {
					valueField := fmt.Sprintf("%s.values[%d]", field, k)
					if !enumPattern.MatchString(value) {
						add(tool, valueField, "invalid enum value")
					}
					if values[value] {
						add(tool, valueField, "duplicate enum value")
					}
					values[value] = true
				}
			case TypeBool:
			case TypeText:
				if t.Kind() != KindDiagnostic {
					add(tool, field+".type", "text is only allowed on diagnostic tools")
				}
			default:
				add(tool, field+".type", "unknown parameter type")
			}

			if p.Type != TypeString && p.Pattern != "" {
				add(tool, field+".pattern", "only allowed on string parameters")
			}
			if p.Type != TypeInt {
				if p.Min != 0 {
					add(tool, field+".min", "only allowed on int parameters")
				}
				if p.Max != 0 {
					add(tool, field+".max", "only allowed on int parameters")
				}
			}
			if p.Type != TypeEnum && p.Values != nil {
				add(tool, field+".values", "only allowed on enum parameters")
			}
			if p.Default != "" {
				if p.Required {
					add(tool, field+".default", "not allowed on required parameters")
				}
				if _, reason := checkArgValue(p, p.Default); reason != "" {
					add(tool, field+".default", reason)
				}
			}
		}

		used := make(map[string]bool)
		checkArg := func(field, value string, builtin bool) {
			if value == "" || len(value) > 2000 {
				add(tool, field, "must contain 1 to 2000 bytes")
			}
			if strings.ContainsFunc(value, unicode.IsControl) {
				add(tool, field, "must not contain control characters")
			}
			for rest := value; ; {
				start := strings.Index(rest, "{{")
				if start < 0 {
					break
				}
				rest = rest[start:]
				match := placeholderPattern.FindStringSubmatch(rest)
				if match == nil {
					add(tool, field, "malformed placeholder")
					rest = rest[2:]
					continue
				}

				rest = rest[len(match[0]):]
				name := match[1]
				whole := match[0] == value
				if whole && name == AddressPlaceholder {
					continue
				}
				p, declared := params[name]
				if !declared {
					add(tool, field, "undeclared placeholder")
					continue
				}
				used[name] = true
				if !whole && p.Type != TypeInt && p.Type != TypeEnum {
					add(tool, field, "embedded placeholders must be int or enum parameters")
				}
				if !p.Required && p.Default == "" {
					switch {
					case builtin:
						add(tool, field, "builtin placeholders must be required or have a default")
					case !whole:
						add(tool, field, "embedded placeholders must be required or have a default")
					}
				}
			}
		}
		checkArgs := func(field string, args []string) {
			if len(args) > MaxArgs {
				add(tool, field, fmt.Sprintf("must contain at most %d arguments", MaxArgs))
			}
			for j, arg := range args {
				checkArg(fmt.Sprintf("%s[%d]", field, j), arg, false)
			}
		}

		if command := t.Command; command != nil {
			if len(command.Programs) == 0 || len(command.Programs) > 5 {
				add(tool, "command.programs", "must contain 1 to 5 program names")
			}
			for j, program := range command.Programs {
				if !programPattern.MatchString(program) {
					add(tool, fmt.Sprintf("command.programs[%d]", j), "invalid program name")
				}
			}
			checkArgs("command.args", command.Args)
		}
		if script := t.Script; script != nil {
			if !scriptPattern.MatchString(script.File) {
				add(tool, "script.file", "must name a file directly under scripts/")
			}
			if !slices.Contains(Interpreters, script.Interpreter) {
				add(tool, "script.interpreter", "interpreter is not supported yet")
			}
			checkArgs("script.args", script.Args)
		}
		if builtin := t.Builtin; builtin != nil {
			if !builtinPattern.MatchString(builtin.Name) {
				add(tool, "builtin.name", "invalid built-in operation name")
			}
			if len(builtin.Args) > MaxParams {
				add(tool, "builtin.args", fmt.Sprintf("must contain at most %d arguments", MaxParams))
			}
			for j, key := range slices.Sorted(maps.Keys(builtin.Args)) {
				field := "builtin.args." + key
				if !paramNamePattern.MatchString(key) {
					field = fmt.Sprintf("builtin.args[#%d]", j)
					add(tool, field, "invalid argument name")
				}
				checkArg(field, builtin.Args[key], true)
			}
		}
		if t.Kind() == KindDiagnostic {
			if v := checkDiagnostic(t); v != nil {
				add(tool, v.Field, v.Reason)
			}
			if !fixedDiagnosticParams(t) {
				add(tool, "params", "diagnostic parameters must match the protocol")
			}
			continue
		}
		if t.Kind() == KindOp {
			if v := checkOperationStructure(t); v != nil {
				add(tool, v.Field, v.Reason)
			}
			for i, variant := range t.Op.Variants {
				_, _ = mapRequest(variant.Request, func(field, value string) (string, error) {
					requestField := field
					field = fmt.Sprintf("op.variants[%d].%s", i, field)
					for rest := value; ; {
						start := strings.Index(rest, "{{")
						if start < 0 {
							break
						}
						match := placeholderPattern.FindStringSubmatch(rest[start:])
						if match == nil || !strings.HasPrefix(rest[start:], match[0]) {
							add(tool, field, "malformed placeholder")
							break
						}
						p, declared := params[match[1]]
						if !declared {
							add(tool, field, "undeclared placeholder")
						} else {
							used[p.Name] = true
							if value != match[0] && p.Type != TypeInt && p.Type != TypeEnum &&
								!(p.Type == TypeString && p.Pattern == httpIdentifier && httpPathSegment(requestField, value, match[0])) {
								add(tool, field, "embedded placeholders must be int or enum parameters")
							}
						}
						rest = rest[start+len(match[0]):]
					}
					return value, nil
				})
			}
		}
		for _, p := range t.Params {
			if _, declared := params[p.Name]; declared && !used[p.Name] {
				add(tool, "params."+p.Name, "parameter is not used in the arguments")
				used[p.Name] = true
			}
		}
	}
	return problems
}

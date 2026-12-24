// Package actioncatalog is the fixed list of actions Picus can run on a managed host. Both the
// server and picus-edge import it: the server shows and freezes the exact steps a person approves,
// and the Edge validates the request again on its own before doing anything.
//
// There is no way to run an arbitrary command. An action is a fixed list of steps whose only
// variable parts are parameters checked against strict rules. A step is either a program run
// directly from an argv list, never through a shell, or an operation the Edge implements itself.
//
// What an action may touch on a given machine (which units, which directories) is not decided
// here but by the machine's owner on the Edge: see Scope.
package actioncatalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Parameter kinds.
const (
	KindUnit      = "unit"      // a systemd service unit name
	KindPath      = "path"      // an absolute directory; the Edge's Scope decides whether it may be touched
	KindInt       = "int"       // a decimal integer between Min and Max
	KindContainer = "container" // a Docker container name or ID; the Edge's Scope decides whether it may be restarted
)

// Risk levels.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Builtin operations, implemented by the Edge itself rather than by an external program.
const (
	BuiltinCleanup    = "files.cleanup"
	BuiltinWaitActive = "service.wait_active"
	BuiltinProcesses  = "diag.processes"
)

// actionTimeout bounds one run of any action on the Edge.
const actionTimeout = 45 * time.Second

// waitActiveSeconds is how long service.restart waits for the unit to settle after the restart.
const waitActiveSeconds = "30"

// ErrUnknownAction means no action has the requested id.
var ErrUnknownAction = errors.New("unknown action")

// ParamError says which parameter is wrong. Reason is for logs; it never quotes the value.
type ParamError struct {
	Param  string
	Reason string
}

func (e *ParamError) Error() string { return fmt.Sprintf("parameter %q: %s", e.Param, e.Reason) }

// Step is one thing an action does on the host: a program run without a shell, or an operation the Edge implements itself.
type Step struct {
	Exec    []string          `json:"exec,omitempty"`
	Builtin string            `json:"builtin,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
}

type Param struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Min      int    `json:"min,omitempty"` // for KindInt
	Max      int    `json:"max,omitempty"` // for KindInt
	// Runtime: the value is not written in a skill plan but bound by a change run when the step
	// becomes ready (a precheck or backup receipt of that host: config baseline digest, backup id,
	// artifact digest). Steps accepts it missing, so a plan validates without it; ChangeSteps, which
	// the run and the Edge use, requires it. See change.go.
	Runtime bool `json:"runtime,omitempty"`
}

type Action struct {
	ID      string        `json:"id"`
	Risk    string        `json:"risk"`
	Params  []Param       `json:"params"`
	Timeout time.Duration `json:"-"`
	// Classes are the approval classes of what the action does (Class* in change.go). A step whose
	// action has any class is always approved host by host and step by step, also in a run that has
	// earned group approval.
	Classes []string `json:"-"`
	// ChangeOnly: only a change run may file and run it (method change.run, with an operation id
	// and expectations). It is not in List, cannot be proposed through package actions, and the
	// Edge's action.run refuses it.
	ChangeOnly bool `json:"-"`
	// changeShared opts a standalone action into the approved change-run path.
	changeShared bool

	// build turns validated parameter values (by name, unit names already completed) into steps.
	build func(values map[string]string) []Step
}

// MarshalJSON gives the timeout in whole seconds.
func (a Action) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID             string  `json:"id"`
		Risk           string  `json:"risk"`
		TimeoutSeconds int     `json:"timeout_seconds"`
		Params         []Param `json:"params"`
	}{a.ID, a.Risk, int(a.Timeout / time.Second), a.Params})
}

var catalog = []Action{
	{
		ID: "service.restart", Risk: RiskMedium, Timeout: actionTimeout, Classes: []string{ClassRestart}, changeShared: true,
		Params: []Param{{Name: "unit", Kind: KindUnit, Required: true}},
		build: func(v map[string]string) []Step {
			return []Step{
				{Exec: []string{"systemctl", "restart", "--", v["unit"]}},
				{Builtin: BuiltinWaitActive, Args: map[string]string{"unit": v["unit"], "timeout_seconds": waitActiveSeconds}},
			}
		},
	},
	{
		ID: "files.cleanup", Risk: RiskMedium, Timeout: actionTimeout,
		Params: []Param{
			{Name: "dir", Kind: KindPath, Required: true},
			{Name: "older_than_days", Kind: KindInt, Required: true, Min: 1, Max: 3650},
		},
		build: func(v map[string]string) []Step {
			// The last four are how the Edge always behaves; they are spelled out so the approver
			// and the audit trail say exactly what will happen.
			return []Step{{Builtin: BuiltinCleanup, Args: map[string]string{
				"dir": v["dir"], "older_than_days": v["older_than_days"],
				"recursive": "true", "follow_links": "false", "cross_filesystems": "false", "removes": "files",
			}}}
		},
	},
	{
		ID: "docker.restart", Risk: RiskMedium, Timeout: actionTimeout, Classes: []string{ClassRestart},
		Params: []Param{{Name: "container", Kind: KindContainer, Required: true}},
		build: func(v map[string]string) []Step {
			return []Step{
				{Exec: []string{"docker", "restart", "--", v["container"]}},
			}
		},
	},
	{
		ID: "diag.collect", Risk: RiskLow, Timeout: actionTimeout,
		Params: []Param{},
		build: func(map[string]string) []Step {
			return []Step{
				{Exec: []string{"uname", "-a"}},
				{Exec: []string{"uptime"}},
				{Exec: []string{"df", "-h"}},
				{Exec: []string{"free", "-m"}},
				// Process names only: command lines can carry passwords.
				{Builtin: BuiltinProcesses},
			}
		},
	},
}

// List returns every action that can be proposed on its own (not ChangeOnly), in catalog order:
// what the approvals page, the AI and workflows know.
func List() []Action {
	out := make([]Action, 0, len(catalog))
	for _, a := range catalog {
		if a.ChangeOnly {
			continue
		}
		a.Params = append([]Param{}, a.Params...)
		out = append(out, a)
	}
	return out
}

// ListAll returns every action including the ChangeOnly ones, in catalog order: what a change
// skill may map its steps to.
func ListAll() []Action {
	out := make([]Action, len(catalog))
	for i, a := range catalog {
		out[i] = a
		out[i].Params = append([]Param{}, a.Params...)
		out[i].Classes = append([]string{}, a.Classes...)
	}
	return out
}

// Lookup returns the action with the id.
func Lookup(id string) (Action, bool) {
	for _, a := range catalog {
		if a.ID == id {
			a.Params = append([]Param{}, a.Params...)
			a.Classes = append([]string{}, a.Classes...)
			return a, true
		}
	}
	return Action{}, false
}

// Steps validates params against the action and returns exactly what will be done on the host.
// Unknown action -> ErrUnknownAction; bad param -> *ParamError{Param: name}.
func Steps(id string, params map[string]string) ([]Step, error) {
	action, ok := Lookup(id)
	if !ok {
		return nil, ErrUnknownAction
	}
	for name := range params {
		if !hasParam(action, name) {
			return nil, &ParamError{Param: name, Reason: "not a parameter of this action"}
		}
	}
	values := map[string]string{}
	for _, p := range action.Params {
		raw, given := params[p.Name]
		if !given || raw == "" {
			if p.Required {
				return nil, &ParamError{Param: p.Name, Reason: "required"}
			}
			continue
		}
		value, reason := check(p, raw)
		if reason != "" {
			return nil, &ParamError{Param: p.Name, Reason: reason}
		}
		values[p.Name] = value
	}
	return action.build(values), nil
}

func hasParam(a Action, name string) bool {
	for _, p := range a.Params {
		if p.Name == name {
			return true
		}
	}
	return false
}

// check validates one value and returns it in the form the steps use, or why it is refused.
func check(p Param, raw string) (string, string) {
	switch p.Kind {
	case KindUnit:
		unit, ok := NormalizeUnit(raw)
		if !ok {
			return "", "not a restartable service unit name"
		}
		return unit, ""
	case KindPath:
		if reason := checkDir(raw); reason != "" {
			return "", reason
		}
		return raw, ""
	case KindInt:
		n, err := strconv.Atoi(raw)
		// Only the canonical spelling: no sign, no leading zeros, no spaces.
		if err != nil || strconv.Itoa(n) != raw {
			return "", "not a whole number"
		}
		if n < p.Min || n > p.Max {
			return "", fmt.Sprintf("must be between %d and %d", p.Min, p.Max)
		}
		return raw, ""
	case KindContainer:
		container, ok := NormalizeContainer(raw)
		if !ok {
			return "", "not a restartable container name"
		}
		return container, ""
	case KindPackage, KindVersion, KindDigest, KindRelFile, KindFields, KindBackupID, KindConfigFormat:
		return checkChangeKind(p, raw)
	}
	return "", "unknown parameter kind"
}

// unitPattern starts with a letter or digit, so a unit can never read as an option.
var unitPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.:-]{0,127}$`)

// containerPattern starts with a letter or digit, so a container name can never read as a CLI flag.
var containerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// DeniedContainer reports whether no owner's allowlist can make this container restartable:
// restarting Picus's own containers could sever the control plane mid-action.
func DeniedContainer(name string) bool {
	lower := strings.ToLower(name)
	return lower == "picus" || strings.HasPrefix(lower, "picus-") || strings.HasPrefix(lower, "picus_")
}

// NormalizeContainer validates a Docker container name or ID for restart; DeniedContainer names are refused.
func NormalizeContainer(raw string) (string, bool) {
	if !containerPattern.MatchString(raw) || DeniedContainer(raw) {
		return "", false
	}
	return raw, true
}

const serviceSuffix = ".service"

// otherUnitTypes are the suffixes of units that are not services.
var otherUnitTypes = []string{".socket", ".target", ".timer", ".mount", ".automount", ".swap", ".path", ".slice", ".scope", ".device"}

// NormalizeUnit is ServiceUnit for a unit that is to be restarted: DeniedUnit names are refused too.
func NormalizeUnit(raw string) (string, bool) {
	unit, ok := ServiceUnit(raw)
	if !ok || DeniedUnit(unit) {
		return "", false
	}
	return unit, true
}

// ServiceUnit validates a systemd service unit name and completes ".service"; false for anything
// else. Reading a unit's state (an inspection) needs no more than this.
func ServiceUnit(raw string) (string, bool) {
	if !unitPattern.MatchString(raw) {
		return "", false
	}
	for _, suffix := range otherUnitTypes {
		if strings.HasSuffix(raw, suffix) {
			return "", false
		}
	}
	if !strings.HasSuffix(raw, serviceSuffix) {
		raw += serviceSuffix
	}
	if raw == serviceSuffix {
		return "", false
	}
	return raw, true
}

// deniedPrefixes and deniedNames are units no owner's list can make restartable: restarting them
// powers the machine off, cuts its consoles or its bus, or takes the Edge itself down mid-action.
var (
	deniedPrefixes = []string{"systemd-", "dbus", "getty@", "picus-edge"}
	deniedNames    = []string{"emergency.service", "rescue.service"}
)

// DeniedUnit: never restartable whatever the machine's owner lists: "systemd-*", "dbus*", "getty@*", "picus-edge*", "emergency.service", "rescue.service".
func DeniedUnit(unit string) bool {
	unit = strings.ToLower(unit)
	for _, p := range deniedPrefixes {
		if strings.HasPrefix(unit, p) {
			return true
		}
	}
	for _, n := range deniedNames {
		if unit == n || unit+serviceSuffix == n {
			return true
		}
	}
	return false
}

const maxPathBytes = 1024

// checkDir accepts an absolute, clean directory other than "/". Which directories may actually be
// cleaned is the Edge's Scope.
func checkDir(raw string) string {
	if len(raw) > maxPathBytes {
		return "path too long"
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "path contains control characters"
		}
	}
	if !strings.HasPrefix(raw, "/") || path.Clean(raw) != raw {
		return "must be a clean absolute path"
	}
	if raw == "/" {
		return "must not be the root directory"
	}
	return ""
}

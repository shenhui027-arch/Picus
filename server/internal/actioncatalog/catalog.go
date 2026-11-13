// Package actioncatalog is the fixed list of actions Picus can run on a managed host. Both the
// server and picus-edge import it: the server shows and freezes the exact commands a person
// approves, and the Edge validates the request again on its own before running anything.
//
// There is no way to run an arbitrary command. An action is a fixed program list whose only
// variable parts are parameters checked against strict rules, and every command is an argv list
// that is executed directly, never through a shell.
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
	KindUnit = "unit" // a systemd service unit name
	KindPath = "path" // a directory under one of the cleanable roots
	KindInt  = "int"  // a decimal integer between Min and Max
)

// Risk levels.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// actionTimeout bounds one run of any action on the Edge.
const actionTimeout = 45 * time.Second

// ErrUnknownAction means no action has the requested id.
var ErrUnknownAction = errors.New("unknown action")

// ParamError says which parameter is wrong. Reason is for logs and the Edge's error text; it never
// quotes the value.
type ParamError struct {
	Param  string
	Reason string
}

func (e *ParamError) Error() string { return fmt.Sprintf("parameter %q: %s", e.Param, e.Reason) }

type Param struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Min      int    `json:"min,omitempty"` // for KindInt
	Max      int    `json:"max,omitempty"` // for KindInt
}

type Action struct {
	ID      string        `json:"id"`
	Risk    string        `json:"risk"`
	Params  []Param       `json:"params"`
	Timeout time.Duration `json:"-"`

	// build turns validated parameter values (by name, unit names already completed) into argv lists.
	build func(values map[string]string) [][]string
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
		ID: "service.restart", Risk: RiskMedium, Timeout: actionTimeout,
		Params: []Param{{Name: "unit", Kind: KindUnit, Required: true}},
		build: func(v map[string]string) [][]string {
			return [][]string{
				{"systemctl", "restart", "--", v["unit"]},
				{"systemctl", "is-active", "--", v["unit"]},
			}
		},
	},
	{
		ID: "files.cleanup", Risk: RiskMedium, Timeout: actionTimeout,
		Params: []Param{
			{Name: "dir", Kind: KindPath, Required: true},
			{Name: "older_than_days", Kind: KindInt, Required: true, Min: 1, Max: 3650},
		},
		build: func(v map[string]string) [][]string {
			return [][]string{{"find", v["dir"], "-xdev", "-type", "f", "-mtime", "+" + v["older_than_days"], "-print", "-delete"}}
		},
	},
	{
		ID: "diag.collect", Risk: RiskLow, Timeout: actionTimeout,
		Params: []Param{},
		build: func(map[string]string) [][]string {
			return [][]string{{"uname", "-a"}, {"uptime"}, {"df", "-h"}, {"free", "-m"}, {"ps", "aux"}}
		},
	},
}

// List returns every action, in catalog order.
func List() []Action {
	out := make([]Action, len(catalog))
	for i, a := range catalog {
		out[i] = a
		out[i].Params = append([]Param{}, a.Params...)
	}
	return out
}

// Lookup returns the action with the id.
func Lookup(id string) (Action, bool) {
	for _, a := range catalog {
		if a.ID == id {
			a.Params = append([]Param{}, a.Params...)
			return a, true
		}
	}
	return Action{}, false
}

// Commands validates params against the action and returns the exact argv list that will run
// (no shell, ever). Unknown action -> ErrUnknownAction; bad param -> *ParamError{Param: name}.
func Commands(id string, params map[string]string) ([][]string, error) {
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

// check validates one value and returns it in the form the command uses, or why it is refused.
func check(p Param, raw string) (string, string) {
	switch p.Kind {
	case KindUnit:
		return checkUnit(raw)
	case KindPath:
		return checkDir(raw)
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
	}
	return "", "unknown parameter kind"
}

// unitPattern starts with a letter or digit, so a unit can never read as an option.
var unitPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.:-]{0,127}$`)

const serviceSuffix = ".service"

// checkUnit accepts a service unit name, adding ".service" when it is missing.
func checkUnit(raw string) (string, string) {
	if !unitPattern.MatchString(raw) {
		return "", "not a valid unit name"
	}
	if !strings.HasSuffix(raw, serviceSuffix) {
		raw += serviceSuffix
	}
	return raw, ""
}

// cleanupRoots are the directories files may be cleaned under. Only /tmp may be cleaned as a whole.
var cleanupRoots = []string{"/tmp", "/var/tmp", "/var/log", "/var/cache"}

const maxPathBytes = 1024

// checkDir accepts an absolute, clean directory below one of cleanupRoots, or /tmp itself.
func checkDir(raw string) (string, string) {
	if len(raw) > maxPathBytes {
		return "", "path too long"
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", "path contains control characters"
		}
	}
	if !strings.HasPrefix(raw, "/") || path.Clean(raw) != raw || strings.Contains(raw, "..") {
		return "", "must be a clean absolute path"
	}
	if raw == "/tmp" {
		return raw, ""
	}
	for _, root := range cleanupRoots {
		if strings.HasPrefix(raw, root+"/") {
			return raw, ""
		}
	}
	return "", "must be below /tmp, /var/tmp, /var/log or /var/cache"
}

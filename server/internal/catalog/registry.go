package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// DefaultDir is where the platform container finds the site catalog directory (catalog.d).
const DefaultDir = "/etc/picus/catalog.d"

// Domain is one catalog: its built-in files plus the site additions under <site root>/<Dir>.
type Domain struct {
	Name string // shown by "picus catalog check", e.g. "拓扑组件"
	Dir  string // sub-directory of the site root, e.g. "components"
	// Build loads the built-in catalog and the site files under root/Dir (with LoadSite), merges
	// and validates them, and returns the function that makes the result active. It must not change
	// any state itself, so a failed check leaves the running catalogs untouched.
	// Build may return an activate function with a Warning or Errors containing only warnings.
	// Any other error prevents activation.
	Build func(root string) (activate func(), err error)

	Key       func(entry map[string]yaml.Node) (string, error)
	Builtin   func() ([]Doc, error)
	Effective func(root string) ([]Doc, error)
	Apply     ApplyMode
	WriteRole string // Empty defaults to operator for catalog edits.
	Fields    []FieldRule
	Publish   func(ctx context.Context) error // Restores the previous external value on failure.
	Try       func(root string, input json.RawMessage) (any, error)
}

// FieldRule describes how one field of an existing entry can be overridden.
type FieldRule struct {
	Path  string `json:"path"`  // Dotted field path; * matches one segment.
	Merge string `json:"merge"` // replace, append, patch, or fixed.
	Note  string `json:"note"`
}

type ApplyMode string

const (
	Hot          ApplyMode = "hot"
	NextDispatch ApplyMode = "next_dispatch"
	NextWalk     ApplyMode = "next_walk"
	Restart      ApplyMode = "restart"
)

var (
	registryMu sync.Mutex
	registry   []Domain
)

// Register adds a domain; packages call it from init. A repeated Name or Dir panics.
func Register(d Domain) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if d.Name == "" || d.Dir == "" || d.Build == nil || d.Dir == "." || d.Dir == ".." || strings.ContainsAny(d.Dir, `/\`) {
		panic(fmt.Sprintf("catalog: invalid domain %+v", d))
	}
	for _, r := range registry {
		if r.Name == d.Name || r.Dir == d.Dir {
			panic(fmt.Sprintf("catalog: domain %q (%s) registered twice", d.Name, d.Dir))
		}
	}
	registry = append(registry, d)
}

// Domains lists the registered domains ordered by directory.
func Domains() []Domain {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := slices.Clone(registry)
	slices.SortFunc(out, func(a, b Domain) int { return strings.Compare(a.Dir, b.Dir) })
	return out
}

// Lookup finds a registered domain by its directory.
func Lookup(dir string) (Domain, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, d := range registry {
		if d.Dir == dir {
			return d, true
		}
	}
	return Domain{}, false
}

// Check builds every domain against the site root and returns every error found, each prefixed
// with its domain. Nothing is activated.
func Check(root string) error {
	_, err := CheckWithWarnings(root)
	return err
}

// CheckWithWarnings is Check that also returns the warnings, which do not make the directory invalid.
func CheckWithWarnings(root string) (warnings Errors, err error) {
	_, warnings, err = build(root, Domains())
	return warnings, err
}

// Activate builds every domain and, only when all of them are valid, makes them all active.
func Activate(root string) error {
	_, err := ActivateWithWarnings(root)
	return err
}

// ActivateWithWarnings is Activate that also returns the warnings found while building the catalogs.
func ActivateWithWarnings(root string) (warnings Errors, err error) {
	domains := Domains()
	for _, d := range domains {
		unlock := Lock(d.Dir)
		defer unlock()
	}
	activations, warnings, err := build(root, domains)
	if err != nil {
		return warnings, err
	}
	for _, a := range activations {
		if a.activate != nil {
			a.activate()
		}
	}
	for _, a := range activations {
		Activated(a.dir, a.activate, a.warnings)
	}
	return warnings, nil
}

type activation struct {
	dir      string
	activate func()
	warnings Errors
}

func build(root string, domains []Domain) (activations []activation, warnings Errors, err error) {
	var issues Errors
	for _, d := range domains {
		activate, err := d.Build(root)
		problems, notices := SplitIssues(err)
		for _, notice := range notices {
			warnings.Add(fmt.Errorf("%s（%s/）：%w", d.Name, d.Dir, notice))
		}
		for _, problem := range problems {
			issues.Add(fmt.Errorf("%s（%s/）：%w", d.Name, d.Dir, problem))
		}
		activations = append(activations, activation{dir: d.Dir, activate: activate, warnings: notices})
	}
	if err := issues.Err(); err != nil {
		return nil, warnings, err
	}
	return activations, warnings, nil
}

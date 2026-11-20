package catalog

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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
}

var (
	registryMu sync.Mutex
	registry   []Domain
)

// Register adds a domain; packages call it from init. A repeated Name or Dir panics.
func Register(d Domain) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if d.Name == "" || d.Dir == "" || d.Build == nil || strings.ContainsAny(d.Dir, `/\`) {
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

// Check builds every domain against the site root and returns every error found, each prefixed
// with its domain. Nothing is activated.
func Check(root string) error {
	_, err := CheckWithWarnings(root)
	return err
}

// CheckWithWarnings is Check that also returns the warnings, which do not make the directory invalid.
func CheckWithWarnings(root string) (warnings Errors, err error) {
	_, warnings, err = build(root)
	return warnings, err
}

// Activate builds every domain and, only when all of them are valid, makes them all active.
func Activate(root string) error {
	_, err := ActivateWithWarnings(root)
	return err
}

// ActivateWithWarnings is Activate that also returns the warnings found while building the catalogs.
func ActivateWithWarnings(root string) (warnings Errors, err error) {
	activates, warnings, err := build(root)
	if err != nil {
		return warnings, err
	}
	for _, activate := range activates {
		activate()
	}
	return warnings, nil
}

func build(root string) (activates []func(), warnings Errors, err error) {
	var issues Errors
	for _, d := range Domains() {
		activate, err := d.Build(root)
		if err != nil {
			// One line per problem, each naming its domain.
			var list Errors
			if _, warned := err.(Warning); warned || !errors.As(err, &list) {
				list = Errors{err}
			}
			before := len(issues)
			for _, e := range list {
				prefixed := fmt.Errorf("%s（%s/）：%w", d.Name, d.Dir, e)
				var w Warning
				if errors.As(e, &w) {
					warnings.Add(prefixed)
				} else {
					issues.Add(prefixed)
				}
			}
			if len(issues) != before {
				continue
			}
		}
		if activate != nil {
			activates = append(activates, activate)
		}
	}
	if err := issues.Err(); err != nil {
		return nil, warnings, err
	}
	return activates, warnings, nil
}

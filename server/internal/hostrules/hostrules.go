// Package hostrules defines the host check catalog shared by the Edge and the platform.
// A rule's ID is the stable key of its findings, baseline and on/off state.
package hostrules

import (
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
)

// Categories.
const (
	Security = "security" // weak configuration, exposure, signs of intrusion
	Fault    = "fault"    // something is broken or about to break
	Anomaly  = "anomaly"  // something is off its usual shape
	Malware  = "malware"  // traces of malicious programs
)

// Categories in display order.
var Categories = []string{Security, Fault, Anomaly, Malware}

// Finding levels, most severe first.
const (
	Critical = "critical"
	High     = "high"
	Medium   = "medium"
	Low      = "low"
)

// LevelOrder lists finding levels, most severe first.
var LevelOrder = []string{Critical, High, Medium, Low}

// Kinds. A detect rule reports every sighting outside the baseline; an inventory rule records its
// first complete look as the baseline and reports only what is new or changed after it.
const (
	Detect    = "detect"
	Inventory = "inventory"
)

// Changes a sighting can be, as findings carry them.
const (
	ChangeFound   = "found"   // a detect rule's sighting
	ChangeNew     = "new"     // an inventory item the baseline does not have
	ChangeChanged = "changed" // an inventory item whose fingerprint differs from the baseline's
)

// Sources: where a rule reads.
const (
	SourceFile    = "file"    // files on the host
	SourceProc    = "proc"    // the proc filesystem
	SourceLog     = "log"     // system logs (text files or the journal)
	SourceCommand = "command" // a fixed read-only program
	SourceNetwork = "network" // sockets and local connections
	SourceFacts   = "facts"   // what the Edge already reports; judged on the platform
	SourceAlert   = "alert"   // covered by an alert rule; see Rule.CoveredBy
)

// Requirements a rule names: what the host must have for the rule to apply. They are shown with
// the rule; the Edge itself answers "not applicable" when one is missing.
const (
	NeedsLinux    = "linux"
	NeedsSystemd  = "systemd"
	NeedsSSHD     = "sshd"
	NeedsAuthLog  = "auth_log"  // /var/log/auth.log, /var/log/secure or the journal
	NeedsMetrics  = "metrics"   // host metrics in Prometheus (rules covered by alert rules)
	NeedsDocker   = "docker"    // a container runtime socket
	NeedsSmart    = "smartctl"  // smartmontools
	NeedsTimeSync = "time_sync" // chronyd, ntpd or systemd-timesyncd
)

// Rule is a built-in check with the site overrides applied.
type Rule struct {
	ID, Category, Kind, Level, Source string
	CostMS                            int
	Requires                          []string
	Enabled                           bool
	CatalogSource                     string // "builtin", "file" or "ui"
	UIYAML                            string
	CoveredBy                         string
	Params                            []RuleParam // Sorted by name.
	Levels                            *Levels
	// Title and Fix are generated from the zh-CN web locales.
	Title, Fix string
	Judge      func(change string, item edgeproto.SecurityItem) (level string, ok bool)
	Facts      func(facts edgeproto.HostFacts, now time.Time) (items []edgeproto.SecurityItem, state string)
}

type RuleParam struct {
	Name    string
	Value   float64
	Default float64
	Range   [2]float64
	// Attr is the reported attribute this threshold gates on the Edge, the one Levels rates; empty when none.
	Attr string
}

// Scanned says whether the Edge is asked for the rule.
func (r Rule) Scanned() bool { return r.CoveredBy == "" && r.Facts == nil }

// Judged is the rule's verdict on one sighting.
func (r Rule) Judged(change string, item edgeproto.SecurityItem) (string, bool) {
	if r.Judge != nil {
		return r.Judge(change, item)
	}
	if r.Levels == nil {
		return r.Level, true
	}
	levels := r.Levels
	if value, err := strconv.ParseFloat(item.Attrs[levels.Attr], 64); err == nil {
		for _, step := range levels.Steps {
			if (step.Min != nil && value >= *step.Min) || (step.Max != nil && value <= *step.Max) {
				return step.Level, true
			}
		}
	}
	return levels.Otherwise, levels.Otherwise != ""
}

// CheckParams returns the reporting thresholds to send to the Edge.
func (r Rule) CheckParams() map[string]float64 {
	if len(r.Params) == 0 {
		return nil
	}
	out := make(map[string]float64, len(r.Params))
	for _, param := range r.Params {
		out[param.Name] = param.Value
	}
	return out
}

// Tuned reports whether any reporting threshold differs from the built-in value.
func (r Rule) Tuned() bool {
	for _, param := range r.Params {
		if param.Value != param.Default {
			return true
		}
	}
	return false
}

// Catalog is a validated snapshot of the host checks and OS release dates.
type Catalog struct {
	rules    []Rule
	byID     map[string]Rule
	belowUI  map[string]Rule
	eol      eolCatalog
	warnings catalog.Errors
}

// The checks and the release dates in effect are two catalog domains (host-checks, os-eol), each
// activated on its own; nil is the built-in one.
var (
	activeChecks atomic.Pointer[Catalog]
	activeEOL    atomic.Pointer[eolCatalog]
)

// Use makes c's checks and release dates the ones in effect and returns the previous checks; nil
// goes back to the built-in catalog. Tests use it; the platform activates through package catalog.
func Use(c *Catalog) *Catalog {
	if c == nil {
		activeEOL.Store(nil)
	} else {
		activeEOL.Store(&c.eol)
	}
	return activeChecks.Swap(c)
}

func current() *Catalog {
	if c := activeChecks.Load(); c != nil {
		return c
	}
	return builtinCatalog()
}

func currentEOL() *eolCatalog {
	if e := activeEOL.Load(); e != nil {
		return e
	}
	return &builtinCatalog().eol
}

// All returns the current catalog in category order, then by ID.
func All() []Rule { return copyRules(current().rules) }

// Builtin returns the built-in catalog in the same order as All.
func Builtin() []Rule { return copyRules(builtinCatalog().rules) }

// Lookup finds a rule in the current catalog by ID.
func Lookup(id string) (Rule, bool) {
	r, ok := current().byID[id]
	return copyRule(r), ok
}

// BelowUI returns the effective rule with the UI layer removed.
func BelowUI(id string) (Rule, bool) {
	c := current()
	r, ok := c.belowUI[id]
	if !ok {
		r, ok = c.byID[id]
	}
	return copyRule(r), ok
}

func copyRules(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	for i, r := range rules {
		out[i] = copyRule(r)
	}
	return out
}

func copyRule(r Rule) Rule {
	r.Requires = slices.Clone(r.Requires)
	r.Params = slices.Clone(r.Params)
	if r.Levels != nil {
		levels := *r.Levels
		levels.Steps = slices.Clone(levels.Steps)
		for i, step := range levels.Steps {
			if step.Min != nil {
				minimum := *step.Min
				levels.Steps[i].Min = &minimum
			}
			if step.Max != nil {
				maximum := *step.Max
				levels.Steps[i].Max = &maximum
			}
		}
		r.Levels = &levels
	}
	return r
}

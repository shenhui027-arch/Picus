// Package hostrules is the catalog of host scan rules, shared by the Edge (which implements each
// rule's reading, keyed by its ID) and the platform (which shows the catalog, keeps each rule's on
// or off, and judges what a rule's sightings are worth). A rule's ID is stable: it is the key of
// its findings, its baseline and its on/off state, so a rule is renamed only by adding a new one.
//
// Each category has a file of its own (security.go, fault.go, anomaly.go, malware.go), so rules of
// different categories can be added in parallel. The console words every rule from the locale
// files web/src/locales/<lang>/hostRules<Category>.json, keyed by ID; Title and Fix here are the
// platform's own wording (incident texts, the AI tool) and must equal the zh-CN title and fix
// there (TestCatalogMatchesLocales).
package hostrules

import (
	"slices"
	"strconv"
	"time"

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

// Levels in order, most severe first.
var Levels = []string{Critical, High, Medium, Low}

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

// Rule is one detection.
type Rule struct {
	ID       string
	Category string
	Kind     string
	// Level is the level of a finding when Judge is nil.
	Level  string
	Source string
	// CostMS is the expected time of one run on a typical host, shown as the rule's estimated cost.
	CostMS int
	// Requires are the conditions the rule applies under (Needs*).
	Requires []string
	// Off is true for a rule that starts disabled: noisy on some hosts, or slow.
	Off bool
	// CoveredBy names the alert rule (deploy/config/rules) that already detects this. Such a rule
	// has no implementation here or in the Edge: the catalog lists it so the coverage is complete,
	// and points to the alert rule instead of doing the work twice.
	CoveredBy string
	// Title and Fix are the platform's zh-CN wording: a short name and what to do about a finding.
	Title string
	Fix   string
	// Judge decides whether a sighting is a finding and how severe; nil means every sighting is a
	// finding at Level. change is one of Change*.
	Judge func(change string, item edgeproto.SecurityItem) (level string, ok bool)
	// Facts is set for a rule the platform evaluates itself from the facts an Edge reports
	// (SourceFacts); the Edge is never asked for it. It returns the sightings and the check state.
	Facts func(facts edgeproto.HostFacts, now time.Time) (items []edgeproto.SecurityItem, state string)
}

// Scanned says whether the Edge is asked for the rule.
func (r Rule) Scanned() bool { return r.CoveredBy == "" && r.Facts == nil }

// Judged is the rule's verdict on one sighting.
func (r Rule) Judged(change string, item edgeproto.SecurityItem) (string, bool) {
	if r.Judge == nil {
		return r.Level, true
	}
	return r.Judge(change, item)
}

// All is every rule, by category in display order, then as each category file lists them.
func All() []Rule {
	return slices.Concat(securityRules, faultRules, anomalyRules, malwareRules)
}

var byID = func() map[string]Rule {
	m := map[string]Rule{}
	for _, r := range All() {
		m[r.ID] = r
	}
	return m
}()

// Lookup finds a rule by ID.
func Lookup(id string) (Rule, bool) {
	r, ok := byID[id]
	return r, ok
}

// Attr reads a figure an Edge put in Attrs; a missing or unreadable one is 0.
func Attr(item edgeproto.SecurityItem, key string) int {
	n, _ := strconv.Atoi(item.Attrs[key])
	return n
}

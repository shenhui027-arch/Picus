package devices

import (
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/edgeproto"
)

// WarnPercent is the usage at which CPU, memory or disk marks a device as needing attention.
const WarnPercent = 90

// Device is a machine as the console shows it.
type Device struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Status   string   `json:"status"` // "online" or "offline"
	Health   string   `json:"health"` // "ok", "warn", "unknown" or "offline"
	Warnings []string `json:"warnings"`
	// WarningCodes names the same readings as Warnings ("cpu", "memory", "disk"), for the console to word.
	WarningCodes []string `json:"warning_codes"`
	PrimaryIP    string   `json:"primary_ip"`
	// EdgeRuntime is how the Edge doing the host layer runs (agents.go): "host" when the machine has
	// the host Edge, otherwise "k8s".
	EdgeRuntime string `json:"edge_runtime"`
	// EdgeRuntimes lists the runtimes of all the device's Edges, "host" before "k8s": ["host", "k8s"]
	// for a machine running both.
	EdgeRuntimes []string `json:"edge_runtimes"`
	// Agents are the device's Edges with their state and what each is routed (agents.go).
	Agents []Agent `json:"agents"`
	// MachineConflict flags a shared machine ID that requires administrator review.
	// The devices may be clones or separately registered Edges of one machine.
	MachineConflict     bool                  `json:"machine_conflict"`
	MachineConflictWith []MachineConflictPeer `json:"machine_conflict_with"`
	EdgeVersion         string                `json:"edge_version"`
	// EdgeLink is the host layer Edge's link.
	EdgeLink   *Link               `json:"edge_link,omitempty"`
	EnrolledAt time.Time           `json:"enrolled_at"`
	LastSeenAt *time.Time          `json:"last_seen_at"` // nil until the first tunnel frame
	Facts      edgeproto.HostFacts `json:"facts"`
	// Metrics retains the last sample for reference even after it expires.
	Metrics       *edgeproto.Metrics `json:"metrics"`
	MetricsStatus string             `json:"metrics_status"` // "missing", "stale" or "fresh"
}

// CurrentMetrics excludes history without hiding readable parts of a fresh sample.
func (d Device) CurrentMetrics() *edgeproto.Metrics {
	if d.Status == "online" && d.MetricsStatus == "fresh" {
		return d.Metrics
	}
	return nil
}

// MachineConflictPeer identifies another device whose shared machine identity needs review.
type MachineConflictPeer struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	EdgeRuntimes []string `json:"edge_runtimes"`
}

// present builds the console view of a row. Whether the device is online was decided by the database.
func present(r row) Device {
	r.Facts.MachineID = machineIDPrefix(r.Facts.MachineID)
	r.Facts.BootID = ""
	d := Device{
		ID: r.ID, Name: r.Name, EdgeRuntime: reportedRuntime(r.Facts), EdgeVersion: r.EdgeVersion, EnrolledAt: r.EnrolledAt, LastSeenAt: r.LastSeenAt,
		Facts: r.Facts, Metrics: r.Metrics, PrimaryIP: primaryIP(r.Facts.Interfaces), Warnings: []string{}, WarningCodes: []string{},
		Status: r.status(), Health: "offline", MetricsStatus: r.MetricsStatus,
	}
	if !r.Online {
		return d
	}
	d.Health = "unknown"
	m := d.CurrentMetrics()
	if m == nil {
		return d
	}
	for _, check := range []struct {
		label, code string
		value       *float64
	}{{"CPU", "cpu", m.CPUPercent}, {"内存", "memory", m.MemoryPercent}, {"磁盘", "disk", m.DiskPercent}} {
		if check.value != nil && *check.value >= WarnPercent {
			d.Warnings = append(d.Warnings, check.label)
			d.WarningCodes = append(d.WarningCodes, check.code)
		}
	}
	if len(d.Warnings) > 0 {
		d.Health = "warn"
	} else if m.CPUPercent != nil && m.MemoryPercent != nil && m.DiskPercent != nil {
		d.Health = "ok"
	}
	return d
}

func (r row) status() string {
	if r.Online {
		return "online"
	}
	return "offline"
}

// presentWithAgents adds the device's Edges and peers requiring machine identity review.
func (m *Module) presentWithAgents(r row, byDevice map[int64][]agentRow, peers []row) Device {
	agents := byDevice[r.ID]
	d := present(r)
	d.Agents = m.presentAgents(agents)
	d.EdgeRuntimes = edgeRuntimes(agents)
	d.MachineConflict = r.MachineConflict
	d.MachineConflictWith = machineConflictPeers(r, peers, byDevice)
	for _, a := range d.Agents {
		if slices.Contains(a.Capabilities, CapabilityHost) {
			d.EdgeLink = a.EdgeLink
			break
		}
	}
	return d
}

func machineConflictPeers(r row, peers []row, byDevice map[int64][]agentRow) []MachineConflictPeer {
	out := []MachineConflictPeer{}
	if !r.MachineConflict {
		return out
	}
	identities := activeIdentities(byDevice[r.ID])
	for _, peer := range peers {
		if peer.ID == r.ID {
			continue
		}
		agents := byDevice[peer.ID]
		other := activeIdentities(agents)
		needsReview := slices.ContainsFunc(identities, func(a machineIdentity) bool {
			return decideMerge(a, other) != mergeNone
		}) || slices.ContainsFunc(other, func(a machineIdentity) bool {
			return decideMerge(a, identities) != mergeNone
		})
		if needsReview {
			out = append(out, MachineConflictPeer{ID: peer.ID, Name: peer.Name, Status: peer.status(), EdgeRuntimes: edgeRuntimes(agents)})
		}
	}
	return out
}

func machineIDPrefix(id string) string { return id[:min(8, len(id))] }

// edgeRuntimes lists the distinct known runtimes of agents, "host" first.
func edgeRuntimes(agents []agentRow) []string {
	out := []string{}
	for _, runtime := range []string{edgeproto.EdgeRuntimeHost, edgeproto.EdgeRuntimeK8s} {
		for _, a := range agents {
			if !a.PendingReplacement && a.Runtime == runtime {
				out = append(out, runtime)
				break
			}
		}
	}
	return out
}

func deviceIDs(rows []row) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func reportedRuntime(facts edgeproto.HostFacts) string {
	switch facts.EdgeRuntime {
	case edgeproto.EdgeRuntimeHost, edgeproto.EdgeRuntimeK8s:
		return facts.EdgeRuntime
	default:
		return "unknown"
	}
}

// maxHostnameBytes is the longest DNS name.
const maxHostnameBytes = 253

// cleanHostname makes a client-supplied host name safe to store, show and write to the audit log:
// control characters (newlines, tabs, escapes) are dropped, surrounding space is trimmed and the
// result is cut to maxHostnameBytes without splitting a UTF-8 character. Empty means no host name.
func cleanHostname(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > maxHostnameBytes {
		cut := maxHostnameBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = strings.TrimSpace(s[:cut])
	}
	return s
}

// primaryIP is the first global unicast IPv4 address, else the first global IPv6 one.
func primaryIP(interfaces []edgeproto.Interface) string {
	var v6 string
	for _, iface := range interfaces {
		for _, cidr := range iface.Addrs {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil || !prefix.Addr().IsGlobalUnicast() {
				continue
			}
			if prefix.Addr().Is4() {
				return prefix.Addr().String()
			}
			if v6 == "" {
				v6 = prefix.Addr().String()
			}
		}
	}
	return v6
}

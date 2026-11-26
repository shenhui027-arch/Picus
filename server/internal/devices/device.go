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
	Health   string   `json:"health"` // "ok", "warn" or "offline"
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
	// MachineConflict means another device reports the same machine ID but is a different machine,
	// typically cloned from one image; neither is merged until one regenerates /etc/machine-id.
	MachineConflict bool   `json:"machine_conflict"`
	EdgeVersion     string `json:"edge_version"`
	// EdgeLink is the host layer Edge's link.
	EdgeLink   *Link               `json:"edge_link,omitempty"`
	EnrolledAt time.Time           `json:"enrolled_at"`
	LastSeenAt *time.Time          `json:"last_seen_at"` // nil until the first tunnel frame
	Facts      edgeproto.HostFacts `json:"facts"`
	// Metrics is the last snapshot; it is kept for an offline device, so check Status before trusting it as current.
	Metrics *edgeproto.Metrics `json:"metrics"`
}

// present builds the console view of a row. Whether the device is online was decided by the database.
func present(r row) Device {
	r.Facts.MachineID = machineIDPrefix(r.Facts.MachineID)
	r.Facts.BootID = ""
	d := Device{
		ID: r.ID, Name: r.Name, EdgeRuntime: reportedRuntime(r.Facts), EdgeVersion: r.EdgeVersion, EnrolledAt: r.EnrolledAt, LastSeenAt: r.LastSeenAt,
		Facts: r.Facts, Metrics: r.Metrics, PrimaryIP: primaryIP(r.Facts.Interfaces), Warnings: []string{}, WarningCodes: []string{},
		Status: "offline", Health: "offline",
	}
	if r.Online {
		d.Status, d.Health = "online", "ok"
		if m := r.Metrics; m != nil {
			for _, check := range []struct {
				label, code string
				value       *float64
			}{{"CPU", "cpu", m.CPUPercent}, {"内存", "memory", m.MemoryPercent}, {"磁盘", "disk", m.DiskPercent}} {
				// A figure the Edge could not read is neither healthy nor unhealthy.
				if check.value != nil && *check.value >= WarnPercent {
					d.Warnings = append(d.Warnings, check.label)
					d.WarningCodes = append(d.WarningCodes, check.code)
				}
			}
		}
		if len(d.Warnings) > 0 {
			d.Health = "warn"
		}
	}
	return d
}

// presentWithAgents is present plus the device's Edges.
func (m *Module) presentWithAgents(r row, agents []agentRow) Device {
	d := present(r)
	d.Agents = m.presentAgents(agents)
	d.EdgeRuntimes = edgeRuntimes(agents)
	d.MachineConflict = r.MachineConflict
	for _, a := range d.Agents {
		if slices.Contains(a.Capabilities, CapabilityHost) {
			d.EdgeLink = a.EdgeLink
			break
		}
	}
	return d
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

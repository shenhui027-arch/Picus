package edgeproto

// # Capabilities
//
// Three things decide whether the platform can use something on a machine, and the device page
// shows each: whether the Edge speaks it (the features of hello, protocol.go), whether the owner
// granted it here (Capability.Granted), and whether the machine lets the Edge do it right now
// (Capability.State with a Reason). The Edge sends its capabilities with every facts report; a
// call refused for the same cause carries the same Reason in Response.Code, so nothing fails
// silently.

// Capability states.
const (
	StateOK          = "ok"
	StateDegraded    = "degraded"    // works with less (a fallback is in use); Reason and Detail say what is missing
	StateUnavailable = "unavailable" // cannot be used; Reason says why
)

// Reasons, for a capability not ok and for a call refused because of it. edge_outdated and
// server_outdated come from the negotiation (LinkEdgeOutdated, LinkServerOutdated), not from here.
const (
	ReasonNotGranted        = "not_granted"        // the owner did not turn it on for this machine
	ReasonMissingDependency = "missing_dependency" // a program, socket or service it needs is not there
	ReasonPermissionDenied  = "permission_denied"  // the Edge's user, capabilities or sandbox do not allow it
	ReasonNotApplicable     = "not_applicable"     // this kind of machine has no such thing (no systemd, not a cluster node)
	ReasonTemporaryFailure  = "temporary_failure"  // it failed just now and is retried
)

// Capability names. Each is a feature of protocol.go or a finer part of one.
const (
	CapTerminal           = "terminal"
	CapTerminalRoot       = "terminal.root" // root shells on approval (--terminal-allow-root and its helper)
	CapFileUpload         = "file.upload"
	CapFileDownload       = "file.download"
	CapAction             = "action"
	CapInspect            = "inspect"
	CapKube               = "kube"
	CapContainers         = "containers"
	CapSkillTool          = "skilltool"
	CapSkillScripts       = "skilltool.scripts"
	CapRestartsSystemd    = "restarts.systemd"
	CapRestartsContainers = "restarts.containers"
	CapRestartsProcesses  = "restarts.processes"
	CapTopologyLLDP       = "topology.lldp"
	CapTopologyProcesses  = "topology.processes" // which process holds each listening socket
)

// Capability is one thing the platform may use on this machine.
type Capability struct {
	Name    string `json:"name"`
	Granted bool   `json:"granted"` // true as well for what needs no grant
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"` // for people: what exactly is missing or failed
}

// HostSummary is what the Edge found about the machine's mechanisms, shown beside the capabilities.
type HostSummary struct {
	SystemdVersion int    `json:"systemd_version,omitempty"` // 0: no systemd or unknown
	Cgroup         int    `json:"cgroup,omitempty"`          // 1 or 2; 0 unknown
	SELinux        string `json:"selinux,omitempty"`         // enforcing, permissive
	AppArmor       bool   `json:"apparmor,omitempty"`
	// BTF reports /sys/kernel/btf/vmlinux, which eBPF instrumentation such as OBI needs; nil from
	// an Edge that does not report it.
	BTF *bool `json:"btf,omitempty"`
	// EBPFInstrumentation is "obi" or "beyla" when such a process runs on the machine, else "".
	EBPFInstrumentation string `json:"ebpf_instrumentation,omitempty"`
}

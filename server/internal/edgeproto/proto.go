// Package edgeproto is the wire protocol between the server and picus-edge. Both ends import it,
// so the message types cannot drift apart.
//
// # Enrollment
//
// An administrator creates a one-time enrollment token in the console. The Edge posts it once:
//
//	POST /api/v1/devices/enroll   {"token": "...", "facts": {...}}   ->   {"device_id": 7, "credential": "..."}
//
// The token is single use and expires; the server keeps only its SHA-256. The credential is the
// Edge's long-lived secret: it is returned in this one response and the server keeps only its hash.
// The Edge stores it in its state directory (mode 0600) and never enrolls again.
//
// # Tunnel
//
// The Edge dials out to the server; the managed machine opens no inbound port:
//
//	GET /api/v1/devices/tunnel    Authorization: Bearer <credential>    (WebSocket upgrade)
//
// The server checks the credential on every connection. Only a credential belonging to a removed
// device gets a 401 with RevokedHeader, which tells the Edge to stop and ask to be enrolled again.
// A credential the database has never seen gets a 401 with UnknownCredentialHeader. The Edge
// retries that and other failures with exponential backoff capped at MaxBackoff. Retrying an
// unknown credential adds reconnection traffic and grants no permissions.
//
// The credential travels in a request header, so the Edge refuses a plain http:// server unless
// it is started with --insecure; that is for a lab on a trusted network only.
//
// Every frame is one JSON text message, an Envelope. The Edge speaks first:
//
//	Edge -> server   hello       Hello            first frame of every connection
//	server -> Edge   hello_ack   HelloAck         the negotiated protocol version (protocol.go)
//	Edge -> server   facts       HostFacts        after hello, then every FactsInterval
//	Edge -> server   heartbeat   Heartbeat        after hello, then every HeartbeatInterval
//	server -> Edge   request     Request          the server asks the Edge to do something; ID is set
//	Edge -> server   response    Response         the answer to the request with the same ID
//
// Request / response is how later milestones run read-only checks and approved commands on a host.
// An Edge answers a method it does not know with an error response carrying CodeUnimplemented,
// which distinguishes an unsupported method from a failed call. The server checks the negotiated
// features before sending business requests (protocol.go). Terminal sessions use their own
// stream frames (terminal.go).
//
// A device whose last frame is older than OfflineAfter is shown as offline; the server also closes
// a tunnel that has been silent that long.
//
// A figure the Edge could not read is sent as null, never as zero: missing data stays missing.
package edgeproto

import (
	"encoding/json"
	"time"

	"picus/internal/actioncatalog"
)

const (
	HeartbeatInterval = 15 * time.Second
	FactsInterval     = 10 * time.Minute
	// OfflineAfter is three missed heartbeats.
	OfflineAfter = 3 * HeartbeatInterval
	MaxBackoff   = 30 * time.Second
)

// Message types carried in Envelope.Type.
const (
	TypeHello     = "hello"
	TypeFacts     = "facts"
	TypeHeartbeat = "heartbeat"
	TypeRequest   = "request"
	TypeResponse  = "response"
)

// RevokedHeader is set (to "1") on the 401 that means "this credential belongs to a removed device".
const RevokedHeader = "X-Picus-Edge-Revoked"

// UnknownCredentialHeader is set (to "1") on the 401 that means "this server has never seen this
// credential": an empty or not yet restored database. The Edge keeps retrying with backoff.
const UnknownCredentialHeader = "X-Picus-Edge-Unknown-Credential"

// MethodPing answers with an empty result; it proves the request path end to end.
const MethodPing = "ping"

// Envelope is one frame on the tunnel. Payload holds the type's own struct.
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"` // set on request and response
	Payload json.RawMessage `json:"payload,omitempty"`
}

type EnrollRequest struct {
	Token string    `json:"token"`
	Facts HostFacts `json:"facts"`
}

type EnrollResponse struct {
	DeviceID   int64  `json:"device_id"`
	Credential string `json:"credential"`
}

type Hello struct {
	EdgeVersion string `json:"edge_version"`
	// Protocol is the range of protocol versions the Edge speaks (protocol.go). When omitted,
	// no protocol version can be negotiated.
	Protocol *ProtocolRange `json:"protocol,omitempty"`
	// Features are the features this Edge build implements (protocol.go).
	Features []string `json:"features,omitempty"`
}

const (
	EdgeRuntimeHost = "host"
	EdgeRuntimeK8s  = "k8s"
)

// HostFacts are what the machine is. They change rarely, so they are sent on connect and every FactsInterval.
type HostFacts struct {
	Hostname    string `json:"hostname"`
	EdgeRuntime string `json:"edge_runtime,omitempty"` // how the Edge itself is deployed
	// MachineID is the machine's /etc/machine-id (32 lowercase hex digits). The DaemonSet Edge
	// reads the node's file, not its container's, so both Edges of one machine report the same
	// value. Empty when the machine has none or it cannot be read. The platform folds the Edges of
	// one machine into one device by it.
	MachineID string `json:"machine_id,omitempty"`
	// BootID is the kernel's /proc/sys/kernel/random/boot_id. It is the same inside and outside
	// containers and changes on every boot, so two live Edges with one MachineID and different
	// BootIDs are two machines cloned from one image. Empty when unreadable.
	BootID          string      `json:"boot_id,omitempty"`
	OS              string      `json:"os"`               // "linux", "windows", ...
	Platform        string      `json:"platform"`         // "ubuntu", "rocky", "alpine", ...
	PlatformVersion string      `json:"platform_version"` // "24.04"
	KernelVersion   string      `json:"kernel_version"`
	Arch            string      `json:"arch"` // "x86_64", "aarch64"
	CPUModel        string      `json:"cpu_model"`
	CPUCores        int         `json:"cpu_cores"` // logical cores
	MemoryBytes     uint64      `json:"memory_bytes"`
	BootTime        time.Time   `json:"boot_time"`
	Disks           []Disk      `json:"disks"`
	Interfaces      []Interface `json:"interfaces"`
	// Truncated counts dropped entries or shortened fields by section; absent when nothing was cut.
	Truncated map[string]int `json:"truncated,omitempty"`
	// Scope is what the machine's owner lets the platform do here; nil from an Edge that does not report it.
	Scope *actioncatalog.Scope `json:"scope,omitempty"`
	// KubeAPI is the Kubernetes API address this Edge forwards read-only requests to (--kube-api);
	// empty when it has none.
	KubeAPI string `json:"kube_api,omitempty"`
	// Terminal says whether the owner opened this machine to approved terminal sessions and as
	// which user (terminal.go); nil when unreported.
	Terminal *TerminalScope `json:"terminal,omitempty"`
	// Containers says whether the owner turned container collection on (--collect-containers) and
	// what answers on the socket; nil when unreported.
	Containers *ContainerScope `json:"containers,omitempty"`
	// SkillTools is the owner's grant for skill tools and the available connections, without secrets.
	// It is nil when unreported.
	SkillTools *SkillToolScope `json:"skill_tools,omitempty"`
	// Managed are the files the owner declared for the platform to write (managed.go); empty when
	// none are declared.
	Managed []ManagedPath `json:"managed,omitempty"`
	// Capabilities and Host may be empty or nil when unreported.
	Capabilities []Capability `json:"capabilities,omitempty"`
	Host         *HostSummary `json:"host,omitempty"`
}

// ContainerSockets are the only places a runtime socket is looked for when the owner names none,
// in this order. The Edge and the host installer (the server writes them into install.sh when it
// serves it) use this one list.
var ContainerSockets = []string{
	"/var/run/docker.sock",
	"/run/podman/podman.sock",
	"/run/containerd/containerd.sock",
	"/run/k3s/containerd/containerd.sock",
	"/run/crio/crio.sock",
}

// ContainerScope is the owner's container-collection switch as the Edge sees it when it sends facts.
type ContainerScope struct {
	Enabled bool `json:"enabled"`
	// Socket is the runtime socket in use: the owner's --container-socket, else the first of the
	// usual places that exists. Empty when collection is off or no socket was found.
	Socket string `json:"socket,omitempty"`
	// Configured is the owner's --container-socket; empty when the Edge looks through the usual
	// places. Socket and Runtime describe what was found and may change without the owner doing
	// anything (a runtime restarting, a slow answer), Enabled and Configured are the grant.
	Configured string `json:"configured,omitempty"`
	// Runtime is what the runtime behind Socket calls itself ("docker", "podman", "containerd",
	// "cri-o", ...); empty when it did not answer.
	Runtime string `json:"runtime,omitempty"`
}

type Disk struct {
	Mountpoint string `json:"mountpoint"`
	Device     string `json:"device"`
	FSType     string `json:"fstype"`
	TotalBytes uint64 `json:"total_bytes"`
}

type Interface struct {
	Name  string   `json:"name"`
	MAC   string   `json:"mac"`
	Addrs []string `json:"addrs"` // CIDR notation, IPv4 and IPv6
	Up    bool     `json:"up"`
}

// Heartbeat says the Edge is alive and carries a snapshot of the basic usage figures.
type Heartbeat struct {
	Metrics Metrics `json:"metrics"`
}

// Metrics are percentages from 0 to 100, sampled when the heartbeat is sent. A nil figure is one
// the Edge could not read; it is shown as missing and never counts as healthy or unhealthy.
type Metrics struct {
	At            time.Time `json:"at"`
	CPUPercent    *float64  `json:"cpu_percent"`
	MemoryPercent *float64  `json:"memory_percent"`
	// DiskPercent is the fullest of the reported filesystems, the one that runs out first, and
	// DiskMountpoint names it. Both are empty when no filesystem could be read.
	DiskPercent    *float64 `json:"disk_percent"`
	DiskMountpoint string   `json:"disk_mountpoint"`
}

type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	// Code classifies Error (Code* in protocol.go or Reason* in capability.go); it may be empty.
	Code string `json:"code,omitempty"`
}

// Encode builds an envelope around a payload.
func Encode(messageType, id string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{Type: messageType, ID: id, Payload: raw})
}

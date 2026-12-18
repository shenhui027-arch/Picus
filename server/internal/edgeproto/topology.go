package edgeproto

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Topology discovery rides on request / response: the server asks, the Edge answers. Nothing
// here is pushed by the Edge. The Edge buffers recent RTT minutes in memory for the next poll.
//
//	topology.observe   no params          -> HostObservation   what this machine sees of its own network
//	snmp.probe         SNMPProbeParams    -> SNMPProbeResult   which of the given addresses answer SNMP
//	snmp.walk_profile  see snmpprofile.go
//
// SNMP credentials travel in the request and are used for that call only: the Edge never stores
// or logs them. Every answer is capped so that one frame stays well under the tunnel's read limit;
// a list that was cut says so in Truncated.
const (
	MethodTopologyObserve = "topology.observe"
	MethodSNMPProbe       = "snmp.probe"
)

// Reason codes in HostObservation.Missing. The last three are followed by ": " and the original
// error text (which may be absent); the console words the code, the text is passed through as is.
const (
	MissingUnsupportedOS = "unsupported_os"
	MissingLLDPNotFound  = "lldpd_not_found"
	MissingCommandFailed = "command_failed"
	MissingReadFailed    = "read_failed"
	MissingParseFailed   = "parse_failed"
	// Containers only: the owner has not turned container collection on (--collect-containers),
	// or it is on and no container runtime socket was found on this machine.
	MissingNotEnabled      = "not_enabled"
	MissingRuntimeNotFound = "runtime_not_found"
)

// Reason codes in HostObservation.Incomplete, followed by ": " and the original error text when
// there is one. A section named there was read, but part of what it covers could not be.
const (
	// IncompletePermissionDenied: some processes or namespaces could not be inspected.
	IncompletePermissionDenied = "permission_denied"
	// IncompleteDeadline: the round's deadline ran out before every namespace was read.
	IncompleteDeadline = "deadline_exceeded"
	// IncompleteSocketTableLimit: only complete records within the socket table budget were read.
	IncompleteSocketTableLimit = "socket_table_limit"
)

// NetScopeHost is the empty scope used for sockets in the host's own network namespace.
const NetScopeHost = ""

// Caps on what one answer carries.
const (
	MaxListeners       = 1000
	MaxConnections     = 2000
	MaxTCPRTTLinks     = 512
	MaxTCPRTTMinutes   = 3
	MaxARPEntries      = 4000
	MaxContainers      = 500 // running ones are kept first
	MaxContainerPorts  = 16  // per container
	MaxContainerString = 255 // bytes of a container's name, image, pod and namespace
	// Per container: networks, aliases per network and labels kept (KeepContainerLabel).
	MaxContainerNetworks = 8
	MaxContainerAliases  = 8
	MaxContainerLabels   = 24
	// MaxConnectionsBytes bounds the encoded connections section; the least busy entries are
	// dropped from the end until it fits, and counted in Truncated["connections"].
	MaxConnectionsBytes = 320 << 10
	// MaxContainersBytes bounds the encoded containers section, so the whole answer fits one frame
	// next to the other sections; entries are dropped from the end until it does.
	MaxContainersBytes = 256 << 10
	// MaxObservationBytes bounds the whole encoded HostObservation, well under the tunnel's 1 MiB
	// frame limit: a frame over that limit closes the tunnel. The containers section gets what the
	// other sections leave of it, at most MaxContainersBytes.
	MaxObservationBytes  = 900 << 10
	MaxProbeAddresses    = 1024 // addresses one snmp.probe call expands to (a /22)
	MaxSNMPInterfaces    = 1024
	MaxSNMPAddresses     = 1024
	MaxSNMPNeighbors     = 512 // each of LLDP and CDP
	MaxSNMPBridgePorts   = 1024
	MaxFDBEntries        = 2048
	MaxSNMPARPEntries    = 2048
	MaxSNMPStringBytes   = 255
	MaxSNMPResponseBytes = 768 << 10
)

// HostObservation is what one machine sees of its own network at one moment.
//
// A section the Edge could not read is nil and named in Missing with the reason; an empty,
// non-nil list means it was read and there is nothing. Missing data stays missing.
type HostObservation struct {
	At          time.Time      `json:"at"`
	Listeners   []Listener     `json:"listeners"`
	Connections []Connection   `json:"connections"`
	ARP         []ARPEntry     `json:"arp"`
	LLDP        []LLDPNeighbor `json:"lldp"`
	// Containers are the containers of this machine's container runtime, read-only. The section is
	// nil, with Missing["containers"] saying why, unless the owner turned collection on.
	Containers []Container `json:"containers"`
	// Missing maps a section ("listeners", "connections", "arp", "lldp", "containers") to why it is absent: a
	// Missing* code, or "<code>: <original error text>" for the codes that carry one.
	Missing map[string]string `json:"missing,omitempty"`
	// Truncated maps a section to how many entries were dropped by its cap.
	Truncated map[string]int `json:"truncated,omitempty"`
	// Incomplete maps a section that was read ("listeners", "connections", "services") to why part
	// of it could not be: an Incomplete* code, or "<code>: <original error text>". A section in
	// Missing was not read at all; one in Incomplete is there but may lack entries. "services" is
	// the OpenTelemetry identities of Listener, Connection and Container.
	Incomplete map[string]string `json:"incomplete,omitempty"`
	// TCPRTTUS is the legacy one-shot host RTT sample.
	TCPRTTUS map[string]uint32 `json:"tcp_rtt_us,omitempty"`
	// TCPRTTHistory contains completed UTC minutes, newest first.
	TCPRTTHistory []TCPRTTMinute `json:"tcp_rtt_history,omitempty"`
}

// TCPRTTMinute holds median RTTs across samples in one UTC minute. Keys are peer IP:port
// for outbound sockets and port@peer-IP or port for accepted sockets. Container keys
// include the full container ID so that identical endpoints never share a baseline.
type TCPRTTMinute struct {
	ObservedAt time.Time         `json:"observed_at"`
	RTTUS      map[string]uint32 `json:"rtt_us"`
}

// ServiceIdentity is the identity of the service a process runs.
//
// With Source empty it is the process's own OpenTelemetry identity from its environment or JVM
// options. It may also carry the sanitized authorities of explicitly configured OTLP endpoints.
//
// Otherwise it is inferred, weaker, for a process without one (IdentitySource*): only Name is set,
// and an inferred identity never stands in for an OpenTelemetry one.
type ServiceIdentity struct {
	Name        string        `json:"name"`                  // service.name
	Namespace   string        `json:"namespace,omitempty"`   // service.namespace
	Environment string        `json:"environment,omitempty"` // deployment.environment.name, else deployment.environment
	Source      string        `json:"source,omitempty"`      // "" for OpenTelemetry, else an IdentitySource*
	OTLPTargets [3]OTLPTarget `json:"otlp_targets,omitzero"`
}

// OTLPTarget is the configured destination for a signal, with no URL credentials or path.
type OTLPTarget struct {
	Signal   string `json:"signal"`
	Endpoint string `json:"endpoint"`
	Source   string `json:"source"`
	Scope    string `json:"scope"`
}

// SafeOTLPEndpoint extracts the scheme and authority of a configured HTTP(S) endpoint,
// or preserves a bare host:port. Invalid inputs return an empty string.
func SafeOTLPEndpoint(raw string) string {
	if len(raw) > 2048 || strings.ContainsRune(raw, '\\') ||
		strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return ""
	}

	var scheme string
	authority := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return ""
		}
		scheme, authority = u.Scheme+"://", u.Host
	}

	host := authority
	var port string
	bracketed := strings.HasPrefix(authority, "[")
	switch {
	case scheme != "" && bracketed && strings.HasSuffix(authority, "]"):
		host = authority[1 : len(authority)-1]
	case scheme == "" || strings.Contains(authority, ":"):
		var err error
		host, port, err = net.SplitHostPort(authority)
		if err != nil {
			return ""
		}
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return ""
		}
		port = strconv.FormatUint(number, 10)
	}

	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is6() != bracketed || ip.Zone() != "" {
			return ""
		}
	} else {
		dns := strings.TrimSuffix(host, ".")
		if bracketed || len(dns) > 253 {
			return ""
		}
		for label := range strings.SplitSeq(dns, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return ""
			}
			for i := 0; i < len(label); i++ {
				c := label[i]
				if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return ""
				}
			}
		}
	}

	host = strings.ToLower(host)
	if port != "" {
		return scheme + net.JoinHostPort(host, port)
	}
	if bracketed {
		host = "[" + host + "]"
	}
	return scheme + host
}

// Where an inferred identity comes from.
const (
	IdentitySourceOTel    = ""        // the process's OpenTelemetry settings
	IdentitySourceSystemd = "systemd" // the systemd unit the process runs in, without ".service"
	IdentitySourceJVM     = "jvm"     // spring.application.name on a JVM's command line, else its jar's name without version
	IdentitySourceLabel   = "label"   // the container's Compose or Kubernetes labels (derived by the server)
)

// Inferred says the identity is not the process's own OpenTelemetry one.
func (s *ServiceIdentity) Inferred() bool { return s != nil && s.Source != IdentitySourceOTel }

// Container labels kept besides picus.*: the common conventions naming what a container runs.
const (
	LabelComposeProject = "com.docker.compose.project"
	LabelComposeService = "com.docker.compose.service"
	LabelComposeOneoff  = "com.docker.compose.oneoff"
	LabelKubeName       = "app.kubernetes.io/name"
	LabelKubePartOf     = "app.kubernetes.io/part-of"
	LabelKubeInstance   = "app.kubernetes.io/instance"
	LabelKubeComponent  = "app.kubernetes.io/component"
	LabelApp            = "app"
)

// KeepContainerLabel says whether a container label is reported: a picus.* one or one of the
// conventional labels above. Nothing else of a container's labels leaves the machine.
func KeepContainerLabel(key string) bool {
	switch key {
	case LabelComposeProject, LabelComposeService, LabelComposeOneoff,
		LabelKubeName, LabelKubePartOf, LabelKubeInstance, LabelKubeComponent, LabelApp:
		return true
	}
	return strings.HasPrefix(key, "picus.")
}

// Listener is a socket accepting connections. PID is 0 and Process empty when the Edge may not
// see the owner (another user's socket, without the capabilities to inspect other processes).
// Process is the process name; for a JVM, the main class or jar it runs ("kafka.Kafka").
type Listener struct {
	Protocol string `json:"protocol"` // "tcp" or "udp"
	Address  string `json:"address"`  // bound IP; "0.0.0.0" or "::" for every interface
	Port     uint16 `json:"port"`
	PID      int32  `json:"pid"`
	Process  string `json:"process"`
	// Container is the full id of the socket holder's container, including host-network containers.
	Container string `json:"container,omitempty"`
	// HostNetwork confirms the holder shares the host namespace. Older reports can omit
	// NetScope even on private sockets, so an empty NetScope alone is not proof.
	HostNetwork bool `json:"host_network,omitempty"`
	// NetScope is the network namespace the socket is in: NetScopeHost, or "netns:<inode>" for a
	// namespace of its own, which every container in it shares (the containers of one pod).
	NetScope string `json:"net_scope,omitempty"`
	// Service is the OpenTelemetry identity of the process holding the socket, else one inferred
	// from its systemd unit or JVM command line; nil when it has none or it could not be read.
	Service *ServiceIdentity `json:"service,omitempty"`
}

// Connection is the established TCP connections to one peer, folded per network scope: outbound
// ones by local address, peer address, peer port and local process; inbound ones by local address,
// listening port and peer address. Inbound means a socket of the same scope listens on the local
// port.
//
// Local marks same-host connections such as loopback pairs. Container sockets can be reported
// from their own network namespaces when available.
type Connection struct {
	Inbound    bool   `json:"inbound"`     // the peer connected to one of this machine's listeners
	LocalPort  uint16 `json:"local_port"`  // the listening port when Inbound, else 0
	RemoteAddr string `json:"remote_addr"` // peer IP
	RemotePort uint16 `json:"remote_port"` // the peer's port when outbound, else 0
	PID        int32  `json:"pid"`
	Process    string `json:"process"`
	Count      int    `json:"count"` // how many connections were folded into this entry
	// LocalAddr is this end's IP, or empty if unavailable.
	LocalAddr string `json:"local_addr,omitempty"`
	// NetScope is the network namespace the sockets are in, as in Listener.
	NetScope string `json:"net_scope,omitempty"`
	// Container is the full id of the container the process belongs to, whether the container has
	// a network namespace of its own (NetScope names it) or uses the host's.
	Container string `json:"container,omitempty"`
	// Local: both ends are in this scope of this machine, two loopback addresses or one address
	// talking to itself; RemoteAddr then names no other machine.
	Local bool `json:"local,omitempty"`
	// Service is the OpenTelemetry identity of the process, as in Listener.
	Service *ServiceIdentity `json:"service,omitempty"`
}

// Container is one runtime inventory entry with optional local cgroup readings.
// Unavailable fields are left empty or nil, never guessed.
type Container struct {
	ID      string `json:"id"`      // the runtime's full container id
	Name    string `json:"name"`    // without Docker's leading slash
	Image   string `json:"image"`   // as the runtime names it: a reference, or a digest when it has no tag
	Runtime string `json:"runtime"` // "docker", "podman", "containerd", "cri-o", or what the runtime calls itself
	// State is one of "running", "created", "exited", "paused", "restarting", "dead", "unknown".
	State string `json:"state"`
	// Local cgroup readings. CPUCores is the mean number of cores used between
	// observations; MemoryBytes is current charged memory, including cache.
	// The first CPU sample establishes a baseline and is not a zero reading.
	CPUCores    *float64   `json:"cpu_cores,omitempty"`
	MemoryBytes *uint64    `json:"memory_bytes,omitempty"`
	SampledAt   *time.Time `json:"sampled_at,omitempty"`
	// StartedAt is when the container last started; nil when it never did or the runtime did not say.
	StartedAt *time.Time `json:"started_at"`
	// Ports are the published ports. nil when the runtime does not expose them (CRI); empty when
	// it does and there are none.
	Ports []ContainerPort `json:"ports"`
	// Pod and Namespace name the Kubernetes pod the container belongs to; empty outside Kubernetes.
	Pod       string `json:"pod,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	// Hostname is the host name the runtime gave the container, which its processes report as
	// theirs; empty when it is the short id (the default) or this machine's own name (host network).
	Hostname string `json:"hostname,omitempty"`
	// NetworkMode is how the container is networked, as the runtime says it: Docker's "host",
	// "bridge", "none", "container:<id>" or a network's name; "host" or "pod" for CRI. Empty when
	// the runtime did not say.
	NetworkMode string `json:"network_mode,omitempty"`
	// Networks are the container's addresses per network; for CRI, its pod's.
	Networks []ContainerNetwork `json:"networks,omitempty"`
	// NetScope is the network namespace the container's processes are in, as in Listener; empty
	// for the host's, or when none of its processes could be inspected.
	NetScope string `json:"net_scope,omitempty"`
	// Labels are the container's labels (for CRI also its pod's) that KeepContainerLabel keeps.
	Labels map[string]string `json:"labels,omitempty"`
	// Service is the OpenTelemetry identity of the container's processes, else one inferred from
	// a JVM's command line among them.
	Service *ServiceIdentity `json:"service,omitempty"`
}

// ContainerNetwork is one network a container is attached to.
type ContainerNetwork struct {
	Name    string   `json:"name,omitempty"` // the runtime's network name; empty for CRI
	IP      string   `json:"ip,omitempty"`   // IPv4
	IPv6    string   `json:"ipv6,omitempty"`
	Aliases []string `json:"aliases,omitempty"` // names other containers of the network reach it by
}

// ContainerPort maps a port of the host to a port of the container. HostPort is 0 for a port the
// container exposes without publishing it.
type ContainerPort struct {
	Protocol      string `json:"protocol"` // "tcp", "udp" or "sctp"
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      uint16 `json:"host_port"`
	ContainerPort uint16 `json:"container_port"`
}

// ARPEntry is one resolved neighbor from the kernel's neighbor table.
type ARPEntry struct {
	IP        string `json:"ip"`
	MAC       string `json:"mac"` // lower case, colon separated
	Interface string `json:"interface"`
}

// LLDPNeighbor is what the device at the other end of a cable announced about itself.
type LLDPNeighbor struct {
	LocalInterface string `json:"local_interface"`
	// ChassisIDType and PortIDType are the LLDP subtype names: "mac", "ifname", "ifalias", "ip",
	// "local", "chassis", "port", "agent" or "" when unknown. A "mac" id is lower case, colon separated.
	ChassisID           string   `json:"chassis_id"`
	ChassisIDType       string   `json:"chassis_id_type"`
	PortID              string   `json:"port_id"`
	PortIDType          string   `json:"port_id_type"`
	PortDescription     string   `json:"port_description"`
	SystemName          string   `json:"system_name"`
	SystemDescription   string   `json:"system_description"`
	ManagementAddresses []string `json:"management_addresses"`
}

// SNMPCredential is how to authenticate to a device. Version is "2c" (Community) or "3".
type SNMPCredential struct {
	Version      string `json:"version"`
	Community    string `json:"community,omitempty"`
	Username     string `json:"username,omitempty"`
	AuthProtocol string `json:"auth_protocol,omitempty"` // "", "MD5", "SHA", "SHA224", "SHA256", "SHA384", "SHA512"
	AuthPassword string `json:"auth_password,omitempty"`
	PrivProtocol string `json:"priv_protocol,omitempty"` // "", "DES", "AES", "AES192", "AES256"
	PrivPassword string `json:"priv_password,omitempty"`
}

// SNMPProbeParams asks which addresses answer. A target is an IP, "ip:port", a host name, or a
// CIDR block; blocks expand to at most MaxProbeAddresses addresses over all targets.
type SNMPProbeParams struct {
	Targets       []string       `json:"targets"`
	Credential    SNMPCredential `json:"credential"`
	TimeoutMillis int            `json:"timeout_millis"` // per address; 0 means the Edge's default
}

type SNMPProbeResult struct {
	Responders []SNMPResponder `json:"responders"`
	Probed     int             `json:"probed"`    // addresses tried
	Truncated  bool            `json:"truncated"` // the targets expanded past MaxProbeAddresses
	// Invalid lists targets that could not be parsed, each with the reason.
	Invalid map[string]string `json:"invalid,omitempty"`
}

type SNMPResponder struct {
	Address string `json:"address"` // "ip:port", ready for SNMPWalkProfileParams
	SysName string `json:"sys_name"`
}

// SNMPDevice is the raw tables of one device, already decoded but not interpreted: turning them
// into nodes and links is the server's job. A table the device does not implement is an empty
// list; a table that failed (timeout, error) is nil and named in Missing; a table the profile does
// not read is nil and not named.
// Every table has a row cap, device strings are limited to MaxSNMPStringBytes without splitting
// UTF-8, and the encoded answer fits within MaxSNMPResponseBytes.
type SNMPDevice struct {
	Address     string `json:"address"`
	SysName     string `json:"sys_name"`
	SysDescr    string `json:"sys_descr"`
	SysObjectID string `json:"sys_object_id"`
	SysServices *int   `json:"sys_services"` // nil when the device does not report it
	// Profile is the vendor profile used by snmp.walk_profile.
	Profile string `json:"profile,omitempty"`

	Interfaces []SNMPInterface `json:"interfaces"` // ifTable + ifXTable
	Addresses  []SNMPAddress   `json:"addresses"`  // ipAddrTable

	// LLDP-MIB. LLDPChassisID is the device's own chassis id; when its subtype is a MAC address
	// it is lower case, colon separated.
	LLDPChassisID string             `json:"lldp_chassis_id"`
	LLDPPorts     []SNMPLLDPPort     `json:"lldp_ports"`     // lldpLocPortTable
	LLDPNeighbors []SNMPLLDPNeighbor `json:"lldp_neighbors"` // lldpRemTable + lldpRemManAddrTable
	CDPNeighbors  []SNMPCDPNeighbor  `json:"cdp_neighbors"`  // cdpCacheTable

	BridgePorts []SNMPBridgePort `json:"bridge_ports"` // dot1dBasePortIfIndex
	FDB         []SNMPFDBEntry   `json:"fdb"`          // dot1qTpFdbTable, else dot1dTpFdbTable
	ARP         []SNMPARPEntry   `json:"arp"`          // ipNetToMediaTable

	// Missing maps a table ("interfaces", "addresses", "lldp", "cdp", "bridge", "fdb", "arp") to why it failed.
	Missing map[string]string `json:"missing,omitempty"`
	// Truncated lists capped tables in sorted order, using the same names as Missing.
	Truncated []string `json:"truncated,omitempty"`
}

type SNMPInterface struct {
	Index     int    `json:"index"` // ifIndex
	Name      string `json:"name"`  // ifName, e.g. "Gi0/1"; may be empty on old devices
	Descr     string `json:"descr"` // ifDescr
	Alias     string `json:"alias"` // ifAlias, the operator's description of the port
	Type      int    `json:"type"`  // ifType
	MAC       string `json:"mac"`   // ifPhysAddress, lower case, colon separated; empty when none
	OperUp    *bool  `json:"oper_up"`
	SpeedMbps *int64 `json:"speed_mbps"`
}

type SNMPAddress struct {
	IP      string `json:"ip"`
	IfIndex int    `json:"if_index"`
}

type SNMPLLDPPort struct {
	PortNum    int    `json:"port_num"` // lldpLocPortNum
	PortID     string `json:"port_id"`
	PortIDType string `json:"port_id_type"` // as in LLDPNeighbor
	PortDescr  string `json:"port_descr"`
}

type SNMPLLDPNeighbor struct {
	LocalPortNum        int      `json:"local_port_num"` // lldpRemLocalPortNum
	ChassisID           string   `json:"chassis_id"`
	ChassisIDType       string   `json:"chassis_id_type"`
	PortID              string   `json:"port_id"`
	PortIDType          string   `json:"port_id_type"`
	PortDescr           string   `json:"port_descr"`
	SysName             string   `json:"sys_name"`
	SysDescr            string   `json:"sys_descr"`
	ManagementAddresses []string `json:"management_addresses"`
}

type SNMPCDPNeighbor struct {
	IfIndex    int    `json:"if_index"`    // cdpCacheIfIndex
	DeviceID   string `json:"device_id"`   // usually the neighbor's host name
	DevicePort string `json:"device_port"` // the neighbor's port
	Platform   string `json:"platform"`
	Address    string `json:"address"` // the neighbor's IP, empty when not an IPv4 / IPv6 address
}

type SNMPBridgePort struct {
	Port    int `json:"port"` // dot1dBasePort
	IfIndex int `json:"if_index"`
}

type SNMPFDBEntry struct {
	MAC  string `json:"mac"`
	Port int    `json:"port"` // bridge port number, see SNMPBridgePort
	VLAN int    `json:"vlan"` // 0 when read from the VLAN-unaware table
}

type SNMPARPEntry struct {
	IP      string `json:"ip"`
	MAC     string `json:"mac"`
	IfIndex int    `json:"if_index"`
}

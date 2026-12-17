// Package discover turns what each source reports into one common shape, an Observation: the
// nodes and directed edges that source saw. It is pure: no database, no network, no clock. Package
// topology stores observations, merges nodes seen by several sources into one, and judges staleness.
//
// One file per source: traces.go (the Tempo service graph), devices.go (machines running an Edge),
// host.go (what an Edge sees of its own network), snmp.go (network devices walked over SNMP),
// kube.go (the nodes and workloads of a Kubernetes cluster), metrics.go (exporter and scrape relations).
package discover

// Kind is what a node is.
type Kind string

const (
	KindApplication   Kind = "application"    // 应用：一组服务，来自 service.namespace
	KindService       Kind = "service"        // 服务
	KindWorkload      Kind = "workload"       // 工作负载：Deployment、StatefulSet、DaemonSet、Job、CronJob
	KindMiddleware    Kind = "middleware"     // 中间件与集群：数据库、缓存、消息队列
	KindCluster       Kind = "cluster"        // Kubernetes 集群
	KindHost          Kind = "host"           // 主机
	KindContainer     Kind = "container"      // 容器
	KindProcess       Kind = "process"        // 进程：由连接证据发现、未被识别成中间件的主机进程
	KindNetworkDevice Kind = "network_device" // 网络设备：交换机、路由器、防火墙
	KindInterface     Kind = "interface"      // 接口：网络设备或主机的一个端口
	KindExternal      Kind = "external"       // 外部依赖：不归我们管的对端
)

// EdgeAPMSelectors holds the raw series identities before a trace edge is folded.
const EdgeAPMSelectors = "apm_selectors"

// EdgeTCPRemotes holds the remote sockets observed on an outgoing TCP edge.
const EdgeTCPRemotes = "tcp_remotes"

// EdgeCandidate marks a possible backend without observed traffic on this edge.
const EdgeCandidate = "candidate"

// EdgeTCPServerPeers holds peer IPs confirmed at both ends of a host listener.
// Each is encoded as peer-IP:listener-port.
const EdgeTCPServerPeers = "tcp_server_peers"

// Kinds lists every kind, in the order the console's layers show them.
var Kinds = []Kind{KindApplication, KindService, KindWorkload, KindMiddleware, KindExternal, KindCluster, KindHost, KindContainer, KindProcess, KindNetworkDevice, KindInterface}

// Relation is what a directed edge From -> To means.
type Relation string

const (
	RunsOn    Relation = "runs_on"    // 运行于：From 运行在 To 上（服务 -> 主机，中间件 -> 主机）
	BelongsTo Relation = "belongs_to" // 属于：From 是 To 的一部分（服务 -> 应用，接口 -> 设备）
	Connects  Relation = "connects"   // 网络连接：From 与 To 之间有链路或连接；物理链路没有方向，方向只记录谁报告的
	Calls     Relation = "calls"      // 调用：服务 From 调用服务 To
	DependsOn Relation = "depends_on" // 依赖：From 依赖 To（服务 -> 中间件 / 外部依赖）
	TalksTo   Relation = "talks_to"   // 通信：From 的进程通过 TCP 主动连接 To，影响面同 depends_on
	Monitors  Relation = "monitors"   // 采集：From 抓取或探测 To，默认隐藏，不进影响面和故障融合
)

var Relations = []Relation{RunsOn, BelongsTo, Connects, Calls, DependsOn, TalksTo, Monitors}

// Source is where an observation came from.
type Source string

const (
	SourceTraces  Source = "traces"  // 调用链服务图
	SourceDevices Source = "devices" // 设备清单（装了 Edge 的机器）
	SourceEdge    Source = "edge"    // Edge 上报：监听端口、连接、ARP、LLDP
	SourceSNMP    Source = "snmp"    // SNMP：接口表、LLDP / CDP 邻居、桥转发表
	SourceKube    Source = "kube"    // Kubernetes 集群：节点与工作负载
	SourceManual  Source = "manual"  // 手工录入
	SourceMetrics Source = "metrics" // Prometheus 指标：exporter 报告的主从、哨兵、集群成员，以及抓取目标
)

// AliasType names an identity a machine can be recognized by across sources.
type AliasType string

const (
	AliasMAC      AliasType = "mac"      // lower case, colon separated
	AliasIP       AliasType = "ip"       // canonical text form
	AliasHostname AliasType = "hostname" // lower case, as reported (not forced to a short or fully qualified form)
)

// Alias is one identity of a machine (a host or a network device). The store merges two machine
// nodes that share a MAC; a host name or an IP alone only attaches to a node that is otherwise
// unknown (see package topology).
type Alias struct {
	Type  AliasType `json:"type"`
	Value string    `json:"value"`
}

// Node is a node as one source saw it.
//
// Identity, in the order the store applies it:
//   - Owner set: the node lives inside another node (an interface of a device, a middleware
//     instance found on a host) and is identified by (owner, Kind, Key).
//   - Key set: the source owns a stable identity for it, unique within Kind:
//     "device:<id>" for a machine running an Edge, "kube:<cluster id>/node/<name>" for a
//     Kubernetes node, "<namespace>/<environment>/<name>" for a service.
//   - otherwise Aliases identify a machine.
//
// A node needs at least one of the three.
type Node struct {
	// Ref names the node inside this Observation only; edges and Owner refer to it.
	Ref     string
	Kind    Kind
	Key     string
	Owner   string // Ref of the owning node, or ""
	Name    string
	Aliases []Alias
	// Attrs are the source's facts about the node (subtype, addresses, sysDescr, ...). They are
	// merged into the stored node key by key; a later observation replaces the keys it sets.
	Attrs map[string]any
	// Weak marks a node this source only heard about from another node's report: an LLDP neighbor,
	// a MAC behind a switch port, the host a trace names. A weak observation may create the node
	// but never renames an existing one nor changes its kind.
	Weak bool
	// Strict marks a machine whose aliases identify it only together, as a Kubernetes node's: a
	// host name or an address alone is reused across clusters and networks. It joins a stored host
	// only when that host holds an alias of every type it carries (two types at least), and is
	// stored under Key otherwise. Its aliases are never recorded, so no other observation finds or
	// takes over a node by them.
	Strict bool
}

// Edge is a directed relation between two nodes of the same Observation, by Ref.
type Edge struct {
	From     string
	To       string
	Relation Relation
	// Detail says how the edge is known: "via" ("lldp", "cdp", "fdb", "tcp", "listen", "trace", ...),
	// "reporter" (the device or Edge that reported it), port names, call rates.
	Detail map[string]any
	// Traffic means this observation saw a call or connection on the edge; it advances last_traffic_at.
	Traffic bool
}

// Observation is everything one source saw in one run. Missing nodes and edges keep their last
// sighting during apply, except superseded instances and short-lived ephemeral listeners; other
// missing objects go stale before retention can prune them.
type Observation struct {
	Source Source
	// Reporter is who looked: an Edge's device name, an SNMP profile's name; "" for a source with one vantage point.
	Reporter string
	Nodes    []Node
	Edges    []Edge
	// Notes are things the source wants a person to know (a truncated table, an unreadable section).
	Notes []Note
}

// Note is something the source wants a person to know, as a stable code plus parameters; the console words it.
//
//	section_missing       section (listeners, connections, arp, lldp), reason (the Edge's code), detail
//	section_truncated     section, dropped
//	component_label_unknown  component, role, container
//	unrecognized_listeners   count
//	public_peers_skipped  count
//	links_ambiguous       count
//	metrics_unmatched     count
//	placement_ambiguous  count
//	neighbor_unidentified protocol (lldp, cdp), count, device (SNMP only: the device's name)
//	table_missing         device, table (interfaces, addresses, lldp, cdp, bridge, fdb, arp), detail
//	table_truncated       device, table
//	identity_conflict     alias_type, alias_value, node, kept
//	kube_truncated        (none): the cluster holds more objects than were read
//	kube_orphan_pods      count: pods no workload owns, left out of the graph
//	retry_later           reason (edge_busy): this round was skipped, the last result stands
type Note struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// Well-known Attrs keys. Sources use these names so the console can show them uniformly.
const (
	AttrSubtype     = "subtype"      // "mysql", "redis", "kafka", "switch", "router", "firewall", ...
	AttrNamespace   = "namespace"    // service.namespace of a service; the Kubernetes namespace of a container
	AttrEnvironment = "environment"  // deployment.environment of a service
	AttrLastSpanAt  = "last_span_at" // when this service last had a span, RFC 3339
	AttrActiveSince = "active_since" // when this service's current active period began, RFC 3339
	AttrEntry       = "entry"        // bool: a service users or a traffic source call directly (see FromServiceGraph)
	AttrDeviceID    = "device_id"    // id in package devices, on a host running an Edge
	AttrIPs         = "ips"          // []string
	AttrMACs        = "macs"         // []string
	AttrDescription = "description"  // sysDescr, platform, or a person's note
	AttrAddress     = "address"      // management address ("ip:port") of an SNMP device, "ip:port" of a middleware instance
	AttrDiscovered  = "discovered"   // true on a machine nobody manages: found only through others' reports

	// On a middleware node found from traces: the server.address and server.port its calls carried, which
	// are part of its identity ([]{"address", "port"} with at most one entry, as Tempo reported it), and
	// whether its calls carried no address.
	// Set in full by every traces run.
	AttrPeerEndpoints = "peer_endpoints"
	// AttrSeriesEnvironment is the client_deployment_environment the service graph series of those
	// calls carry, "" when any does not: what a metrics query can filter them by.
	AttrSeriesEnvironment = "series_environment"
	AttrPeerUnaddressed   = "peer_unaddressed"

	AttrKubeClusterID  = "kube_cluster_id" // id in package kube, on a cluster and its workloads
	AttrKubeCluster    = "kube_cluster"    // the cluster's name, on a workload
	AttrKubeNamespace  = "kube_namespace"  // the Kubernetes namespace of a workload
	AttrKubeReady      = "kube_ready"      // bool: the Kubernetes node's Ready condition, on a host
	AttrWorkloadStatus = "workload_status" // healthy, degraded, down, idle; Job and CronJob states (see package kube)

	// On a middleware instance found from Edge sockets.
	AttrIdentity    = "identity"     // label, process, image or exporter
	AttrProtocol    = "protocol"     // main socket protocol
	AttrPort        = "port"         // main port as the process listens
	AttrPortUses    = "port_uses"    // declared uses of observed listening ports, keyed by port number
	AttrScope       = "scope"        // ScopeHost or ScopeContainer
	AttrListenPorts = "listen_ports" // main protocol's reachable ports (published ports for host scope)
	// For a container instance, the runtime id and name and the actual ports in the main protocol.
	AttrContainerID    = "container_id"
	AttrContainerName  = "container_name"
	AttrContainerPorts = "container_ports"
	// On an entry of a host's "listeners": what the socket's process was recognized as (Role*), the
	// middleware subtype for RoleMiddleware, the middleware it monitors for RoleCollector, and the
	// best candidate for RoleUnidentified.
	AttrRole      = "role"
	AttrMonitors  = "monitors"
	AttrCandidate = "candidate"
	AttrProcess   = "process" // observed process name on a process endpoint or middleware instance

	AttrUnrecognizedListeners = "unrecognized_listeners" // up to 50 process, ports, container and optional image records
	AttrUnrecognizedDropped   = "unrecognized_dropped"   // additional process groups omitted

	AttrListenersMissing    = "listeners_missing" // bool: this observation could not read the listening sockets
	AttrListenersIncomplete = "listeners_incomplete"
	AttrContainerListeners  = "container_listeners" // TCP ports seen in private namespaces by container id
	AttrListenerService     = "listener_service"
	AttrServiceListeners    = "service_listeners"
	AttrServiceProcesses    = "service_processes"
	AttrListenersTruncated  = "listeners_truncated" // bool: the listening sockets were capped

	// AttrIdentitySource is how an Edge knows a service it places: "otel" (the process's own
	// OpenTelemetry identity), "declared" (a picus.service label), or inferred: "label" (Compose or
	// Kubernetes labels), "jvm" or "systemd" (edgeproto.IdentitySource*).
	AttrIdentitySource = "identity_source"

	// On a host running an Edge: {"state": Containers*, then "count" and "dropped" when collected,
	// "reason" and "detail" otherwise}.
	AttrContainers = "containers"

	// AttrImage is the runtime image on a container or a middleware instance inside it.
	AttrImage = "image"

	// On a container, as its runtime reports them.
	AttrContainerState    = "state"      // running, created, exited, paused, restarting, dead, unknown
	AttrRuntime           = "runtime"    // docker, podman, containerd, cri-o, ...
	AttrStartedAt         = "started_at" // RFC 3339; absent when the container never started or the runtime did not say
	AttrNetworks          = "networks"   // network name, addresses and aliases as reported by the runtime.
	AttrPorts             = "ports"      // published ports; absent when the runtime does not expose them
	AttrPod               = "pod"        // the Kubernetes pod, "" outside Kubernetes
	AttrContainerHostname = "hostname"   // the host name the runtime gave a container when it is its own (edgeproto.Container.Hostname)
)

// Scope values describe which network can reach a middleware instance.
const (
	ScopeHost      = "host"
	ScopeContainer = "container"
)

// Package discover turns what each source reports into one common shape, an Observation: the
// nodes and directed edges that source saw. It is pure: no database, no network, no clock. Package
// topology stores observations, merges nodes seen by several sources into one, and judges staleness.
//
// One file per source: traces.go (the Tempo service graph), devices.go (machines running an Edge),
// host.go (what an Edge sees of its own network), snmp.go (network devices walked over SNMP).
package discover

// Kind is what a node is.
type Kind string

const (
	KindApplication   Kind = "application"    // 应用：一组服务，来自 service.namespace
	KindService       Kind = "service"        // 服务
	KindMiddleware    Kind = "middleware"     // 中间件与集群：数据库、缓存、消息队列
	KindHost          Kind = "host"           // 主机
	KindContainer     Kind = "container"      // 容器
	KindNetworkDevice Kind = "network_device" // 网络设备：交换机、路由器、防火墙
	KindInterface     Kind = "interface"      // 接口：网络设备或主机的一个端口
	KindExternal      Kind = "external"       // 外部依赖：不归我们管的对端
)

// Kinds lists every kind, in the order the console's layers show them.
var Kinds = []Kind{KindApplication, KindService, KindMiddleware, KindExternal, KindHost, KindContainer, KindNetworkDevice, KindInterface}

// Relation is what a directed edge From -> To means.
type Relation string

const (
	RunsOn    Relation = "runs_on"    // 运行于：From 运行在 To 上（服务 -> 主机，中间件 -> 主机）
	BelongsTo Relation = "belongs_to" // 属于：From 是 To 的一部分（服务 -> 应用，接口 -> 设备）
	Connects  Relation = "connects"   // 网络连接：From 与 To 之间有链路或连接；物理链路没有方向，方向只记录谁报告的
	Calls     Relation = "calls"      // 调用：服务 From 调用服务 To
	DependsOn Relation = "depends_on" // 依赖：From 依赖 To（服务 -> 中间件 / 外部依赖）
)

var Relations = []Relation{RunsOn, BelongsTo, Connects, Calls, DependsOn}

// Source is where an observation came from.
type Source string

const (
	SourceTraces  Source = "traces"  // 调用链服务图
	SourceDevices Source = "devices" // 设备清单（装了 Edge 的机器）
	SourceEdge    Source = "edge"    // Edge 上报：监听端口、连接、ARP、LLDP
	SourceSNMP    Source = "snmp"    // SNMP：接口表、LLDP / CDP 邻居、桥转发表
	SourceManual  Source = "manual"  // 手工录入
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
//     "device:<id>" for a machine running an Edge, "<namespace>/<environment>/<name>" for a service.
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
}

// Edge is a directed relation between two nodes of the same Observation, by Ref.
type Edge struct {
	From     string
	To       string
	Relation Relation
	// Detail says how the edge is known: "via" ("lldp", "cdp", "fdb", "tcp", "listen", "trace", ...),
	// "reporter" (the device or Edge that reported it), port names, call rates.
	Detail map[string]any
}

// Address is one IP-to-MAC pairing somebody resolved (an ARP entry). The store keeps them so a
// MAC seen on a switch port can be tied to an IP, and through that to a known machine.
type Address struct {
	IP  string
	MAC string
}

// Observation is everything one source saw in one run. An edge or node that is absent is not
// deleted by the store: it simply is not seen again, and goes stale with time.
type Observation struct {
	Source Source
	// Reporter is who looked: an Edge's device name, an SNMP profile's name; "" for a source with one vantage point.
	Reporter  string
	Nodes     []Node
	Edges     []Edge
	Addresses []Address
	// Notes are things the source wants a person to know (a truncated table, an unreadable section).
	Notes []Note
}

// Note is something the source wants a person to know, as a stable code plus parameters; the console words it.
//
//	section_missing       section (listeners, connections, arp, lldp), reason (the Edge's code), detail
//	section_truncated     section, dropped
//	public_peers_skipped  count
//	neighbor_unidentified protocol (lldp, cdp), count, device (SNMP only: the device's name)
//	table_missing         device, table (interfaces, addresses, lldp, cdp, bridge, fdb, arp), detail
//	fdb_truncated         device, limit
type Note struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// Well-known Attrs keys. Sources use these names so the console can show them uniformly.
const (
	AttrSubtype     = "subtype"     // "mysql", "redis", "kafka", "switch", "router", "firewall", ...
	AttrNamespace   = "namespace"   // service.namespace of a service
	AttrEnvironment = "environment" // deployment.environment of a service
	AttrDeviceID    = "device_id"   // id in package devices, on a host running an Edge
	AttrIPs         = "ips"         // []string
	AttrMACs        = "macs"        // []string
	AttrDescription = "description" // sysDescr, platform, or a person's note
	AttrAddress     = "address"     // management address ("ip:port") of an SNMP device, "ip:port" of a middleware instance
	AttrDiscovered  = "discovered"  // true on a machine nobody manages: found only through others' reports
)

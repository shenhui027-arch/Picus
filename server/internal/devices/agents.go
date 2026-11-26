package devices

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
)

// # One machine, several Edges
//
// A device is one machine. Each Edge connected to it is an agent (table edge_agents): usually one,
// two when the machine runs both the host Edge and the Kubernetes DaemonSet Edge. The work on the
// machine is split into capabilities, and each capability is routed to exactly one agent, the way a
// node agent and a cluster agent split a node between them:
//
//   - host layer (CapabilityHost, CapabilityTerminal, CapabilityAction, CapabilitySkill): the host
//     Edge when the device has one, otherwise the DaemonSet Edge does it all;
//   - cluster layer (CapabilityContainers, CapabilityKube): the DaemonSet Edge when the device has
//     one, otherwise the host Edge.
//
// The assignment depends on which agents the device has, not on which are online: a terminal never
// silently opens inside the DaemonSet's container because the host Edge is down. Only read-only
// collection falls back to another live agent while its owner is offline (readOnlyFallback).
// Every other package keeps addressing the device; Module.Call, OpenTerminal and OpenFile pick the
// agent.

// Capability is one share of the work on a machine, routed to one of its agents.
type Capability string

const (
	// CapabilityHost is host collection: topology (listeners, connections, ARP, LLDP, RTT),
	// inspections, restart records, host security, disk usage, TCP_INFO, SNMP from this machine.
	CapabilityHost Capability = "host"
	// CapabilityTerminal is terminal sessions and file transfers.
	CapabilityTerminal Capability = "terminal"
	// CapabilityAction is approved host actions and managed file writes.
	CapabilityAction Capability = "action"
	// CapabilitySkill is skill tools that name no container (and no connection only another agent has).
	CapabilitySkill Capability = "skill"
	// CapabilityContainers is the container runtime: the containers section of topology and skill
	// tools run inside a container.
	CapabilityContainers Capability = "containers"
	// CapabilityKube is the read-only Kubernetes API forwarding (kube.get).
	CapabilityKube Capability = "kube"
)

// hostLayer and clusterLayer are the capabilities in console order.
var (
	hostLayer    = []Capability{CapabilityHost, CapabilityTerminal, CapabilityAction, CapabilitySkill}
	clusterLayer = []Capability{CapabilityContainers, CapabilityKube}
)

// methodCapability maps every request method and stream-opening frame type (edgeproto.FeatureOf)
// to the capability that carries it. A method missing here is host-layer.
var methodCapability = map[string]Capability{
	edgeproto.MethodTopologyObserve: CapabilityHost, // containers section: see Module.observe
	edgeproto.MethodSNMPProbe:       CapabilityHost,
	edgeproto.MethodSNMPWalkProfile: CapabilityHost,
	edgeproto.MethodInspectRun:      CapabilityHost,
	edgeproto.MethodRestartsList:    CapabilityHost,
	edgeproto.MethodSecurityScan:    CapabilityHost,
	edgeproto.MethodTCPInfo:         CapabilityHost,
	edgeproto.MethodTCPInfoLocal:    CapabilityHost,
	edgeproto.MethodDiskUsage:       CapabilityHost,
	edgeproto.MethodActionRun:       CapabilityAction,
	edgeproto.MethodManagedWrite:    CapabilityAction,
	edgeproto.TypeTermOpen:          CapabilityTerminal,
	edgeproto.TypeFileOpen:          CapabilityTerminal,
	edgeproto.MethodSkillToolRun:    CapabilitySkill, // refined by routeHint
	edgeproto.MethodKubeGet:         CapabilityKube,
	edgeproto.MethodPing:            CapabilityHost,
}

// readOnlyFallback are the methods that may go to another live agent of the device while the
// capability's owner is offline: they only read what both Edges see the same way (hostPID and
// hostNetwork give the DaemonSet the node's processes and sockets). restarts.list is not here:
// its cursor (Epoch, Seq) belongs to one Edge process, and alternating would replay records.
var readOnlyFallback = map[string]bool{
	edgeproto.MethodTopologyObserve: true,
	edgeproto.MethodInspectRun:      true,
	edgeproto.MethodDiskUsage:       true,
	edgeproto.MethodTCPInfo:         true,
	edgeproto.MethodTCPInfoLocal:    true,
	edgeproto.MethodSNMPProbe:       true,
	edgeproto.MethodSNMPWalkProfile: true,
	edgeproto.MethodPing:            true,
}

// Agent is one Edge of a device as the console shows it.
type Agent struct {
	ID           int64        `json:"id"`
	Runtime      string       `json:"runtime"` // "host", "k8s" or "unknown"
	Status       string       `json:"status"`  // "online" or "offline"
	Hostname     string       `json:"hostname"`
	EdgeVersion  string       `json:"edge_version"`
	EdgeLink     *Link        `json:"edge_link,omitempty"`
	Capabilities []Capability `json:"capabilities"` // what the platform routes to this Edge, hostLayer then clusterLayer order
	EnrolledAt   time.Time    `json:"enrolled_at"`
	LastSeenAt   *time.Time   `json:"last_seen_at"`
}

// agentRow is an agent as stored.
type agentRow struct {
	ID           int64
	DeviceID     int64
	Runtime      string
	MachineID    string
	BootID       string
	Hostname     string
	Facts        edgeproto.HostFacts
	Metrics      *edgeproto.Metrics
	EdgeVersion  string
	Capabilities []Capability
	MergeBlocked bool
	EnrolledAt   time.Time
	LastSeenAt   *time.Time
	// Online is decided by the database clock, like row.Online.
	Online bool
}

// agentRuntime is the runtime column for what an Edge reported.
func agentRuntime(facts edgeproto.HostFacts) string { return reportedRuntime(facts) }

// assignCapabilities decides which agent of one device owns each capability. agents are the
// device's agents in any order; the result names an agent for every capability when agents is not
// empty, and is empty otherwise.
func assignCapabilities(agents []agentRow) map[Capability]int64 {
	// TODO(codex): 按下面的规则实现，结果只取决于 agents 的内容（与顺序无关、与在线与否无关）：
	//  1. 主机层 hostLayer 的四项：有 runtime=host 的 agent 就给它；有多个 host agent（重装后旧的还在）
	//     取 LastSeenAt 最新的，相同再取 ID 大的；没有 host agent 时给 k8s agent（同样取最新）；
	//     都没有（只有 unknown）给最新的那个。
	//  2. CapabilityContainers：先找 Facts.Containers.Enabled 的 k8s agent，再找 Enabled 的 host agent，
	//     都没有则给 k8s agent（让「未开启容器采集」的原因从它报出来），再没有给主机层的属主。
	//  3. CapabilityKube：先找 Facts.KubeAPI 非空的 k8s agent，再找非空的 host agent，都没有则同 2 的兜底。
	//  4. 只有一个 agent 时全部给它（单 Edge 设备行为与今天一致）。
	// 调用方：refreshDevice 把结果写回 edge_agents.capabilities；pickAgent 每次路由时重算。
	_ = hostLayer
	_ = clusterLayer
	out := map[Capability]int64{}
	if len(agents) == 0 {
		return out
	}
	for _, c := range append(append([]Capability{}, hostLayer...), clusterLayer...) {
		out[c] = agents[0].ID
	}
	return out
}

// routeHint is what a request says beyond its method that changes which agent should take it.
type routeHint struct {
	Connection string // skilltool.run: the named connection
	Container  string // skilltool.run: run inside this container
}

// hintOf reads the routing hint out of a request's params; params is what the caller passed to Call.
func hintOf(method string, params any) routeHint {
	// TODO(codex): 只有 edgeproto.MethodSkillToolRun 有提示：params 可能是 edgeproto.SkillToolRunParams、
	// 它的指针或 json.RawMessage（调用方不统一，按这三种取 Connection 与 Container）；其余方法返回零值。
	// 解不出来时返回零值，不报错（路由退回方法的默认能力）。
	_ = json.RawMessage(nil)
	return routeHint{}
}

// capabilityOf is the capability a request needs.
func capabilityOf(method string, hint routeHint) Capability {
	// TODO(codex): hint.Container 非空 -> CapabilityContainers；否则查 methodCapability，查不到 -> CapabilityHost。
	// hint.Connection 不在这里处理（要看各 agent 登记的连接，见 pickAgent）。
	if c, ok := methodCapability[method]; ok {
		return c
	}
	return CapabilityHost
}

// pickAgent chooses the agent of one device that takes a request. live reports which agents have
// an open tunnel. It returns ErrNotFound when the device has no agent.
func pickAgent(agents []agentRow, live map[int64]bool, method string, hint routeHint) (int64, error) {
	// TODO(codex): 规则：
	//  1. len(agents)==0 -> ErrNotFound；只有一个 -> 直接返回它（不论在线与否，错误由 hub.call 给出）。
	//  2. assign := assignCapabilities(agents)；owner := assign[capabilityOf(method, hint)]。
	//  3. skilltool.run 且 hint.Connection 非空、hint.Container 为空：在 Facts.SkillTools.Connections
	//     里登记了这个名字的 agent 中选——只有一个就选它；多个时取主机层属主（若在其中），否则取最新的；
	//     一个都没有就用 owner（让 Edge 报「没有这个连接」）。
	//  4. owner 在线 -> owner。owner 离线且 readOnlyFallback[method]：在其余在线 agent 中选
	//     （优先与 owner 同层的属主，再取 LastSeenAt 最新），有则返回；没有仍返回 owner。
	//  5. 其余情况返回 owner：终端、动作、托管写入、技能、重启记录绝不改投，离线时由 hub 报 ErrNotConnected。
	_ = live
	if len(agents) == 0 {
		return 0, ErrNotFound
	}
	return assignCapabilities(agents)[capabilityOf(method, hint)], nil
}

// mergeFacts builds the machine's facts, the device's facts column every other package reads, from
// its agents' reports and the capability assignment.
func mergeFacts(agents []agentRow, assign map[Capability]int64) edgeproto.HostFacts {
	// TODO(codex): 规则（agents 为空返回零值）：
	//  - 基础（Hostname、OS、Platform*、Kernel、Arch、CPU、Memory、BootTime、Disks、Interfaces、
	//    MachineID、BootID、Host、Capabilities）取主机层属主 assign[CapabilityHost] 的上报；
	//    EdgeRuntime 也取它的（设备的「主运行形态」）。
	//  - 授权按能力取属主的：Scope、Managed 取 assign[CapabilityAction]；Terminal 取 assign[CapabilityTerminal]；
	//    Containers 取 assign[CapabilityContainers]；KubeAPI 取 assign[CapabilityKube]。
	//    这样 terminal/actions/managed/kube 等包读 Device.Facts 得到的就是实际会执行那一方的授权。
	//  - SkillTools：以 assign[CapabilitySkill] 的为底，Connections 与 LocalComponents 并上其他 agent 的
	//    （按 Name 去重，同名保留技能属主的）；Enabled/Scripts/BuiltinScriptHashes 取技能属主的。
	//  - 不修改 agents 里的切片（深拷贝要并的那几个切片）。
	if len(agents) == 0 {
		return edgeproto.HostFacts{}
	}
	return agents[0].Facts
}

// presentAgents builds the console view of a device's agents, host layer owner first.
func (m *Module) presentAgents(agents []agentRow) []Agent {
	// TODO(codex): 每个 agent 一项：Status 由 Online 与 hub 是否有会话共同决定（同 row.Online 的口径）；
	// EdgeLink 取 m.hub.link(agent.ID)；Capabilities 取 assignCapabilities 的结果（按 hostLayer、clusterLayer
	// 顺序列出，空切片不为 nil）。排序：主机层属主在前，其余按 runtime（host、k8s、unknown）再按 ID。
	out := make([]Agent, 0, len(agents))
	for _, a := range agents {
		status := "offline"
		if a.Online {
			status = "online"
		}
		item := Agent{ID: a.ID, Runtime: a.Runtime, Status: status, Hostname: a.Hostname, EdgeVersion: a.EdgeVersion,
			Capabilities: []Capability{}, EnrolledAt: a.EnrolledAt, LastSeenAt: a.LastSeenAt}
		if link, ok := m.hub.link(a.ID); ok {
			item.EdgeLink = &link
		}
		out = append(out, item)
	}
	return out
}

// route picks the agent of a device for a request.
func (m *Module) route(ctx context.Context, deviceID int64, method string, params any) (int64, error) {
	byDevice, err := m.store.agentsOf(ctx, deviceID)
	if err != nil {
		return 0, err
	}
	agents := byDevice[deviceID]
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	return pickAgent(agents, m.hub.liveAgents(ids), method, hintOf(method, params))
}

// agentFor is route for the call paths: a device without agents is not connected.
func (m *Module) agentFor(ctx context.Context, deviceID int64, method string, params any) (int64, error) {
	agentID, err := m.route(ctx, deviceID, method, params)
	if errors.Is(err, ErrNotFound) {
		return 0, ErrNotConnected
	}
	return agentID, err
}

// observe answers topology.observe for a device. When the device's containers are routed to
// another agent than its host collection, both are asked and the containers section of the
// cluster agent's answer replaces the host agent's.
func (m *Module) observe(ctx context.Context, deviceID int64) (json.RawMessage, error) {
	// TODO(codex): 规则：
	//  - agents := store.agentsOf；assign := assignCapabilities；hostAgent := pickAgent(..., MethodTopologyObserve, {})。
	//  - 若 assign[CapabilityContainers] == hostAgent，或容器属主没有在线会话：只问 hostAgent，原样返回。
	//  - 否则并发问两个（同一个 ctx），解成 edgeproto.HostObservation：用容器属主答案的 Containers、
	//    Missing["containers"]、Truncated["containers"]、Incomplete 中容器相关项替换主机答案的对应项；
	//    容器属主失败时保留主机答案并把 Missing["containers"] 置为 edgeproto.MissingReadFailed + ": " + 错误。
	//    主机侧失败时返回主机侧的错误（与单 Edge 行为一致）。
	//  - 合并后重新编码；不超过 edgeproto.MaxObservationBytes（超过时按 Edge 的做法从容器尾部丢弃并计入 Truncated）。
	agentID, err := m.agentFor(ctx, deviceID, edgeproto.MethodTopologyObserve, nil)
	if err != nil {
		return nil, err
	}
	return m.hub.call(ctx, agentID, edgeproto.MethodTopologyObserve, nil)
}

// agentsOf returns the agents of the given devices, keyed by device.
func (s *store) agentsOf(ctx context.Context, deviceIDs ...int64) (map[int64][]agentRow, error) {
	// TODO(codex): 一条查询取 edge_agents WHERE device_id = ANY($1)，在线口径与 rowColumns 相同
	// （last_seen_at > now() - OfflineAfter，用数据库时钟）；facts/metrics 解 JSON（坏数据当空，不报错）；
	// capabilities 转 []Capability。deviceIDs 为空时取全部（列表页一次取全）。
	_ = pgx.ErrNoRows
	out := map[int64][]agentRow{}
	for _, id := range deviceIDs {
		out[id] = []agentRow{{ID: id, DeviceID: id, Runtime: "unknown", Online: true}}
	}
	return out, nil
}

// agentExists reports whether the agent is still enrolled.
func (s *store) agentExists(ctx context.Context, agentID int64) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM edge_agents WHERE id = $1)`, agentID).Scan(&found)
	return found, err
}

// deviceOfAgent returns the device an agent is part of now; ErrNotFound when it was removed.
func (s *store) deviceOfAgent(ctx context.Context, agentID int64) (int64, error) {
	// TODO(codex): SELECT device_id FROM edge_agents WHERE id = $1；无行 -> ErrNotFound。
	return agentID, nil
}

// saveAgentHello records an agent's hello, and the device's online event when it is the device's
// first live agent.
func (s *store) saveAgentHello(ctx context.Context, agentID int64, hello edgeproto.Hello) error {
	// TODO(codex): 在一个事务里：UPDATE edge_agents SET edge_version, last_seen_at = now() WHERE id（无行 -> ErrNotFound）；
	// 设备的 last_seen_at = now()、edge_version 取主机层属主的（refreshDevice）；device_events 的 online 规则同旧
	// saveHello（设备级，最近一条 online/offline 不是 online 才写）。写完删掉旧的 saveHello。
	return s.saveHello(ctx, agentID, hello)
}

// saveAgentFacts stores an agent's facts and refreshes the device's merged facts. identityChanged
// is true when the agent reported a machine ID or boot ID different from the stored ones, and the
// caller then runs reconcileAgent.
func (s *store) saveAgentFacts(ctx context.Context, agentID int64, facts edgeproto.HostFacts) (identityChanged bool, err error) {
	// TODO(codex): 在一个事务里（SELECT ... FOR UPDATE 锁 agent 行）：
	//  - 先 cleanMachineIdentity(&facts)；写 edge_agents 的 facts、runtime、machine_id、boot_id、hostname、last_seen_at；
	//  - identityChanged = 新的 machine_id 非空且与旧值不同，或 boot_id 与旧值不同（旧值为空也算）；
	//  - 授权变化（changedGrants）的 scope 事件逻辑从旧 saveFacts 搬过来，比较对象改为「设备合并后的
	//    facts 前后」，事件仍记在设备上（agent_id 填这次上报的 agent）；
	//  - 最后 refreshDevice(tx, deviceID)。写完删掉旧的 saveFacts。
	return false, s.saveFacts(ctx, agentID, facts)
}

// saveAgentMetrics stores an agent's heartbeat; the device shows its host layer owner's figures.
func (s *store) saveAgentMetrics(ctx context.Context, agentID int64, metrics edgeproto.Metrics) error {
	// TODO(codex): UPDATE edge_agents SET metrics, last_seen_at；设备的 last_seen_at = greatest(旧值, now())；
	// 该 agent 是主机层属主（edge_agents.capabilities 含 'host'），或属主离线而它在线时，才把 metrics 写到 devices。
	// 一条心跳最多两条 UPDATE，不开事务也可（顺序：agent 再 device）。无行 -> ErrNotFound。写完删掉旧的 saveMetrics。
	return s.saveMetrics(ctx, agentID, metrics)
}

// touchAgent marks an agent and its device as heard from now.
func (s *store) touchAgent(ctx context.Context, agentID int64) error {
	// TODO(codex): 一条语句同时更新 edge_agents.last_seen_at 与所属 devices.last_seen_at（CTE），无行 -> ErrNotFound。
	// 写完删掉旧的 touch。
	return s.touch(ctx, agentID)
}

// refreshDevice recomputes a device's machine-level columns from its agents: name, facts (mergeFacts),
// metrics, edge_version, last_seen_at, machine_id, and every agent's capabilities column.
func (s *store) refreshDevice(ctx context.Context, tx pgx.Tx, deviceID int64) error {
	// TODO(codex): 在 tx 里读设备的全部 agent（FOR UPDATE），assign := assignCapabilities，
	// facts := mergeFacts；UPDATE devices SET name = facts.Hostname（为空保留旧名）, facts, machine_id（任一 agent
	// 的非空 machine_id，合并后的设备里它们相同）, edge_version 与 metrics 取主机层属主的,
	// last_seen_at = 各 agent 的最大值；逐个 UPDATE edge_agents.capabilities（按 hostLayer、clusterLayer 顺序）。
	// 没有 agent 的设备（不应出现）直接返回 nil。
	return nil
}

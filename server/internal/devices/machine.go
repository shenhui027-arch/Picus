package devices

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
)

// # Folding Edges into machines
//
// An Edge's machine is known by MachineID (/etc/machine-id) and checked by BootID (the kernel's
// boot_id, the same inside the DaemonSet's container). Three moments fold or keep apart:
//
//   - enrollment (placeAgent): a new Edge whose machine is already a device joins it;
//   - a facts report that changes an agent's identity (reconcileAgent), for example an Edge upgraded
//     to a version that reports MachineID: two devices that turn out to be one machine are merged,
//     the older data folded into the survivor (mergeDevices);
//   - an administrator splitting an agent off (splitAgent), after which it is never merged again.
//
// Without a MachineID nothing is merged: the Edge stays its own device, as before.

// mergeDecision is what decideMerge concluded about an agent and a device.
type mergeDecision int

const (
	mergeNone     mergeDecision = iota // different machines, or not enough to tell
	mergeSame                          // the same machine: the agent belongs to the device
	mergeConflict                      // same machine ID but provably not the same machine (cloned image)
)

// machineIdentity is what decideMerge looks at for one agent.
type machineIdentity struct {
	AgentID      int64
	DeviceID     int64
	Runtime      string
	MachineID    string // normalized; "" unknown
	BootID       string // "" unknown
	Hostname     string
	Online       bool
	MergeBlocked bool
}

// identityOf extracts what decideMerge needs from a stored agent.
func identityOf(a agentRow) machineIdentity {
	return machineIdentity{AgentID: a.ID, DeviceID: a.DeviceID, Runtime: a.Runtime, MachineID: a.MachineID,
		BootID: a.BootID, Hostname: a.Hostname, Online: a.Online, MergeBlocked: a.MergeBlocked}
}

// decideMerge says whether the incoming agent is on the same machine as the device whose agents are
// given (the incoming agent itself excluded).
func decideMerge(incoming machineIdentity, device []machineIdentity) mergeDecision {
	// TODO(codex): 规则（按顺序判断，第一条命中即返回）：
	//  1. incoming.MachineID 为空、incoming.MergeBlocked、device 为空 -> mergeNone。
	//  2. device 里没有任何 agent 的 MachineID 等于 incoming.MachineID -> mergeNone
	//     （device 里 MachineID 为空的 agent 不参与比较，也不阻止合并）。
	//  3. 设 peers = device 中 MachineID 相同的 agent。任一 peer MergeBlocked -> mergeNone。
	//  4. 克隆判定：存在在线的 peer，且它与 incoming 的 BootID 都非空而不同 -> mergeConflict
	//     （同一内核的两个 Edge boot_id 必然相同；在线才可信，离线的 boot_id 可能是重启前的）。
	//  5. 同形态：存在与 incoming 同 Runtime 的 peer：
	//       - BootID 都非空且相同 -> mergeSame（同一台机器上重装，新 agent 会顶替旧的，见 placeAgent）；
	//       - 否则 -> mergeConflict（同形态两个 Edge 又证明不了同内核，按克隆处理，不合并）。
	//  6. 不同形态（host 与 k8s）：BootID 都非空且相同 -> mergeSame；
	//     有一方 BootID 为空或 peer 离线时，主机名（不区分大小写）相同 -> mergeSame，不同 -> mergeConflict。
	//  7. 其余 -> mergeNone。
	// 纯函数，不读库、不看时间。
	return mergeNone
}

// chooseSurvivor picks which of two devices of one machine keeps its id when they are merged.
func chooseSurvivor(a, b []machineIdentity) (into, from int64) {
	// TODO(codex): 有 runtime=host agent 的设备存活（主机层的数据、告警、拓扑多挂在它上）；两边都有或都没有时
	// 设备 ID 小的存活（先接入的）。a、b 至少各有一个元素（DeviceID 取自元素）。
	return a[0].DeviceID, b[0].DeviceID
}

// cleanMachineIdentity normalizes the identity an Edge reported, at the boundary: a machine ID or
// boot ID that is not well formed is dropped.
func cleanMachineIdentity(facts *edgeproto.HostFacts) {
	facts.MachineID = edgeproto.NormalizeMachineID(facts.MachineID)
	facts.BootID = edgeproto.NormalizeBootID(facts.BootID)
}

// errLastAgent refuses to split off or remove the only Edge of a device: removing the device is the way then.
var errLastAgent = errors.New("the device has no other Edge")

// placeAgent decides, inside the enrollment transaction, which device a newly enrolling Edge joins:
// an existing device's id, or 0 for a new device. facts are already cleaned.
func (s *store) placeAgent(ctx context.Context, tx pgx.Tx, facts edgeproto.HostFacts) (int64, error) {
	// TODO(codex): 规则：
	//  - facts.MachineID 为空 -> 0。
	//  - 先 pg_advisory_xact_lock(hashtext('devices:machine:' || machine_id))，与 reconcileAgent 用同一把锁。
	//  - 候选设备：devices.machine_id = 它，或有 edge_agents.machine_id = 它的设备（带出各自 agent，在线口径同 agentsOf）。
	//  - 对每个候选调 decideMerge(新 agent 的身份, 候选的 agent 身份)：
	//      恰好一个 mergeSame -> 返回该设备 id；同形态顶替（decideMerge 规则 5 的 mergeSame）时，把被顶替的旧 agent
	//      的凭据转入 edge_revoked_credentials 并删除该 agent，写 device_events agent_left；
	//      多个 mergeSame（不应出现）-> 选 chooseSurvivor 的那个；
	//      有 mergeConflict -> 把这些候选设备 machine_conflict = true，返回 0（新设备也在 enroll 里标 conflict，
	//      由 reconcile/refreshDevice 统一置位即可）。
	//  - 加入已有设备时写 device_events (kind 'agent_joined', agent_id 待 enroll 插入后补写：返回后由 enroll 写)。
	//  - 审计：加入已有设备时 enroll 的审计文本加「joined device/<id>」。
	return 0, nil
}

// reconcileAgent re-places an enrolled agent after its machine identity changed: it may now be
// the same machine as another device (merge), or stop being (conflict). It takes its own transaction.
func (s *store) reconcileAgent(ctx context.Context, agentID int64) error {
	// TODO(codex): 规则：
	//  - 读 agent（不存在 -> nil）；machine_id 为空或 merge_blocked -> 只 refreshDevice 后返回。
	//  - 同一把 advisory 锁（见 placeAgent）。候选：除本设备外 machine_id 相同的设备。
	//  - 对每个候选 decideMerge：
	//      mergeSame：into, from := chooseSurvivor(本设备身份, 候选身份)；mergeDevices(tx, "system", from, into)。
	//        本设备只有这一个 agent 且被并走时，本设备随 mergeDevices 删除。
	//      mergeConflict：双方 devices.machine_conflict = true。
	//  - 没有任何 conflict 时，把本设备的 machine_conflict 复位为 false（克隆机重新生成 machine-id 后自动解除）。
	//  - 最后 refreshDevice(存活的设备)。并发：两个 agent 同时上报时靠 advisory 锁串行，第二个看到已合并就无事可做。
	return nil
}

// mergeDevices folds device from into device into inside tx: from's agents move to into, the
// references other packages keep move or are dropped, the merge hooks run, from is deleted, and
// the audit entry is written. Credentials are not revoked: the agents keep connecting.
func (s *store) mergeDevices(ctx context.Context, tx pgx.Tx, actor string, from, into int64) error {
	// TODO(codex): 顺序：
	//  1. UPDATE edge_agents SET device_id = into WHERE device_id = from；为每个搬过来的 agent 在 into 上写
	//     device_events agent_joined。
	//  2. 搬引用（没有外键的历史表，只 UPDATE device_id = into WHERE device_id = from）：
	//     action_requests、terminal_sessions、terminal_windows、terminal_transfers、skill_tool_runs、
	//     inspection_results、kube_clusters、topology_snmp_profiles.edge_device_id；
	//     数组列 host_security_runs.device_ids、host_security_tasks.device_ids、inspection_tasks.device_ids
	//     用 array_replace 后去重。动手前逐个核对 00001_baseline.sql 里的列名，列不存在就不写。
	//  3. 有外键、可能撞唯一约束的表：device_events、managed_targets、restart_records 先 UPDATE ... WHERE NOT EXISTS
	//     (into 上已有同键行)，剩下的随 from 删除级联；host_security_*、topology_tcp_rtt 不搬（由 into 的 Edge 重新采集）。
	//  4. 依次调 s.onMerge（拓扑在这里忘掉 from 的主机节点，下一轮由 into 重新观察）。
	//  5. DELETE FROM devices WHERE id = from（不走 remove，不吊销凭据、不跑 onRemove）。
	//  6. auth.AuditIn(tx, actor, "device.merge", "device/<from> -> device/<into> machine <machine_id 前 8 位>")。
	//  7. refreshDevice(tx, into)。
	// hub 不用动：会话按 agent 索引，路由每次查库。
	return nil
}

// splitAgent moves one agent of a device to a new device of its own and marks it never to be merged
// again. It returns the new device's id. ErrNotFound when the agent is not part of the device;
// errLastAgent when it is the device's only agent.
func (s *store) splitAgent(ctx context.Context, actor string, deviceID, agentID int64) (int64, error) {
	// TODO(codex): 一个事务：确认 agent 属于 deviceID 且设备还有别的 agent（否则 errLastAgent）；
	// INSERT 新设备（name/facts 取该 agent 的，machine_id 留空不参与合并查找）；UPDATE agent SET device_id = 新设备,
	// merge_blocked = true；两边各写 agent_left / agent_joined；审计 "device.split"；refreshDevice 两边。
	return 0, nil
}

// removeAgent revokes one agent's credential and deletes it, keeping the device and its other agents.
// errLastAgent when it is the device's only agent: removing the device is the way then.
func (s *store) removeAgent(ctx context.Context, actor string, deviceID, agentID int64) error {
	// TODO(codex): 一个事务：确认归属（否则 ErrNotFound），唯一 agent -> errLastAgent；凭据转入
	// edge_revoked_credentials（device_id、agent_id 都填）；DELETE agent；写 agent_left；审计 "device.agent.remove"；
	// refreshDevice（能力随之迁到剩下的 agent：例如移除主机版后 DaemonSet 接管主机层）。调用方关闭该 agent 的隧道。
	return nil
}

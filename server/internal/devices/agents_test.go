package devices

import (
	"testing"
)

// Fixtures for the routing tests: agent 1 is the host Edge, agent 2 the DaemonSet Edge of one machine.
// TODO(codex): 补 hostAgent/k8sAgent 构造函数（agentRow，Facts 里带 Terminal、Scope、Containers、KubeAPI、
// SkillTools.Connections 等），各用例按需改字段；不连数据库。

func TestAssignCapabilitiesBothEdges(t *testing.T) {
	t.Skip("TODO(codex)")
	// 主机版 + K8s 版：hostLayer 四项都归 agent 1；CapabilityContainers、CapabilityKube 归 agent 2
	// （agent 2 开了容器采集、报了 KubeAPI）。与 agents 切片顺序无关（正反两种顺序各断言一次）。
}

func TestAssignCapabilitiesDaemonSetOnly(t *testing.T) {
	t.Skip("TODO(codex)")
	// 只有 K8s 版：六项全归它（DaemonSet 全包）。只有主机版：六项全归主机版。
}

func TestAssignCapabilitiesContainersFollowGrant(t *testing.T) {
	t.Skip("TODO(codex)")
	// K8s 版没开容器采集、主机版开了：CapabilityContainers 归主机版；两边都没开：归 K8s 版。
	// KubeAPI 只有主机版报：CapabilityKube 归主机版。
}

func TestAssignCapabilitiesIgnoresOnline(t *testing.T) {
	t.Skip("TODO(codex)")
	// 主机版离线：分工不变（主机层仍归主机版）。两个 host agent（重装后旧的离线）：取 LastSeenAt 新的。
}

func TestCapabilitiesMoveWhenHostEdgeJoinsAndLeaves(t *testing.T) {
	t.Skip("TODO(codex)")
	// 先只有 K8s 版：全归它；加入主机版：主机层迁到主机版、集群层留在 K8s 版；
	// 再去掉主机版（removeAgent 之后的 agents）：全部回到 K8s 版。三步都断言 assignCapabilities 的结果。
}

func TestPickAgentTerminalAndActionsGoToHostEdge(t *testing.T) {
	t.Skip("TODO(codex)")
	// TypeTermOpen、TypeFileOpen、MethodActionRun、MethodManagedWrite、MethodSecurityScan、MethodRestartsList
	// 都选 agent 1；主机版离线时仍选 agent 1（不改投 DaemonSet），由 hub 报 ErrNotConnected。
}

func TestPickAgentReadOnlyFallsBackWhileHostEdgeOffline(t *testing.T) {
	t.Skip("TODO(codex)")
	// 主机版离线、K8s 版在线：MethodTopologyObserve、MethodInspectRun、MethodDiskUsage、MethodTCPInfo 选 agent 2；
	// MethodRestartsList 仍选 agent 1。两个都离线：返回属主 agent 1。
}

func TestPickAgentClusterLayer(t *testing.T) {
	t.Skip("TODO(codex)")
	// MethodKubeGet 选 agent 2；skilltool.run 带 Container 选 agent 2（容器属主）。
}

func TestPickAgentSkillToolByConnection(t *testing.T) {
	t.Skip("TODO(codex)")
	// 连接只登记在 K8s 版上：选 agent 2；两边都登记：选技能属主 agent 1；都没登记：选 agent 1；
	// 不带连接：选 agent 1。params 分别用 SkillToolRunParams、*SkillToolRunParams、json.RawMessage 传入 hintOf。
}

func TestPickAgentSingleEdge(t *testing.T) {
	t.Skip("TODO(codex)")
	// 只有一个 agent：任何方法都返回它；没有 agent：ErrNotFound。
}

func TestMergeFactsTakesGrantsFromOwners(t *testing.T) {
	t.Skip("TODO(codex)")
	// 合并后：Hostname/Interfaces/Disks/Terminal/Scope/Managed 来自主机版；Containers/KubeAPI 来自 K8s 版；
	// SkillTools.Connections 是两边并集，同名保留主机版的；EdgeRuntime = "host"。不修改入参切片。
}

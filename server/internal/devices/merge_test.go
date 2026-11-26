package devices_test

import (
	"testing"
)

// These run against PICUS_TEST_DATABASE_URL through setup (http_test.go), like the other device tests.
// TODO(codex): 在 http_test.go 补一个 enrollAs(hostname, runtime, machineID, bootID) 辅助（rawEnroll 带 facts），
// setup 里清表顺序加上 edge_agents（devices 级联即可）。

func TestEnrollBothEdgesOfOneMachineMakesOneDevice(t *testing.T) {
	t.Skip("TODO(codex)")
	// 先以 host 形态接入、再以 k8s 形态接入，machine_id 与 boot_id 相同：
	// 两次 EnrollResponse.DeviceID 相同；GET /api/v1/devices 只有一项，edge_runtimes = ["host","k8s"]，
	// agents 两项，主机版 capabilities = [host terminal action skill]，K8s 版 = [containers kube]；
	// device_events 有一条 agent_joined；审计文本含 joined device/<id>。顺序反过来（先 k8s 后 host）结果相同。
}

func TestEnrollWithoutMachineIDStaysSeparate(t *testing.T) {
	t.Skip("TODO(codex)")
	// 两次接入都不带 machine_id（旧 Edge）：两台设备，与今天的行为一致。
}

func TestEnrollClonedMachinesAreFlagged(t *testing.T) {
	t.Skip("TODO(codex)")
	// 两个 host Edge 同 machine_id、不同 boot_id、先接入的在线：两台设备，都带 machine_conflict = true；
	// 其中一台改报新的 machine_id 后（facts 帧）两台的 machine_conflict 都复位。
}

func TestDaemonSetOnlyDoesEverything(t *testing.T) {
	t.Skip("TODO(codex)")
	// 只接入 k8s 形态：一台设备、一个 agent，capabilities 六项全在它上；Call(MethodActionRun) 与
	// OpenTerminal 都落到它的隧道（用 bringOnline 起隧道，看 Edge 侧收到的请求）。
}

func TestHostEdgeJoiningTakesOverHostLayer(t *testing.T) {
	t.Skip("TODO(codex)")
	// 先只有 k8s 版在线；再接入同机 host 版并上线：Call(MethodInspectRun)、OpenTerminal、Call(MethodActionRun)
	// 落到 host 版隧道，Call(MethodKubeGet)、skilltool.run 带 Container 落到 k8s 版隧道。
}

func TestRemovingHostEdgeHandsBackToDaemonSet(t *testing.T) {
	t.Skip("TODO(codex)")
	// DELETE /api/v1/devices/{id}/agents/{host agent}：设备还在，host 版凭据被吊销（重连得到 RevokedHeader），
	// k8s 版 capabilities 变为六项，Call(MethodActionRun) 落到 k8s 版；对唯一 agent 调用返回 409 devices.last_agent。
}

func TestFactsWithNewMachineIDMergesExistingDevices(t *testing.T) {
	t.Skip("TODO(codex)")
	// 旧数据：两台设备（host、k8s 各一个 agent，都没有 machine_id）。两边先后发 facts 帧报同一 machine_id/boot_id：
	// 合并成一台，存活的是有 host agent 的那台；被并设备的 terminal_windows、action_requests 等引用改指存活设备；
	// OnMerge 钩子被调用一次（from、into 正确）；两条隧道都不断开，之后的 Call 按分工路由。
}

func TestSplitAgentStopsMerging(t *testing.T) {
	t.Skip("TODO(codex)")
	// POST /api/v1/devices/{id}/agents/{agent}/split：返回新设备 ID，原设备只剩一个 agent；该 agent 再报相同
	// machine_id 也不再并回（merge_blocked）。
}

func TestDeviceOnlineWhileAnyEdgeIsConnected(t *testing.T) {
	t.Skip("TODO(codex)")
	// 合并设备的两个 Edge 都在线：断开其中一个，宽限期过后不记 offline，设备仍 online；两个都断开才记 offline。
}

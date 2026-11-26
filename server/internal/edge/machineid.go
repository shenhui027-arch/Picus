package edge

import "picus/internal/edgeproto"

// machineIDCandidates are where the machine's own machine-id is looked for, in order, by how the
// Edge runs. The DaemonSet Pod has hostPID, root and CAP_SYS_PTRACE, so the node's root is
// reachable through /proc/1/root without mounting anything more; the Pod's own /etc/machine-id is
// the image's (absent, or the same in every Pod) and must never be reported.
var machineIDCandidates = map[string][]string{
	edgeproto.EdgeRuntimeHost: {"/etc/machine-id", "/var/lib/dbus/machine-id"},
	edgeproto.EdgeRuntimeK8s:  {"/proc/1/root/etc/machine-id", "/proc/1/root/var/lib/dbus/machine-id"},
}

// readMachineID returns the machine's normalized machine-id for an Edge deployed as runtime
// (edgeproto.EdgeRuntimeHost or EdgeRuntimeK8s), or "" when none is usable.
func readMachineID(runtime string) string {
	// TODO(codex): 读 machineIDCandidates[runtime] 里第一个能读到且 edgeproto.NormalizeMachineID 后非空的文件，
	// 返回规范化后的值；全部失败返回 ""（只在第一次失败时 slog.Debug 一行，不打 Warn：没有
	// machine-id 的机器是正常情况，平台按「缺机器标识不合并」处理）。
	// 规则：
	//   - k8s 形态绝不回退读容器自己的 /etc/machine-id（镜像里的值，各 Pod 相同会把整个集群合成一台）；
	//     /proc/1/root 不可读（权限不足、非 hostPID 的旧清单）就返回 ""。
	//   - 未知 runtime 按 host 处理。
	//   - 每个文件最多读 64 字节（machine-id 是 33 字节一行），路径固定，不接受配置。
	//   - 非 Linux（windows.go 那一支）直接返回 ""。
	_ = machineIDCandidates
	return ""
}

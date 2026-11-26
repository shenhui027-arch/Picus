package devices

import (
	"testing"
)

func TestDecideMergeHostAndDaemonSetOfOneMachine(t *testing.T) {
	t.Skip("TODO(codex)")
	// host agent 与 k8s agent：machine_id 相同、boot_id 相同、都在线 -> mergeSame。
	// boot_id 有一方为空、主机名相同（大小写不同）-> mergeSame；主机名不同 -> mergeConflict。
}

func TestDecideMergeWithoutMachineIDKeepsApart(t *testing.T) {
	t.Skip("TODO(codex)")
	// incoming 没有 machine_id -> mergeNone；设备里的 agent 都没有 machine_id -> mergeNone；
	// 同名同 IP 也不合并（只认机器标识）。
}

func TestDecideMergeClonedImageIsConflict(t *testing.T) {
	t.Skip("TODO(codex)")
	// 两个 host agent：machine_id 相同、都在线、boot_id 不同 -> mergeConflict；
	// 同形态 boot_id 相同（同机重装）-> mergeSame；同形态对方离线且 boot_id 不同 -> mergeConflict。
}

func TestDecideMergeRespectsSplit(t *testing.T) {
	t.Skip("TODO(codex)")
	// incoming 或 peer 的 MergeBlocked 为 true -> mergeNone。
}

func TestChooseSurvivor(t *testing.T) {
	t.Skip("TODO(codex)")
	// 有 host agent 的设备存活；都有或都没有时 ID 小的存活。
}

func TestCleanMachineIdentity(t *testing.T) {
	t.Skip("TODO(codex)")
	// 大写、带换行的 machine-id 规范化为小写；全零、31 位、非十六进制的丢弃；boot_id 非 UUID 丢弃。
}

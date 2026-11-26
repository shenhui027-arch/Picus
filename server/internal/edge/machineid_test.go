package edge

import "testing"

func TestReadMachineIDByRuntime(t *testing.T) {
	t.Skip("TODO(codex)")
	// 把 machineIDCandidates 换成 t.TempDir() 下的文件：host 形态读第一个可用文件；k8s 形态在 /proc/1/root
	// 候选都读不到时返回 ""，即使容器自己的 /etc/machine-id 存在；内容全零或格式不对时跳到下一个候选。
}

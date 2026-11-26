package edge

import (
	"io"
	"log/slog"
	"os"
	"runtime"
	"sync"

	"picus/internal/edgeproto"
)

// machineIDCandidates are where the machine's own machine-id is looked for, in order, by how the
// Edge runs. The DaemonSet Pod has hostPID, root and CAP_SYS_PTRACE, so the node's root is
// reachable through /proc/1/root without mounting anything more; the Pod's own /etc/machine-id is
// the image's (absent, or the same in every Pod) and must never be reported.
var machineIDCandidates = map[string][]string{
	edgeproto.EdgeRuntimeHost: {"/etc/machine-id", "/var/lib/dbus/machine-id"},
	edgeproto.EdgeRuntimeK8s:  {"/proc/1/root/etc/machine-id", "/proc/1/root/var/lib/dbus/machine-id"},
}

var logMachineIDFailure sync.Once

// readMachineID returns the machine's normalized machine-id for an Edge deployed as runtime
// (edgeproto.EdgeRuntimeHost or EdgeRuntimeK8s), or "" when none is usable.
func readMachineID(edgeRuntime string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if edgeRuntime == edgeproto.EdgeRuntimeK8s {
		nodeRoot, nodeErr := os.Stat("/proc/1/root")
		podRoot, podErr := os.Stat("/")
		if nodeErr != nil || podErr != nil || os.SameFile(nodeRoot, podRoot) {
			logMissingMachineID(edgeRuntime)
			return ""
		}
	}
	return readMachineIDFiles(edgeRuntime)
}

func readMachineIDFiles(edgeRuntime string) string {
	paths, ok := machineIDCandidates[edgeRuntime]
	if !ok {
		paths = machineIDCandidates[edgeproto.EdgeRuntimeHost]
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(file, 64))
		_ = file.Close()
		if err == nil && len(raw) < 64 {
			if id := edgeproto.NormalizeMachineID(string(raw)); id != "" {
				return id
			}
		}
	}
	logMissingMachineID(edgeRuntime)
	return ""
}

func logMissingMachineID(edgeRuntime string) {
	logMachineIDFailure.Do(func() {
		slog.Debug("machine-id unavailable", "runtime", edgeRuntime)
	})
}

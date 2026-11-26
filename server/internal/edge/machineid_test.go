package edge

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestReadMachineIDByRuntime(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	invalid, valid, later := filepath.Join(dir, "invalid"), filepath.Join(dir, "valid"), filepath.Join(dir, "later")
	const id = "abcdef0123456789abcdef0123456789"
	for path, content := range map[string]string{
		invalid: strings.Repeat("0", 32), valid: strings.ToUpper(id) + "\n", later: strings.Repeat("b", 32),
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	original := machineIDCandidates
	t.Cleanup(func() { machineIDCandidates = original })
	machineIDCandidates = map[string][]string{
		edgeproto.EdgeRuntimeHost: {invalid, missing, valid, later},
		edgeproto.EdgeRuntimeK8s:  {missing, invalid},
	}
	if runtime.GOOS != "linux" {
		if got := readMachineID(edgeproto.EdgeRuntimeHost); got != "" {
			t.Fatalf("non-Linux machine ID = %q", got)
		}
	}
	for _, mode := range []string{edgeproto.EdgeRuntimeHost, "unknown"} {
		if got := readMachineIDFiles(mode); got != id {
			t.Errorf("%s machine ID = %q, want %q", mode, got, id)
		}
	}
	if got := readMachineIDFiles(edgeproto.EdgeRuntimeK8s); got != "" {
		t.Errorf("k8s used a host fallback candidate: %q", got)
	}
	machineIDCandidates[edgeproto.EdgeRuntimeK8s] = []string{later}
	if got := readMachineIDFiles(edgeproto.EdgeRuntimeK8s); got != strings.Repeat("b", 32) {
		t.Errorf("k8s did not use its own candidates: %q", got)
	}
}

package edge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostInstrumentationFacts(t *testing.T) {
	root := t.TempDir()
	write := func(path, value string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/mounts", "proc /proc proc rw,hidepid=2 0 0\n")
	write("proc/self/comm", "obi\n") // not a numeric PID
	write("proc/10/comm", "obid\n")  // not an exact match
	write("proc/11/stat", "")        // comm not readable for this entry
	host := probeHost(t.Context(), HostConfig{}, hostEnv{root: root})
	if facts := hostSummary(host); facts.BTF == nil || *facts.BTF || facts.EBPFInstrumentation != "" || !host.ProcHidden {
		t.Fatalf("initial facts = %+v, hidepid=%t", facts, host.ProcHidden)
	}

	write("sys/kernel/btf/vmlinux", "")
	write("proc/12/comm", "beyla-worker\n")
	if facts := hostSummary(host); facts.BTF == nil || *facts.BTF || facts.EBPFInstrumentation != "beyla" {
		t.Fatalf("facts after Beyla starts = %+v", facts)
	}

	write("proc/13/comm", "obi\n")
	host = probeHost(t.Context(), HostConfig{}, hostEnv{root: root})
	if facts := hostSummary(host); facts.BTF == nil || !*facts.BTF || facts.EBPFInstrumentation != "obi" {
		t.Fatalf("facts after restart = %+v", facts)
	}
	write("proc/12/comm", "other\n")
	write("proc/13/comm", "other\n")
	if facts := hostSummary(host); facts.EBPFInstrumentation != "" {
		t.Fatalf("facts after both processes stop = %+v", facts)
	}
}

func TestHostBTFUnreadable(t *testing.T) {
	// An invalid path makes stat fail with an error other than not-exist on Linux and Windows.
	host := probeHost(t.Context(), HostConfig{}, hostEnv{root: t.TempDir() + "\x00"})
	if facts := hostSummary(host); facts.BTF != nil {
		t.Fatalf("unreadable BTF = %t, want unknown", *facts.BTF)
	}
}

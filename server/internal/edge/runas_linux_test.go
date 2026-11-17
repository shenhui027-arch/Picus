//go:build linux

package edge

import (
	"os"
	"os/exec"
	"os/user"
	"strings"
	"testing"
)

// TestRunAs starts this test binary as root, switches it to nobody the way the unit for old systemd
// does, and reads what the process is left with: nobody's ids, no root group, the capabilities it
// started with made effective, but CAP_SETUID and CAP_SETGID only when asked to keep them.
func TestRunAs(t *testing.T) {
	if os.Getenv("PICUS_TEST_RUNAS") != "" {
		if err := RunAs("nobody", os.Getenv("PICUS_TEST_RUNAS") == "keep"); err != nil {
			os.Stdout.WriteString("error: " + err.Error() + "\n")
			os.Exit(1)
		}
		status, _ := os.ReadFile("/proc/self/status")
		os.Stdout.Write(status)
		os.Exit(0)
	}
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip(err)
	}
	before := capsOf(readFile(t, "/proc/self/status"))
	for _, mode := range []string{"drop", "keep"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunAs$")
		cmd.Env = append(os.Environ(), "PICUS_TEST_RUNAS="+mode)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v\n%s", mode, err, out)
		}
		status := string(out)
		u, g := nobody.Uid, nobody.Gid // 65534 on most systems, 99 on older Red Hat ones
		for _, want := range []string{"Uid:\t" + u + "\t" + u + "\t" + u + "\t" + u, "Gid:\t" + g + "\t" + g + "\t" + g + "\t" + g} {
			if !strings.Contains(status, want) {
				t.Errorf("%s: no %q in\n%s", mode, want, status)
			}
		}
		for _, line := range strings.Split(status, "\n") {
			if groups, ok := strings.CutPrefix(line, "Groups:"); ok && strings.Contains(" "+strings.TrimSpace(groups)+" ", " 0 ") {
				t.Errorf("%s: still in root's group: %q", mode, line)
			}
		}
		caps := capsOf(status)
		setID := uint64(1<<capSetuid | 1<<capSetgid)
		want := before["CapPrm"] &^ setID
		if mode == "keep" {
			want = before["CapPrm"]
		}
		if caps["CapPrm"] != want || caps["CapEff"] != want || caps["CapInh"] != 0 {
			t.Errorf("%s: CapPrm %x CapEff %x CapInh %x, want %x %x 0", mode, caps["CapPrm"], caps["CapEff"], caps["CapInh"], want, want)
		}
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

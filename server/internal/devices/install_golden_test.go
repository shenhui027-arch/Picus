package devices

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden unit files under testdata/units")

// goldenUnitVariants are the option sets the installer combines into a unit: the bare Edge (with the
// skill tools it runs by default), script tools, the terminal with containers and limits, managed
// paths, and a host whose service /dev cannot hand out a pty.
var goldenUnitVariants = map[string]map[string]string{
	"minimal": {
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge", "RW_PATHS": "/var/lib/picus-edge",
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes", "CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH",
	},
	"scripts": {
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
		"EXEC_ARGS": " --allow-skill-scripts", "RW_PATHS": "/var/lib/picus-edge",
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes", "CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID CAP_KILL",
		"CAPS_COMMENT": "# Skill script tools: CAP_SETUID and CAP_SETGID start scripts as nobody, CAP_KILL ends the process group at timeout.\n",
	},
	"terminal": {
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
		"EXEC_ARGS": ` --allow-terminal --terminal-user "ops" --collect-containers`, "RW_PATHS": "/var/lib/picus-edge -/home/ops",
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes", "CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID CAP_KILL CAP_FOWNER",
		"CAPS_COMMENT": "# The terminal.\n", "GROUPS_LINE": "SupplementaryGroups=docker systemd-journal\n", "LIMITS": "1",
	},
	"managed": {
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
		"EXEC_ARGS":   ` --managed-prometheus-rules-dir "/etc/prometheus/rules.d/picus" --managed-alertmanager-file "/etc/alertmanager/alertmanager.yml"`,
		"RW_PATHS":    `/var/lib/picus-edge "/etc/prometheus/rules.d/picus" "/etc/alertmanager"`,
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes", "CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH",
	},
	"nopty": {
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
		"EXEC_ARGS": ` --allow-terminal --terminal-user "ops"`, "RW_PATHS": "/var/lib/picus-edge -/home/ops",
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "no", "CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID CAP_KILL",
		"CAPS_COMMENT": "# The terminal.\n", "LIMITS": "1",
	},
}

// goldenSystemdVersions are every threshold the unit depends on, plus unknown (0) and a current one.
var goldenSystemdVersions = []int{0, 219, 226, 227, 229, 231, 232, 233, 235, 242, 244, 252}

// The installer's unit for each systemd and option set is byte for byte what testdata/units holds:
// reworking the installer must not change a unit on any supported systemd, CentOS 7's 219 above all.
// go test -run TestInstallUnitGolden -update rewrites the files; a change there is a deliberate one.
func TestInstallUnitGolden(t *testing.T) {
	for variant, vars := range goldenUnitVariants {
		versions := goldenSystemdVersions
		if variant == "scripts" {
			versions = []int{219, 232}
		}
		for _, v := range versions {
			name := filepath.Join("testdata", "units", "systemd"+strconv.Itoa(v)+"-"+variant+".service")
			got := renderUnit(t, strconv.Itoa(v), vars)
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("%s changed:\n%s", name, got)
			}
		}
	}
}

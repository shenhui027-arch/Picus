package devices

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// unitDirectives are the [Service] directives the unit may use, with the systemd version that
// introduced each (or the value used).
var unitDirectives = map[string]int{
	"User": 1, "Group": 1, "ExecStart": 1, "Restart": 1, "RestartSec": 1, "RestartPreventExitStatus": 1,
	"NoNewPrivileges": 187, "ProtectSystem": 214, "ProtectSystem=strict": 232, "ReadWritePaths": 231,
	"ReadWriteDirectories": 1, "ProtectHome": 214, "PrivateTmp": 1, "PrivateDevices": 209,
	"ProtectKernelTunables": 232, "ProtectKernelModules": 232, "ProtectControlGroups": 232,
	"RestrictNamespaces": 233, "LockPersonality": 235, "RestrictSUIDSGID": 242, "SupplementaryGroups": 1,
	"TasksMax": 227, "MemoryMax": 231, "MemoryLimit": 1, "CapabilityBoundingSet": 1,
	"AmbientCapabilities": 229, "RestrictAddressFamilies": 211, "DevicePolicy": 1, "DeviceAllow": 1,
}

// renderUnit runs install.sh's render_unit on its own with these variables.
func renderUnit(t *testing.T, version string, vars map[string]string) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := string(installScript)
	begin := strings.Index(script, "# BEGIN render_unit")
	end := strings.Index(script, "# END render_unit")
	if begin < 0 || end < begin {
		t.Fatal("install.sh has no render_unit block")
	}
	var b strings.Builder
	b.WriteString("set -eu\n")
	for _, name := range []string{"USER_NAME", "BIN", "STATE", "EXEC_ARGS", "RW_PATHS", "PRIVATE_TMP", "PRIVATE_DEVICES", "CAPS", "CAPS_COMMENT", "GROUPS_LINE", "LIMITS"} {
		b.WriteString(name + "='" + vars[name] + "'\n")
	}
	b.WriteString(script[begin:end] + "\nplan_unit_features " + version + "\nrender_unit\n")
	var out, stderr bytes.Buffer
	cmd := exec.Command(sh, "-c", b.String())
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("render_unit %s: %v\n%s", version, err, stderr.String())
	}
	return out.String()
}

// directives maps each [Service] directive of a unit to its value.
func directives(t *testing.T, unit string) map[string]string {
	t.Helper()
	out := map[string]string{}
	inService := false
	for _, line := range strings.Split(unit, "\n") {
		switch {
		case strings.HasPrefix(line, "["):
			inService = line == "[Service]"
		case inService && line != "" && !strings.HasPrefix(line, "#"):
			name, value, ok := strings.Cut(line, "=")
			if !ok {
				t.Fatalf("not a directive: %q", line)
			}
			if _, dup := out[name]; dup {
				// DeviceAllow= is the one directive given once per device.
				if name != "DeviceAllow" {
					t.Fatalf("%s set twice", name)
				}
				value = out[name] + "; " + value
			}
			out[name] = value
		}
	}
	return out
}

func TestChangeHelperUsesOwnerGrants(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := string(installScript)
	_, block, ok := strings.Cut(script, "# BEGIN change_helper")
	block, _, end := strings.Cut(block, "# END change_helper")
	if !ok || !end {
		t.Fatal("install.sh has no change_helper block")
	}
	const setup = `
set -eu
RUN_DIR=/run
USER_NAME=picus-edge
BIN=/usr/local/bin/picus-edge
ACTION_UNITS=example.service
ACTION_PACKAGES=example
ACTION_PACKAGE_DIR='/opt/preloaded packages'
ACTION_CONFIG='properties:/opt/example/settings.conf=worker.count|queues.*'
ACTION_BACKUP_DIR=/var/lib/change-points
ACTION_BACKUP_MAX_MB=32
CHANGE_GIVEN=1
`
	for _, modern := range []bool{false, true} {
		args := "F_STRICT=\nF_AMBIENT=\n"
		if modern {
			args = "F_STRICT=1\nF_AMBIENT=1\n"
		}
		out, err := exec.Command(sh, "-c", block+setup+args+"plan_change_helper\nrender_change_socket\nrender_change_service\n").CombinedOutput()
		if err != nil {
			t.Fatalf("render change helper: %v\n%s", err, out)
		}
		unit := string(out)
		for _, line := range []string{
			"ListenStream=/run/picus-edge-change.sock", "SocketUser=root", "SocketGroup=picus-edge", "SocketMode=0660", "Accept=yes",
			"User=root", "Group=root", "StandardInput=socket", "StandardOutput=socket", "PrivateTmp=yes", "ProtectHome=read-only",
			`ExecStart=/usr/local/bin/picus-edge change-helper --action-units "example.service" --action-packages "example" --action-package-dir "/opt/preloaded packages" --action-config "properties:/opt/example/settings.conf=worker.count|queues.*" --action-backup-dir "/var/lib/change-points" --action-backup-max-mb 32`,
		} {
			if !strings.Contains("\n"+unit, "\n"+line+"\n") {
				t.Errorf("missing %q in %s", line, unit)
			}
		}
		d := directives(t, unit)
		// Packages are granted: rpm scriptlets need the SELinux transition NoNewPrivileges denies.
		if _, set := d["NoNewPrivileges"]; set {
			t.Errorf("NoNewPrivileges with packages granted (modern %v)", modern)
		}
		// Packages are granted here: systemd before 232 cannot reopen /usr below ProtectSystem=full,
		// so the old unit leaves the file system protection off.
		mode, writable, deadline := "", "ReadWriteDirectories", "TimeoutStartSec"
		if modern {
			mode, writable, deadline = "strict", "ReadWritePaths", "RuntimeMaxSec"
		}
		if d["ProtectSystem"] != mode || !strings.HasPrefix(d[writable], `"-/opt/example" "/var/lib/change-points" `) ||
			!strings.Contains(d[writable], "-/var/lib/dpkg") || d[deadline] != "15min" {
			t.Fatalf("change helper sandbox (modern %v): %v", modern, d)
		}
	}
}

func TestChangeGrantsRequireActions(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for flag, value := range map[string]string{
		"--action-packages": "example", "--action-package-dir": "/opt/packages",
		"--action-config":     "properties:/opt/example/service.properties=worker.count",
		"--action-backup-dir": "/var/lib/change-points", "--action-backup-max-mb": "32",
	} {
		cmd := exec.Command(sh, "-s", "--", "--server", "https://example.invalid", flag, value)
		cmd.Stdin = strings.NewReader(string(installScript))
		out, err := cmd.CombinedOutput()
		code, ok := err.(*exec.ExitError)
		if !ok || code.ExitCode() != 2 || !strings.Contains(string(out), "--action-* 参数需要同时指定 --allow-actions") {
			t.Errorf("%s: %v %s", flag, err, out)
		}
	}
}

// The unit uses only what the host's systemd knows, so CentOS 7 (systemd 219) gets a sandbox that
// applies, without "Unknown lvalue" warnings, and newer systemd keeps the strict one.
func TestInstallUnitFitsSystemd(t *testing.T) {
	const terminalCaps = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID CAP_KILL"
	vars := map[string]string{
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
		"EXEC_ARGS": ` --allow-terminal --terminal-user "ops"`, "RW_PATHS": "/var/lib/picus-edge -/home/ops", "PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes",
		"CAPS": terminalCaps, "CAPS_COMMENT": "# The terminal.\n", "GROUPS_LINE": "SupplementaryGroups=docker\n", "LIMITS": "1",
	}
	for _, version := range []int{0, 219, 228, 229, 231, 232, 237, 241, 242, 252, 256} {
		d := directives(t, renderUnit(t, strconv.Itoa(version), vars))
		for name, value := range d {
			min, known := unitDirectives[name]
			if name == "ProtectSystem" && value == "strict" {
				min = unitDirectives["ProtectSystem=strict"]
			}
			// An unknown version (0) gets what systemd 219 knows, the oldest supported (CentOS 7).
			if !known || min > max(version, 219) {
				t.Errorf("systemd %d: %s=%s is not known there", version, name, value)
			}
		}
		if d["NoNewPrivileges"] != "yes" || d["ProtectHome"] != "read-only" || d["PrivateDevices"] != "yes" || d["SupplementaryGroups"] != "docker" {
			t.Errorf("systemd %d: %v", version, d)
		}
		if d["CapabilityBoundingSet"] != terminalCaps || !strings.Contains(d["ExecStart"], " --allow-terminal ") {
			t.Errorf("systemd %d: terminal capabilities %v", version, d)
		}
		if version >= 229 {
			if d["User"] != "picus-edge" || d["AmbientCapabilities"] != terminalCaps ||
				strings.Contains(d["ExecStart"], "--run-as") {
				t.Errorf("systemd %d: capabilities %v", version, d)
			}
		} else if _, set := d["User"]; set || !strings.Contains(d["ExecStart"], " run --run-as picus-edge --state-dir ") ||
			d["AmbientCapabilities"] != "" {
			t.Errorf("systemd %d: the Edge must start as root and switch itself: %v", version, d)
		}
		if version >= 232 {
			if d["ProtectSystem"] != "strict" || d["ReadWritePaths"] != vars["RW_PATHS"] || d["ProtectKernelTunables"] != "yes" {
				t.Errorf("systemd %d: strict sandbox %v", version, d)
			}
		} else if d["ProtectSystem"] != "full" || d["ReadWriteDirectories"] != vars["RW_PATHS"] {
			t.Errorf("systemd %d: old sandbox %v", version, d)
		}
		if version >= 242 && d["RestrictSUIDSGID"] != "yes" {
			t.Errorf("systemd %d: no RestrictSUIDSGID", version)
		}
		if _, ok := d["MemoryMax"]; !ok && d["MemoryLimit"] != "1G" {
			t.Errorf("systemd %d: no memory bound", version)
		}
	}

	// Without the terminal there are no bounds and, before 229, only what the switch takes.
	vars["EXEC_ARGS"] = ""
	vars["CAPS"], vars["CAPS_COMMENT"], vars["LIMITS"], vars["GROUPS_LINE"] = "", "", "", ""
	old := directives(t, renderUnit(t, "219", vars))
	if old["CapabilityBoundingSet"] != "CAP_SETUID CAP_SETGID" || old["MemoryLimit"] != "" {
		t.Errorf("219 without terminal: %v", old)
	}
	if d := directives(t, renderUnit(t, "252", vars)); d["CapabilityBoundingSet"] != "" || d["AmbientCapabilities"] != "" {
		t.Errorf("252 without capabilities: %v", d)
	}
}

// Check the capabilities emitted for each skill-tools option on both sides of AmbientCapabilities.
func TestInstallUnitSkillToolCapabilities(t *testing.T) {
	const baseCaps = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH"
	const setIDCaps = " CAP_SETUID CAP_SETGID"
	for _, tt := range []struct {
		name, noTools, scripts string
		modern, legacy         string
	}{
		{"default", "", "", skillScriptCaps, skillScriptCaps},
		{"turned off", "1", "", baseCaps, baseCaps + setIDCaps},
		{"scripts allowed", "", "1", skillScriptCaps, skillScriptCaps},
	} {
		t.Run(tt.name, func(t *testing.T) {
			planned := planSkillTools(t, tt.noTools, tt.scripts, "")
			vars := map[string]string{
				"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge",
				"RW_PATHS": "/var/lib/picus-edge", "PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes",
				"EXEC_ARGS": planned["EXEC_ARGS"], "CAPS": planned["CAPS"],
			}
			modern := directives(t, renderUnit(t, "232", vars))
			if modern["CapabilityBoundingSet"] != tt.modern || modern["AmbientCapabilities"] != tt.modern {
				t.Errorf("232: %v", modern)
			}
			legacy := directives(t, renderUnit(t, "219", vars))
			if legacy["CapabilityBoundingSet"] != tt.legacy || legacy["AmbientCapabilities"] != "" ||
				!strings.Contains(legacy["ExecStart"], " --run-as picus-edge ") {
				t.Errorf("219: %v", legacy)
			}
		})
	}
}

// No capability is named twice in the unit, whatever the options contributed and whichever systemd
// it is for: before 229 the switch's CAP_SETUID and CAP_SETGID come on top of the terminal's own.
func TestInstallUnitNamesEachCapabilityOnce(t *testing.T) {
	vars := map[string]string{
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge", "RW_PATHS": "/var/lib/picus-edge", "PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "yes",
		"CAPS": "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_SETUID CAP_SETGID CAP_KILL CAP_FOWNER",
	}
	const want = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_SETUID CAP_SETGID CAP_KILL"
	for _, version := range []int{219, 228, 229, 252} {
		d := directives(t, renderUnit(t, strconv.Itoa(version), vars))
		if d["CapabilityBoundingSet"] != want {
			t.Errorf("systemd %d: CapabilityBoundingSet=%s", version, d["CapabilityBoundingSet"])
		}
		if version >= 229 && d["AmbientCapabilities"] != want {
			t.Errorf("systemd %d: AmbientCapabilities=%s", version, d["AmbientCapabilities"])
		}
	}
	vars["CAPS"] = "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH"
	if d := directives(t, renderUnit(t, "219", vars)); d["CapabilityBoundingSet"] != "CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_SETUID CAP_SETGID" {
		t.Errorf("219 without the terminal: %s", d["CapabilityBoundingSet"])
	}
}

// Where the service's private /dev cannot hand out a pty (systemd 219 mounts its devpts with
// ptmxmode=000), the installer's probe turns PrivateDevices off; a closed device policy then lets
// the Edge reach only the standard pseudo devices and ptys of the host's /dev.
func TestInstallUnitWithoutPrivateDevices(t *testing.T) {
	vars := map[string]string{
		"USER_NAME": "picus-edge", "BIN": "/usr/local/bin/picus-edge", "STATE": "/var/lib/picus-edge", "RW_PATHS": "/var/lib/picus-edge",
		"PRIVATE_TMP": "yes", "PRIVATE_DEVICES": "no", "CAPS": "CAP_SETUID CAP_SETGID CAP_KILL",
	}
	for _, version := range []string{"219", "252"} {
		d := directives(t, renderUnit(t, version, vars))
		if d["PrivateDevices"] != "no" || d["DevicePolicy"] != "closed" || d["DeviceAllow"] != "/dev/ptmx rw; char-pts rw" {
			t.Errorf("systemd %s: %v", version, d)
		}
	}
}

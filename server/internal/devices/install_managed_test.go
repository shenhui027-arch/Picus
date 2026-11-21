//go:build linux

package devices

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallManagedPaths(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	user, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	owner := strings.TrimSpace(string(user))
	other := "picus-edge-test-other"
	if other == owner {
		other += "-owner"
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newRules := filepath.Join(dir, "new rules")
	empty, populated, linked := filepath.Join(dir, "empty"), filepath.Join(dir, "populated"), filepath.Join(dir, "linked")
	amDir := filepath.Join(dir, "alertmanager")
	amFile := filepath.Join(amDir, "alertmanager.yml")
	for _, path := range []string{empty, populated, amDir} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(populated, ".existing"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(amFile, nil, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(empty, linked); err != nil {
		t.Fatal(err)
	}

	script := string(installScript)
	begin, end := strings.Index(script, "# BEGIN managed_paths"), strings.Index(script, "# END managed_paths")
	if begin < 0 || end < begin {
		t.Fatal("install.sh has no managed_paths block")
	}
	// Exempt only the test fixture tree, since TempDir normally lives under /tmp.
	block := strings.Replace(script[begin:end], "managed_system_dir() {", "real_managed_system_dir() {", 1)
	program := "set -eu\n" + block + `
MANAGED_RULES_DIR=$1
MANAGED_AM_FILE=$2
USER_NAME=$3
CALLS=$4
FIXTURE_DIR=$5
MANAGED_RULES_RELOAD=""
MANAGED_AM_RELOAD=""
EXEC_ARGS=""
RW_PATHS="/var/lib/picus-edge"
managed_system_dir() {
  case "$1" in "$FIXTURE_DIR" | "$FIXTURE_DIR"/*) return 1 ;; esac
  real_managed_system_dir "$1"
}
install() { printf '%s\n' "install $*" >> "$CALLS"; }
chown() { printf '%s\n' "chown $*" >> "$CALLS"; }
manifest_add() { printf '%s\n' "manifest $1" >> "$CALLS"; }
manifest_owner_recorded() { return 1; }
acl_record() { printf '%s\n' "acl_record $*" >> "$CALLS"; }
acl_grant() { printf '%s\n' "acl_grant $*" >> "$CALLS"; }
check_managed_paths
prepare_managed_paths
printf 'EXEC_ARGS=%s\nRW_PATHS=%s\n%s\n' "$EXEC_ARGS" "$RW_PATHS" "$MANAGED_AM_NOTE"
`
	for _, tc := range []struct {
		name, rules, am, user string
		calls, errorText      string
	}{
		// Each change is recorded for uninstall before it is made.
		{name: "new rules", rules: newRules, user: owner, calls: "manifest rules_dir_created " + newRules + "\n" +
			"install -d -m 0755 -o " + owner + " -g " + owner + " " + newRules + "\n"},
		{name: "nonempty unowned", rules: populated, user: other, errorText: "已存在且不归 picus-edge 所有"},
		{name: "empty unowned", rules: empty, user: other, calls: "manifest rules_dir_owner " + ownerOf(t, empty) + " " + empty + "\n" +
			"chown " + other + ":" + other + " " + empty + "\n"},
		{name: "nonempty owned", rules: populated, user: owner},
		{name: "rules not a directory", rules: amFile, user: owner, errorText: "规则路径不是目录"},
		{name: "rules in a system directory", rules: "/var/lib", user: owner, errorText: "是系统目录"},
		{name: "AM in a system directory", am: "/etc/picus-test-config.yml", user: owner, errorText: "是系统目录"},
		{name: "AM in a dedicated directory", am: amFile, user: owner, calls: "manifest am_file_owner " + ownerOf(t, amFile) + " " + amFile + "\n" +
			"acl_record dir " + amDir + "\n" + "acl_grant dir " + amDir + "\n"},
		{name: "directory symlink", rules: linked, user: owner, errorText: "不能含符号链接"},
		{name: "parent symlink", rules: filepath.Join(linked, "rules"), user: owner, errorText: "不能含符号链接"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := filepath.Join(dir, "calls-"+tc.name)
			if err := os.WriteFile(calls, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sh, "-c", program, "managed_paths", tc.rules, tc.am, tc.user, calls, dir)
			output, err := cmd.CombinedOutput()
			if tc.errorText != "" {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(output), tc.errorText) {
					t.Fatalf("exit = %v, output = %s", err, output)
				}
			} else {
				if err != nil {
					t.Fatalf("managed_paths: %v\n%s", err, output)
				}
				var arg, writable string
				if tc.rules != "" {
					arg, writable = "--managed-prometheus-rules-dir \""+tc.rules+"\"", tc.rules
				} else {
					arg, writable = "--managed-alertmanager-file \""+tc.am+"\"", amDir
				}
				if !strings.Contains(string(output), "EXEC_ARGS= "+arg+"\n") ||
					!strings.Contains(string(output), "RW_PATHS=/var/lib/picus-edge \""+writable+"\"\n") {
					t.Fatalf("managed unit arguments: %s", output)
				}
			}
			got, err := os.ReadFile(calls)
			if err != nil || string(got) != tc.calls {
				t.Fatalf("calls = %q (%v), want %q", got, err, tc.calls)
			}
		})
	}
}

// managed_system_dir decides like the Edge's systemDir (edge.TestResolveManagedRejectsSystemDirectories
// holds the same paths), so the installer and the Edge refuse the same directories.
func TestInstallManagedSystemDirectories(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := string(installScript)
	begin, end := strings.Index(script, "# BEGIN managed_paths"), strings.Index(script, "# END managed_paths")
	if begin < 0 || end < begin {
		t.Fatal("install.sh has no managed_paths block")
	}
	program := script[begin:end] + `
for dir in "$@"; do
  if managed_system_dir "$dir"; then echo "$dir yes"; else echo "$dir no"; fi
done
`
	want := map[string]bool{
		"/": true, "/etc": true, "/var/lib": true, "/home/ops": true, "/usr/local/etc": true, "/etc/picus-edge": true,
		"/var/lib/picus-edge/work": true, "/tmp/rules": true, "/etc/ssh": true, "/var/tmp": true, "/run/alertmanager": true,
		"/etc/alertmanager": false, "/etc/prometheus/rules.d/picus": false, "/opt/alertmanager": false, "/home/ops/alerts": false,
		"/var/lib/alertmanager": false, "/etc/systemd/user": false,
	}
	args := []string{"-c", program, "managed_system_dir"}
	for dir := range want {
		args = append(args, dir)
	}
	out, err := exec.Command(sh, args...).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		dir, got, _ := strings.Cut(line, " ")
		if (got == "yes") != want[dir] {
			t.Errorf("managed_system_dir %s = %s, want %v", dir, got, want[dir])
		}
	}
}

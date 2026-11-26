//go:build linux

package devices

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// ownerOf is "<uid>:<gid>" of path, as stat -c %u:%g prints it.
func ownerOf(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	return strconv.FormatUint(uint64(st.Uid), 10) + ":" + strconv.FormatUint(uint64(st.Gid), 10)
}

// uninstallRig runs install.sh's uninstall block under a test root: testdata/uninstall_harness.sh
// puts the installer's paths there, stubs what would change the real system and lays out a full
// install (fixture).
type uninstallRig struct {
	t                *testing.T
	sh, program      string
	root, calls, uid string
}

func newUninstallRig(t *testing.T) *uninstallRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script := string(installScript)
	begin, end := strings.Index(script, "# BEGIN uninstall"), strings.Index(script, "# END uninstall")
	if begin < 0 || end < begin {
		t.Fatal("install.sh has no uninstall block")
	}
	harness, err := os.ReadFile(filepath.Join("testdata", "uninstall_harness.sh"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &uninstallRig{
		t: t, sh: sh, program: "set -eu\n" + script[begin:end] + string(harness),
		root: root, calls: filepath.Join(root, "calls"), uid: strconv.Itoa(os.Getuid()),
	}
}

// run runs the harness with args in a new session, so that no terminal can answer a confirmation.
func (r *uninstallRig) run(args ...string) (string, int) {
	r.t.Helper()
	if err := os.WriteFile(r.calls, nil, 0o600); err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.Command(r.sh, append([]string{"-c", r.program, "uninstall"}, args...)...)
	cmd.Env = append(os.Environ(), "ROOT="+r.root, "CALLS="+r.calls, "EDGE_UID="+r.uid)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	r.t.Fatalf("%v: %v\n%s", args, err, out)
	return "", 0
}

func (r *uninstallRig) mustRun(args ...string) string {
	r.t.Helper()
	out, code := r.run(args...)
	if code != 0 {
		r.t.Fatalf("%v exited %d:\n%s", args, code, out)
	}
	return out
}

func (r *uninstallRig) path(p string) string { return filepath.Join(r.root, p) }

func (r *uninstallRig) exist(want bool, paths ...string) {
	r.t.Helper()
	for _, p := range paths {
		_, err := os.Lstat(r.path(p))
		if got := err == nil; got != want {
			r.t.Errorf("%s exists = %v, want %v (%v)", p, got, want, err)
		}
	}
}

func (r *uninstallRig) logged() string {
	r.t.Helper()
	b, err := os.ReadFile(r.calls)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *uninstallRig) calledWith(want bool, lines ...string) {
	r.t.Helper()
	got := r.logged()
	for _, line := range lines {
		line = strings.ReplaceAll(strings.ReplaceAll(line, "$ROOT", r.root), "$UID", r.uid)
		if strings.Contains(got, line+"\n") != want {
			r.t.Errorf("call %q made = %v, want %v; calls:\n%s", line, !want, want, got)
		}
	}
}

// What the installer writes under the Edge's own names, all gone after any uninstall.
var edgeInstalledPaths = []string{
	"usr/local/bin/picus-edge", "usr/local/bin/picus-edge.previous",
	"etc/systemd/system/picus-edge.service", "etc/systemd/system/picus-edge-restart.socket",
	"etc/systemd/system/picus-edge-restart@.service", "etc/systemd/system/picus-edge-rootshell.socket",
	"etc/systemd/system/picus-edge-rootshell@.service", "etc/systemd/system/multi-user.target.wants/picus-edge.service",
	"etc/systemd/system/picus-edge-change.socket", "etc/systemd/system/picus-edge-change@.service",
	"etc/systemd/system/sockets.target.wants/picus-edge-change.socket", "run/picus-edge-change.sock",
	"etc/systemd/system/sockets.target.wants/picus-edge-restart.socket", "etc/systemd/system/sockets.target.wants/picus-edge-rootshell.socket",
	"etc/systemd/system/nginx.service.d/picus-restart-hook.conf", "etc/systemd/system/app.service.d",
	"run/picus-edge-restart.sock", "run/picus-edge-rootshell.sock", "run/systemd/system/picus-edge-ptyprobe.service",
	"etc/polkit-1/rules.d/50-picus-edge.rules",
}

// What was on the machine before the install, kept by any uninstall.
var preexistingPaths = []string{
	"var/log/app/sub/a.log", "etc/alertmanager/alertmanager.yml", "etc/systemd/system/nginx.service.d/override.conf",
	"etc/prometheus/rules.d/shared/node.yml", "etc/systemd/system/picus-edge.service.d/local.conf",
}

// The default uninstall takes away the service and every grant, and keeps the Edge's identity
// (credential, state, configuration, user) and the rules it wrote, so a reinstall reconnects as the
// same device. Running it again changes nothing and still succeeds.
func TestEdgeUninstallKeepsIdentity(t *testing.T) {
	r := newUninstallRig(t)
	r.mustRun("fixture", "fresh")
	manifest, err := os.ReadFile(r.path("etc/picus-edge/install-manifest"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"created_dir " + r.path("etc/picus-edge"), "created_user picus-edge", "created_group picus-edge",
		"created_dir " + r.path("var/lib/picus-edge"), "uid " + r.uid, "created_dir " + r.path("etc/polkit-1/rules.d")} {
		if !strings.Contains(string(manifest), "\n"+line+"\n") {
			t.Errorf("manifest has no %q:\n%s", line, manifest)
		}
	}
	if info, err := os.Stat(r.path("etc/picus-edge/install-manifest")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("manifest mode: %v %v", info, err)
	}

	out := r.mustRun("uninstall_main", "--yes")
	r.exist(false, edgeInstalledPaths...)
	r.exist(false, "etc/polkit-1/rules.d") // made by the installer and empty again
	r.exist(true, preexistingPaths...)
	r.exist(true, "var/lib/picus-edge/credential.json", "etc/picus-edge/connections.yaml", "etc/picus-edge/install-manifest",
		"fake/user", "fake/group", "etc/prometheus/rules.d/picus/picus-custom.yml", "etc/prometheus/rules.d/shared/picus-custom.yml",
		"etc/alertmanager/alertmanager.yml.picus-previous")
	r.calledWith(true, "systemctl stop picus-edge.service", "systemctl stop picus-edge-rootshell@*.service",
		"systemctl stop picus-edge-change.socket", "systemctl stop picus-edge-change@*.service", "systemctl disable picus-edge-change.socket",
		"systemctl disable picus-edge.service", "systemctl disable picus-edge-rootshell.socket", "systemctl daemon-reload",
		"getfacl -R -p -n -- $ROOT/var/log/app", "getfacl -p -n -- $ROOT/etc/alertmanager")
	if strings.Contains(r.logged(), "chown") || strings.Contains(r.logged(), "userdel") {
		t.Errorf("default uninstall changed owners or users:\n%s", r.logged())
	}
	if !strings.Contains(out, "保留了 "+r.path("etc/prometheus/rules.d/picus")+"/picus-custom.yml") ||
		!strings.Contains(out, "保留了 "+r.path("etc/systemd/system/picus-edge.service.d")) {
		t.Errorf("output does not name what was kept:\n%s", out)
	}

	r.mustRun("uninstall_main", "--yes")
	r.exist(true, "var/lib/picus-edge/credential.json", "etc/picus-edge/install-manifest")
	r.calledWith(true, "getfacl -R -p -n -- $ROOT/var/log/app")
}

// --purge also removes the state, the configuration directory the installer made, the user and
// the files the Edge wrote into managed paths, and hands taken-over paths back to their owners.
// Only what the manifest says the installer made goes: the rest of the machine stays.
func TestEdgeUninstallPurge(t *testing.T) {
	r := newUninstallRig(t)
	r.mustRun("fixture", "fresh")

	// Without a terminal the purge needs the host name; nothing changes before it is given.
	if out, code := r.run("uninstall_main", "--purge", "--yes"); code != 2 || !strings.Contains(out, "--confirm-purge test-host") {
		t.Fatalf("purge without confirmation: exit %d\n%s", code, out)
	}
	if out, code := r.run("uninstall_main", "--purge", "--confirm-purge", "other-host"); code != 2 || !strings.Contains(out, "与主机名 test-host 不一致") {
		t.Fatalf("purge with another host name: exit %d\n%s", code, out)
	}
	if out, code := r.run("uninstall_main"); code != 2 || !strings.Contains(out, "--yes") {
		t.Fatalf("uninstall without confirmation: exit %d\n%s", code, out)
	}
	r.exist(true, edgeInstalledPaths...)
	r.exist(true, "var/lib/picus-edge/credential.json")

	r.mustRun("uninstall_main", "--purge", "--confirm-purge", "test-host")
	r.exist(false, edgeInstalledPaths...)
	r.exist(true, preexistingPaths...)
	r.exist(false, "var/lib/picus-edge", "etc/picus-edge", "fake/user", "fake/group", "run/picus-edge-install.lock",
		"etc/prometheus/rules.d/picus", "etc/prometheus/rules.d/shared/picus-custom.yml",
		"etc/alertmanager/.alertmanager.yml.0123456789abcdef.picus-part")
	r.exist(true, "etc/prometheus/rules.d/shared", "etc/alertmanager/alertmanager.yml.picus-previous", "var/log/app/sub")
	r.calledWith(true, "chown 123:456 $ROOT/etc/prometheus/rules.d/shared", "chown 321 $ROOT/etc/alertmanager/alertmanager.yml",
		"chown 321 $ROOT/etc/alertmanager/alertmanager.yml.picus-previous", "userdel picus-edge", "groupdel picus-edge",
		"getfacl -R -p -n -- $ROOT/var/log/app", "getfacl -p -n -- $ROOT/etc/alertmanager")

	out := r.mustRun("uninstall_main", "--purge", "--confirm-purge", "test-host")
	if !strings.Contains(out, "没有 picus-edge 的安装") {
		t.Errorf("second purge:\n%s", out)
	}
	if got := r.logged(); got != "" {
		t.Errorf("second purge made calls:\n%s", got)
	}
	r.exist(false, "run/picus-edge-install.lock")
}

// Directories that were there before the install stay through a purge: of /etc/picus-edge only the
// manifest goes, and a polkit rules directory keeps its other rules.
func TestEdgeUninstallPurgeKeepsPreexistingDirectories(t *testing.T) {
	r := newUninstallRig(t)
	r.mustRun("fixture", "preexisting")
	manifest, err := os.ReadFile(r.path("etc/picus-edge/install-manifest"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), "created_dir "+r.path("etc/picus-edge")) || strings.Contains(string(manifest), "created_dir "+r.path("etc/polkit-1")) {
		t.Fatalf("manifest claims a directory that was there before:\n%s", manifest)
	}

	out := r.mustRun("uninstall_main", "--purge", "--confirm-purge", "test-host")
	r.exist(false, edgeInstalledPaths...)
	r.exist(false, "etc/picus-edge/install-manifest", "var/lib/picus-edge")
	r.exist(true, "etc/picus-edge/connections.yaml", "etc/polkit-1/rules.d/49-local.rules")
	r.exist(true, preexistingPaths...)
	if !strings.Contains(out, "保留了 "+r.path("etc/picus-edge")) {
		t.Errorf("output does not say /etc/picus-edge was kept:\n%s", out)
	}
	if out := r.mustRun("uninstall_main", "--yes"); !strings.Contains(out, "没有 picus-edge 的安装") {
		t.Errorf("uninstall after purge:\n%s", out)
	}
}

// acls is getfacl's listing of paths and everything under them.
func (r *uninstallRig) acls(paths ...string) string {
	r.t.Helper()
	out, err := exec.Command("getfacl", append([]string{"-R", "-p", "-n"}, paths...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("getfacl: %v\n%s", err, out)
	}
	return string(out)
}

// Uninstall puts back the ACLs the install changed, exactly: an entry the site had given the Edge's
// uid before, access or default, comes back as it was, and where there was none, neither the entry
// nor the mask or default ACL the grant made stays. Entries for anyone else are left alone, by the
// default uninstall and by --purge alike. This runs the real setfacl and getfacl, so it needs the acl
// package and a file system with ACLs.
func TestEdgeUninstallRestoresACLs(t *testing.T) {
	for _, tool := range []string{"setfacl", "getfacl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool + " (acl package)")
		}
	}
	for _, tc := range []struct {
		name  string
		setup [][]string // setfacl arguments, the last one a path under the test root
	}{
		{"access entries", [][]string{
			{"-m", "u:4242:r-x,u:4343:rwx", "clean"}, {"-m", "u:4242:r--", "clean/sub/old.log"}, {"-m", "u:4242:r-x", "am"},
		}},
		{"default entries", [][]string{
			{"-d", "-m", "u:4242:r-x", "clean"}, {"-d", "-m", "u:4242:r-x,g:4343:r-x", "clean/sub"}, {"-d", "-m", "u:4242:r--", "am"},
		}},
		{"no entries", nil},
	} {
		for _, uninstall := range [][]string{{"--yes"}, {"--purge", "--confirm-purge", "test-host"}} {
			t.Run(tc.name+" "+uninstall[0], func(t *testing.T) { testACLRestore(t, tc.setup, uninstall) })
		}
	}
}

// testACLRestore lays out a clean directory and an Alertmanager directory with the setup's ACLs,
// installs twice, uninstalls, and compares.
func testACLRestore(t *testing.T, setup [][]string, uninstall []string) {
	r := newUninstallRig(t)
	r.uid = "4242"
	clean, am := r.path("clean"), r.path("am")
	for _, dir := range []string{"clean/sub", "am"} {
		if err := os.MkdirAll(r.path(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"clean/top.txt", "clean/sub/old.log", "am/alertmanager.yml"} {
		if err := os.WriteFile(r.path(file), []byte("x\n"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("setfacl", "-m", "u:4242:r", r.path("clean/top.txt")).CombinedOutput(); err != nil {
		t.Skipf("no ACLs on this file system: %v %s", err, out)
	}
	if out, err := exec.Command("setfacl", "-b", r.path("clean/top.txt")).CombinedOutput(); err != nil {
		t.Fatalf("setfacl -b: %v %s", err, out)
	}
	for _, args := range setup {
		args = append(append([]string{}, args[:len(args)-1]...), r.path(args[len(args)-1]))
		if out, err := exec.Command("setfacl", args...).CombinedOutput(); err != nil {
			t.Fatalf("setfacl %v: %v %s", args, err, out)
		}
	}
	before := r.acls(clean, am)

	r.mustRun("acl_install", clean, am)
	installed := r.acls(clean, am)
	if !strings.Contains(installed, "default:user:4242:rwx") || strings.Count(installed, "user:4242:rw") < 5 {
		t.Fatalf("install did not grant:\n%s", installed)
	}
	// Files made while the Edge was there inherit its default entry.
	if err := os.WriteFile(r.path("clean/sub/new.log"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	// A rerun records nothing new: the first install's record stays the one to go back to.
	first, err := os.ReadFile(r.path("etc/picus-edge/install-manifest"))
	if err != nil {
		t.Fatal(err)
	}
	r.mustRun("acl_install", clean, am)
	if again, err := os.ReadFile(r.path("etc/picus-edge/install-manifest")); err != nil || string(again) != string(first) {
		t.Errorf("manifest changed on a rerun (%v):\n%s\nfirst:\n%s", err, again, first)
	}

	r.mustRun(append([]string{"uninstall_main"}, uninstall...)...)
	newACL := r.acls(r.path("clean/sub/new.log"))
	if err := os.Remove(r.path("clean/sub/new.log")); err != nil {
		t.Fatal(err)
	}
	if after := r.acls(clean, am); after != before {
		t.Errorf("ACLs after uninstall %v differ from before the install\nbefore:\n%s\nafter:\n%s", uninstall, before, after)
	}
	if strings.Contains(newACL, "4242") {
		t.Errorf("a file made during the install keeps the Edge's entry:\n%s", newACL)
	}
}

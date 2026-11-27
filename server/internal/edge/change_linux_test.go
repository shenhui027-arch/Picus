package edge

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

func linuxChangeFixture(t *testing.T) (actioncatalog.Scope, string, string) {
	t.Helper()
	root := t.TempDir()
	// Match the private directory created by the installer, independent of the test umask.
	backup := filepath.Join(t.TempDir(), "backups")
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "fixture.properties")
	if err := os.WriteFile(target, []byte("limit=1\n"), 0640); err != nil {
		t.Fatal(err)
	}
	return actioncatalog.Scope{
		Actions: true, BackupDir: backup, BackupMaxMB: 8,
		ConfigFiles: []actioncatalog.ConfigGrant{{Path: target, Format: actioncatalog.FormatProperties, Fields: []string{"limit"}}},
	}, root, target
}

func TestBackupDirectoryPermissions(t *testing.T) {
	scope, root, _ := linuxChangeFixture(t)
	ctx := t.Context()
	req := changeHelperRequest{Op: "config.backup", OpID: changeTestOp(15), Args: map[string]string{"root": root}}
	if err := os.Chmod(scope.BackupDir, 0755); err != nil {
		t.Fatal(err)
	}
	if res := executeChangeHelper(ctx, scope, req); !res.Denied || res.Reason != "backup_unavailable" {
		t.Fatalf("helper accepted a non-private backup directory: %+v", res)
	}
	if err := os.Chmod(scope.BackupDir, 0700); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		x := &ChangeExecutor{Executor: &Executor{Scope: scope}}
		if _, err := callChangeHelper(ctx, x, req, nil); err == nil || err.Error() != "helper_unavailable" {
			t.Fatalf("unprivileged Edge used an in-process backup: %v", err)
		}
	}
	entries, err := os.ReadDir(scope.BackupDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused backup left directory entries: %v, %v", entries, err)
	}
}

func linuxSavePoint(t *testing.T, scope actioncatalog.Scope, root, days string) edgeproto.BackupReceipt {
	t.Helper()
	args := map[string]string{"root": root}
	if days != "" {
		args["retention_days"] = days
	}
	res := executeChangeHelper(context.Background(), scope, changeHelperRequest{Op: "config.backup", OpID: changeTestOp(15), Args: args})
	var point edgeproto.BackupReceipt
	if res.Denied || res.ExitCode != 0 || json.Unmarshal(res.Result, &point) != nil || point.ID == "" || point.Root != root {
		t.Fatalf("creating a restore point: %+v", res)
	}
	return point
}

func TestConfigRestoreOnlyTheGivenPoint(t *testing.T) {
	scope, root, file := linuxChangeFixture(t)
	mustWrite := func(value string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(value), 0640); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		raw, err := os.ReadFile(file)
		if err != nil || string(raw) != want {
			t.Fatalf("file=%q want=%q error=%v", raw, want, err)
		}
	}
	owner := func() []int {
		t.Helper()
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		uid, gid, err := changeFileOwner(f)
		if err != nil {
			t.Fatal(err)
		}
		return []int{uid, gid}
	}
	old := linuxSavePoint(t, scope, root, "7")
	oldOwner := owner()
	mustWrite("limit=2\n")
	newer := linuxSavePoint(t, scope, root, "7")
	if old.ID == newer.ID {
		t.Fatal("backups reused an id")
	}
	mustWrite("limit=3\n")
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	req := changeHelperRequest{Op: "config.restore", OpID: changeTestOp(20), Args: map[string]string{
		"root": root, "backup_id": old.ID, "expect": digestChangeBytes([]byte("limit=3\n")),
	}}
	res := executeChangeHelper(context.Background(), scope, req)
	var restored edgeproto.BackupReceipt
	if res.Denied || res.ExitCode != 0 || json.Unmarshal(res.Result, &restored) != nil || restored.ID != old.ID {
		t.Fatalf("restore=%+v", res)
	}
	check("limit=1\n")
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0640 || !reflect.DeepEqual(owner(), oldOwner) {
		t.Fatalf("restore did not preserve ownership or mode: stat=%v error=%v", st, err)
	}
	if _, err := readBackupReceipt(scope.BackupDir, newer.ID); err != nil {
		t.Fatalf("restoring one point altered another: %v", err)
	}

	mustWrite("limit=9\n")
	res = executeChangeHelper(context.Background(), scope, req)
	if !res.Denied || res.Reason != "precondition:config_baseline" {
		t.Fatalf("restored over drift: %+v", res)
	}
	check("limit=9\n")

	old.ExpiresAt = time.Now().Add(-time.Hour)
	if err := os.WriteFile(filepath.Join(scope.BackupDir, old.ID, "receipt.json"), changeTestRaw(old), 0600); err != nil {
		t.Fatal(err)
	}
	req.Args["expect"] = digestChangeBytes([]byte("limit=9\n"))
	res = executeChangeHelper(context.Background(), scope, req)
	if !res.Denied || res.Reason != "backup_expired" {
		t.Fatalf("expired restore point accepted: %+v", res)
	}
	check("limit=9\n")

	symlink := filepath.Join(root, "other.properties")
	if err := os.Symlink(file, symlink); err != nil {
		t.Fatal(err)
	}
	parentLink := filepath.Join(root, "sub")
	if err := os.Symlink(root, parentLink); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{symlink, filepath.Join(parentLink, filepath.Base(file))} {
		files := scope.ConfigFiles[0]
		files.Path = path
		changed := scope
		changed.ConfigFiles = []actioncatalog.ConfigGrant{files}
		res := executeChangeHelper(context.Background(), changed, req)
		if !res.Denied || res.Reason != "config_unsafe" {
			t.Fatalf("symlink path %s accepted: %+v", path, res)
		}
		check("limit=9\n")
	}
}

func TestBackupSweep(t *testing.T) {
	scope, root, _ := linuxChangeFixture(t)
	old := linuxSavePoint(t, scope, root, "")
	if days := old.ExpiresAt.Sub(old.CreatedAt); days != 7*24*time.Hour {
		t.Fatalf("default retention=%v", days)
	}
	newer := linuxSavePoint(t, scope, root, "9")
	held, err := openBackupDir(scope.BackupDir)
	if err != nil {
		t.Fatal(err)
	}
	probe := checkChangeHelperBusy(scope, "config.backup")
	held.Close()
	after := checkChangeHelperBusy(scope, "config.backup")
	if probe.Denied || string(probe.Result) != "true" || after.Denied || string(after.Result) != "false" {
		t.Fatalf("helper lock probe did not reflect the write lock: %+v, %+v", probe, after)
	}
	now := old.ExpiresAt.Add(time.Second)
	incomplete := "bk-" + strings.Repeat("d", 32)
	unfinished := filepath.Join(scope.BackupDir, incomplete)
	if err := os.Mkdir(unfinished, 0700); err != nil {
		t.Fatal(err)
	}
	recent := "bk-" + strings.Repeat("e", 32)
	recentDir := filepath.Join(scope.BackupDir, recent)
	if err := os.Mkdir(recentDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(recentDir, now, now); err != nil {
		t.Fatal(err)
	}
	n, err := sweepBackups(scope.BackupDir, now)
	if err != nil || n != 2 {
		t.Fatalf("swept=%d error=%v", n, err)
	}
	for _, id := range []string{old.ID, incomplete} {
		if _, err := os.Stat(filepath.Join(scope.BackupDir, id)); !os.IsNotExist(err) {
			t.Fatalf("expired point %s retained: %v", id, err)
		}
	}
	for _, id := range []string{newer.ID, recent} {
		if _, err := os.Stat(filepath.Join(scope.BackupDir, id)); err != nil {
			t.Fatalf("unexpired point %s lost: %v", id, err)
		}
	}
}

func TestPackageSwitchUsesOnlyPreplacedFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "fixture.rpm")
	content := []byte("fixture package bytes")
	if err := os.WriteFile(file, content, 0644); err != nil {
		t.Fatal(err)
	}
	sha := digestChangeBytes(content)
	name, installed := "fixture", "0:1-1"
	dependencies, managerCalls := false, 0
	debFile := filepath.Join(dir, "fixture.deb")
	signatureCode := 10
	ops := packageOps{
		manager: "dnf", busy: func(string) bool { return false },
		run: func(ctx context.Context, cwd string, argv []string, out *cappedBuffer) (int, bool) {
			switch argv[0] + " " + argv[1] {
			case "debsig-verify " + debFile:
				if len(argv) != 2 {
					t.Errorf("unexpected verifier argv: %v", argv)
				}
				return signatureCode, false
			case "dpkg-deb -f":
				_, _ = io.WriteString(out, "Package: fixture\nVersion: 2\n")
				return 0, false
			case "dpkg-deb -I":
				return 0, false
			case "rpm -q":
				_, _ = io.WriteString(out, installed)
				return 0, false
			case "rpm -qp":
				if argv[2] == "--scripts" {
					_, _ = io.WriteString(out, "postinstall scriptlet (using /bin/sh):\n")
				} else {
					_, _ = io.WriteString(out, name+" 0:2-1\n")
				}
				return 0, false
			case "dnf --assumeno":
				managerCalls++
				if cwd != dir || !reflect.DeepEqual(argv, []string{"dnf", "--assumeno", "--disablerepo=*", "--setopt=localpkg_gpgcheck=1", "--setopt=install_weak_deps=False", "install", file}) {
					t.Errorf("unexpected command cwd=%s argv=%v", cwd, argv)
				}
				_, _ = io.WriteString(out, "Upgrading:\nfixture x86_64 2-1 @commandline 1k\n")
				if dependencies {
					_, _ = io.WriteString(out, "other x86_64 1-1 @commandline 1k\n")
				}
				_, _ = io.WriteString(out, "Transaction Summary\nOperation aborted.\n")
				return 1, false
			default:
				t.Errorf("unexpected command %v", argv)
				return exitCannotRun, false
			}
		},
	}
	x := &ChangeExecutor{Executor: &Executor{Scope: actioncatalog.Scope{PackageDir: dir, Actions: true, Packages: []string{"fixture"}}}, packageTest: &ops}
	ctx := context.Background()
	checkArtifact := func(version, digest, want string) {
		t.Helper()
		r, refusal := x.findArtifact(ctx, "fixture", version, digest)
		if refusal != want || refusal == "" && (r.File != "fixture.rpm" || r.SHA256 != sha || r.Version != "0:2-1" || !reflect.DeepEqual(r.Scriptlets, []string{"postinstall"})) {
			t.Fatalf("artifact=%+v reason=%s want=%s", r, refusal, want)
		}
	}
	checkArtifact("2", strings.Repeat("a", 64), "artifact_missing")
	name = "other"
	checkArtifact("2", sha, "artifact_mismatch")
	name = "fixture"
	checkArtifact("0:2-1", sha, "")
	checkArtifact("0:2-2", sha, "artifact_mismatch")
	otherFile := filepath.Join(dir, "other.rpm")
	if err := os.WriteFile(otherFile, []byte("other package bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	checkArtifact("2", "", "artifact_ambiguous")
	checkArtifact("2", sha, "")
	if err := os.Remove(otherFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0664); err != nil {
		t.Fatal(err)
	}
	checkArtifact("2", sha, "artifact_unsafe")
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(dir, "data")
	if err := os.Rename(file, hidden); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hidden, file); err != nil {
		t.Fatal(err)
	}
	checkArtifact("2", sha, "artifact_unsafe")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(hidden, file); err != nil {
		t.Fatal(err)
	}

	params := map[string]string{"package": "fixture", "from_version": "1", "to_version": "2", "artifact": sha}
	dependencies = true
	finding := precheckPackage(ctx, x, params)
	if finding.OK || finding.Reason != "transaction_scope" || managerCalls != 1 {
		t.Fatalf("secondary package accepted: %+v, manager calls=%d", finding, managerCalls)
	}
	dependencies = false
	finding = precheckPackage(ctx, x, params)
	if !finding.OK || finding.InstalledVersion != "0:1-1" || finding.Artifact == nil || finding.Artifact.Version != "0:2-1" ||
		!reflect.DeepEqual(finding.Artifact.Transaction, []string{"fixture"}) {
		t.Fatalf("single package rejected: %+v", finding)
	}
	installed = "0:2-1"
	finding = precheckPackage(ctx, x, params)
	if !finding.OK || !finding.AlreadyAt || managerCalls != 2 {
		t.Fatalf("already-at=%+v manager calls=%d", finding, managerCalls)
	}

	for _, tc := range []struct {
		manager string
		want    []string
	}{
		{"dnf", []string{"dnf", "-y", "--disablerepo=*", "--setopt=localpkg_gpgcheck=1", "--setopt=install_weak_deps=False", "install", file}},
		{"yum", []string{"yum", "-y", "--disablerepo=*", "--setopt=localpkg_gpgcheck=1", "localinstall", file}},
		{"apt", []string{"apt-get", "-y", "--no-download", "--no-install-recommends", "-o", "Debug::NoLocking=0", "install", "--allow-downgrades", "./fixture.rpm"}},
	} {
		if args := packageArgv(tc.manager, "install", dir, "fixture.rpm", false); !reflect.DeepEqual(args, tc.want) {
			t.Errorf("%s command=%v want=%v", tc.manager, args, tc.want)
		}
	}
	if err := os.WriteFile(debFile, content, 0644); err != nil {
		t.Fatal(err)
	}
	ops.manager = "apt"
	for _, code := range []int{10, 11, exitNotFound, 0} {
		signatureCode = code
		r, refusal := x.findArtifact(ctx, "fixture", "2", sha)
		if code == 0 {
			if refusal != "" || r.File != "fixture.deb" {
				t.Fatalf("signed DEB rejected: %+v %s", r, refusal)
			}
		} else if refusal != "artifact_untrusted" {
			t.Fatalf("unverifiable DEB accepted with verifier code %d: %+v %s", code, r, refusal)
		}
	}
}

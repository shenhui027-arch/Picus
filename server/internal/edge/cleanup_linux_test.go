package edge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// cleanup runs files.cleanup through RunAction, the way the platform asks for it.
func cleanup(t *testing.T, e *Executor, dir string, days int) edgeproto.ActionResult {
	t.Helper()
	params := map[string]string{"dir": dir, "older_than_days": strconv.Itoa(days)}
	steps, err := actioncatalog.Steps("files.cleanup", params)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(edgeproto.ActionRunParams{Action: "files.cleanup", Params: params, Steps: steps})
	res, err := e.RunAction(context.Background(), raw)
	if err != nil {
		t.Fatalf("cleanup %s: %v", dir, err)
	}
	return res.(edgeproto.ActionResult)
}

func oldFile(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestCleanupNeverLeavesTheRootThroughLinks(t *testing.T) {
	base := t.TempDir()
	root, victim := filepath.Join(base, "root"), filepath.Join(base, "victim")
	year := 365 * 24 * time.Hour
	oldFile(t, filepath.Join(victim, "etc", "passwd"), year)
	oldFile(t, filepath.Join(victim, "top"), year)
	oldFile(t, filepath.Join(root, "data", "stale.log"), year)
	for link, target := range map[string]string{
		filepath.Join(root, "evil"):         victim, // a link on the way to the target
		filepath.Join(root, "data", "jump"): victim, // a link met while walking
		filepath.Join(base, "rootlink"):     root,   // a configured root that is itself a link
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	scope, err := actioncatalog.ParseScope(true, "", root+","+filepath.Join(base, "rootlink"), "")
	if err != nil {
		t.Fatal(err)
	}
	e := &Executor{Scope: scope}

	for _, dir := range []string{filepath.Join(root, "evil", "etc"), filepath.Join(root, "evil"), filepath.Join(base, "rootlink")} {
		res := cleanup(t, e, dir, 1)
		if res.ExitCode == 0 || !strings.Contains(res.Output, "refused") {
			t.Errorf("%s: not refused: %+v", dir, res)
		}
	}
	res := cleanup(t, e, filepath.Join(root, "data"), 1)
	if res.ExitCode != 0 || !strings.Contains(res.Output, "removed 1 files") {
		t.Errorf("data: %+v", res)
	}
	if exists(filepath.Join(root, "data", "stale.log")) {
		t.Error("the stale file inside the root was kept")
	}
	if !exists(filepath.Join(root, "data", "jump")) {
		t.Error("the link itself was removed")
	}
	for _, f := range []string{filepath.Join(victim, "etc", "passwd"), filepath.Join(victim, "top")} {
		if !exists(f) {
			t.Errorf("%s outside the root was deleted", f)
		}
	}
}

func TestCleanupAgeIsStrict(t *testing.T) {
	root := t.TempDir()
	now := time.Now().Truncate(time.Second)
	cutoff := now.Add(-7 * 24 * time.Hour)
	for name, mtime := range map[string]time.Time{"older": cutoff.Add(-time.Second), "exact": cutoff, "newer": cutoff.Add(time.Second)} {
		path := filepath.Join(root, "sub", name)
		oldFile(t, path, 0)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	scope, _ := actioncatalog.ParseScope(true, "", root, "")
	res := cleanup(t, &Executor{Scope: scope, now: func() time.Time { return now }}, root, 7)
	if res.ExitCode != 0 {
		t.Fatalf("%+v", res)
	}
	for name, kept := range map[string]bool{"older": false, "exact": true, "newer": true} {
		if exists(filepath.Join(root, "sub", name)) != kept {
			t.Errorf("%s: kept = %v, want %v (output %q)", name, !kept, kept, res.Output)
		}
	}
}

func TestTimeoutKillsTheProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	res := (&Executor{}).runSteps(context.Background(), execSteps(
		[]string{"sh", "-c", "sleep 30 & echo $! > " + pidFile + "; wait"},
	), 500*time.Millisecond)
	if !res.TimedOut {
		t.Fatalf("got %+v", res)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	// Gone, or a zombie nobody reaps (the test may run under a pid 1 that does not wait).
	dead := func() bool {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return syscall.Kill(pid, 0) == syscall.ESRCH
		}
		fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		return len(fields) > 0 && fields[0] == "Z"
	}
	for deadline := time.Now().Add(3 * time.Second); !dead(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the grandchild %d outlived the timeout", pid)
		}
	}
}

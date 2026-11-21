//go:build linux

package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

func managedCall(t *testing.T, w *managedWriter, target, content string) edgeproto.ManagedWriteResult {
	t.Helper()
	sum := sha256.Sum256([]byte(content))
	raw, _ := json.Marshal(edgeproto.ManagedWriteParams{Target: target, Content: content, SHA256: hex.EncodeToString(sum[:])})
	out, err := w.Write(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return out.(edgeproto.ManagedWriteResult)
}

// The declared file is replaced and the old one kept as .picus-previous; a failed reload puts the
// old one back and reloads again; a symbolic link anywhere on the path is refused untouched.
func TestManagedWriteReplacesRestoresAndRefusesLinks(t *testing.T) {
	t.Run("native", func(t *testing.T) { testManagedWriteReplacement(t, false) })
	t.Run("fallback", func(t *testing.T) {
		oldOpenat2, oldRenameat2, oldFchown := openat2, renameat2, fchown
		t.Cleanup(func() { openat2, renameat2, fchown = oldOpenat2, oldRenameat2, oldFchown })
		openat2 = func(int, string, *unix.OpenHow) (int, error) { return -1, unix.ENOSYS }
		renameat2 = func(int, string, int, string, uint) error { return unix.ENOSYS }
		fchown = func(int, int, int) error { return unix.ENOSYS }
		testManagedWriteReplacement(t, true)
	})
}

func testManagedWriteReplacement(t *testing.T, groupWarning bool) {
	var fail atomic.Bool
	var reloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/-/reload" {
			http.NotFound(w, r)
			return
		}
		reloads.Add(1)
		if fail.CompareAndSwap(true, false) { // the first reload after the bad file fails, the one after restoring succeeds
			http.Error(w, "bad config", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	file := filepath.Join(dir, "alertmanager.yml")
	if err := os.WriteFile(file, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(file, 0o7640); err != nil {
		t.Fatal(err)
	}
	// Temporary test directories are outside the production path allowlist.
	cfg := ManagedConfig{AMFile: file, AMReload: srv.URL + "/-/reload"}
	w := &managedWriter{cfg: cfg, client: srv.Client()}

	if r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "x"); r.Code != edgeproto.ManagedNotDeclared {
		t.Fatalf("undeclared target: %+v", r)
	}
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "new\n"); !r.OK || r.PreviousSHA256 == "" {
		t.Fatalf("write: %+v", r)
	} else if groupWarning && !strings.Contains(r.Message, "无法保留原文件的属组 ") {
		t.Fatalf("group preservation failure was not reported: %+v", r)
	}
	assertFile(t, file, "new\n")
	assertFile(t, file+edgeproto.ManagedPreviousSuffix, "old\n")
	assertManagedMode(t, file, 0o640)

	fail.Store(true)
	before := reloads.Load()
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "broken\n"); r.OK || r.Code != edgeproto.ManagedReloadFailed {
		t.Fatalf("failed reload: %+v", r)
	}
	assertFile(t, file, "new\n")
	if reloads.Load()-before != 2 {
		t.Fatalf("reloads after restore: %d", reloads.Load()-before)
	}

	// A link as the file itself, and a link as a directory on the way.
	outside := filepath.Join(t.TempDir(), "elsewhere.yml")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "evil\n"); r.Code != edgeproto.ManagedUnsafePath {
		t.Fatalf("file link: %+v", r)
	}
	linkDir := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, linkDir); err != nil {
		t.Fatal(err)
	}
	w.cfg.AMFile = filepath.Join(linkDir, "other.yml")
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "evil\n"); r.Code != edgeproto.ManagedUnsafePath {
		t.Fatalf("directory link: %+v", r)
	}
	assertFile(t, outside, "keep\n")
	if _, err := os.Stat(filepath.Join(dir, "other.yml")); !os.IsNotExist(err) {
		t.Fatalf("written through the directory link: %v", err)
	}
}

func TestResolveManagedOnlyLoopbackReload(t *testing.T) {
	for _, reload := range []string{
		"http://10.0.0.5:9093/-/reload", "http://user@127.0.0.1:9093/-/reload", "http://example.com/-/reload",
		"http://localhost:9093/-/reload", "http://127.0.0.2:9093/-/reload",
	} {
		if _, err := ResolveManaged("", "", "/etc/alertmanager/alertmanager.yml", reload); err == nil {
			t.Errorf("%s accepted", reload)
		}
	}
	if _, err := ResolveManaged("/etc/prometheus/../rules", "", "", ""); err == nil {
		t.Error("unclean path accepted")
	}
	cfg, err := ResolveManaged("/etc/prometheus/rules.d/picus", "", "", "")
	if err != nil || cfg.RulesReload != "http://127.0.0.1:9090/-/reload" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if _, err := ResolveManaged("", "", "/etc/alertmanager/alertmanager.yml", "http://[::1]:9093/-/reload"); err != nil {
		t.Fatal(err)
	}
}

func TestResolveManagedRejectsSystemDirectories(t *testing.T) {
	for _, dir := range []string{"/", "/etc", "/var/lib", "/home/ops", "/usr/local/etc", "/etc/picus-edge", "/var/lib/picus-edge/work", "/tmp/rules", "/etc/ssh", "/var/tmp", "/run/alertmanager"} {
		if _, err := ResolveManaged(dir, "", "", ""); err == nil || !strings.Contains(err.Error(), "不能用系统目录") {
			t.Errorf("rules directory %q: %v", dir, err)
		}
		if _, err := ResolveManaged("", "", filepath.Join(dir, "am.yml"), ""); err == nil || !strings.Contains(err.Error(), "不能用系统目录") {
			t.Errorf("Alertmanager directory %q: %v", dir, err)
		}
	}
	for _, dir := range []string{"/etc/alertmanager", "/etc/prometheus/rules.d/picus", "/opt/alertmanager", "/home/ops/alerts", "/var/lib/alertmanager", "/etc/systemd/user"} {
		if _, err := ResolveManaged(dir, "", filepath.Join(dir, "am.yml"), ""); err != nil {
			t.Errorf("dedicated directory %q: %v", dir, err)
		}
	}
}

func TestManagedAlertmanagerLoadedConfiguration(t *testing.T) {
	const oldConfig = "route: {receiver: old}\nreceivers: [{name: old}]\n"
	const newConfig = "route: {receiver: new}\nreceivers: [{name: new}]\n"
	const newMetric = "# TYPE alertmanager_config_hash gauge\nalertmanager_config_hash 1.4017069455017e+13\n"
	badMetric := "alertmanager_config_hash 123\n"
	for _, tc := range []struct {
		name, metric, code string
		unchanged, warning bool
		reloads            int32
	}{
		{name: "matches", metric: newMetric, reloads: 1},
		{name: "mismatch restores", metric: badMetric, code: edgeproto.ManagedNotLoaded, reloads: 2},
		{name: "metrics unavailable", warning: true, reloads: 1},
		{name: "metric missing", metric: "alertmanager_uptime 123\n", warning: true, reloads: 1},
		{name: "unchanged matches", metric: newMetric, code: edgeproto.ManagedAlreadyCurrent, unchanged: true, reloads: 1},
		{name: "unchanged mismatch", metric: badMetric, code: edgeproto.ManagedNotLoaded, unchanged: true, reloads: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reloads, reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/am/-/reload":
					reloads.Add(1)
				case r.Method == http.MethodGet && r.URL.Path == "/am/metrics":
					reads.Add(1)
					if tc.metric == "" {
						http.NotFound(w, r)
					} else {
						_, _ = w.Write([]byte(tc.metric))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			file := filepath.Join(t.TempDir(), "alertmanager.yml")
			before := oldConfig
			if tc.unchanged {
				before = newConfig
			}
			if err := os.WriteFile(file, []byte(before), 0o640); err != nil {
				t.Fatal(err)
			}
			w := &managedWriter{cfg: ManagedConfig{AMFile: file, AMReload: srv.URL + "/am/-/reload"}, client: srv.Client()}
			r := managedCall(t, w, edgeproto.ManagedAlertmanager, newConfig)
			wantOK := tc.code != edgeproto.ManagedNotLoaded
			if r.OK != wantOK || r.Code != tc.code || strings.Contains(r.Message, "未能核对 Alertmanager") != tc.warning {
				t.Fatalf("result = %+v", r)
			}
			want := newConfig
			if !wantOK {
				want = before
			}
			assertFile(t, file, want)
			if reloads.Load() != tc.reloads || reads.Load() != 1 {
				t.Fatalf("reloads = %d, metric reads = %d", reloads.Load(), reads.Load())
			}
		})
	}
}

func TestManagedAlertmanagerFileReferences(t *testing.T) {
	const original = "global: {}\n"
	const inside = "receivers: [{name: local, webhook_configs: [{url_file: ./secrets/hook}]}]\n"
	const outside = "receivers: [{name: local, webhook_configs: [{url_file: /etc/shadow}]}]\n"
	const prior = "receivers: [{name: local, webhook_configs: [{url_file: /run/secrets/x}]}]\n"
	for _, tc := range []struct {
		name, before, content, code string
	}{
		{"inside", original, inside, ""},
		{"outside", original, outside, edgeproto.ManagedOutsideFile},
		{"previous external reference", prior, strings.Replace(prior, "/secrets/x", "/secrets/./x", 1), ""},
		{"invalid YAML", original, "receivers: [", edgeproto.ManagedInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reloads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reloads.Add(1)
			}))
			defer srv.Close()
			file := filepath.Join(t.TempDir(), "alertmanager.yml")
			if err := os.WriteFile(file, []byte(tc.before), 0o640); err != nil {
				t.Fatal(err)
			}
			w := &managedWriter{cfg: ManagedConfig{AMFile: file, AMReload: srv.URL + "/reload"}, client: srv.Client()}
			result := managedCall(t, w, edgeproto.ManagedAlertmanager, tc.content)
			if result.Code != tc.code || result.OK != (tc.code == "") {
				t.Fatalf("result = %+v", result)
			}
			if !result.OK {
				assertFile(t, file, tc.before)
				if reloads.Load() != 0 {
					t.Fatal("reloaded a refused configuration")
				}
			} else {
				assertFile(t, file, tc.content)
			}
		})
	}
}

func TestManagedNewFileModes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	dir := t.TempDir()
	cfg := ManagedConfig{
		RulesDir: dir, RulesReload: srv.URL + "/reload",
		AMFile: filepath.Join(dir, "alertmanager.yml"), AMReload: srv.URL + "/reload",
	}
	w := &managedWriter{cfg: cfg, client: srv.Client()}
	if r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "groups: []\n"); !r.OK {
		t.Fatalf("new rules: %+v", r)
	}
	assertManagedMode(t, filepath.Join(dir, edgeproto.ManagedRulesFile), 0o644)
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "global: {}\n"); !r.OK {
		t.Fatalf("new Alertmanager config: %+v", r)
	}
	assertManagedMode(t, cfg.AMFile, 0o640)
}

func TestManagedRestoreUsesOpenedDirectory(t *testing.T) {
	root := t.TempDir()
	dir, moved := filepath.Join(root, "rules"), filepath.Join(root, "moved")
	file := filepath.Join(dir, edgeproto.ManagedRulesFile)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := replaceManaged(file, "new\n", 0o644, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := restoreManaged(r); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(moved, edgeproto.ManagedRulesFile), "old\n")
	assertFile(t, file, "other\n")
}

// A reload that times out is a failed reload: the previous file is put back and reloaded. When
// putting it back fails too, the answer is restore_failed and the new file stays.
func TestManagedReloadTimeoutAndRestoreFailure(t *testing.T) {
	var mode atomic.Value
	mode.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Swap("") {
		case "slow":
			time.Sleep(500 * time.Millisecond)
		case "lose previous":
			_ = os.Remove(filepath.Join(r.URL.Query().Get("dir"), edgeproto.ManagedRulesFile+edgeproto.ManagedPreviousSuffix))
			http.Error(w, "bad rules", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, edgeproto.ManagedRulesFile)
	if err := os.WriteFile(file, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	client := srv.Client()
	client.Timeout = 100 * time.Millisecond
	w := &managedWriter{cfg: ManagedConfig{RulesDir: dir, RulesReload: srv.URL + "/-/reload?dir=" + dir}, client: client}

	mode.Store("slow")
	if r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "slow\n"); r.OK || r.Code != edgeproto.ManagedReloadFailed {
		t.Fatalf("timed out reload: %+v", r)
	}
	assertFile(t, file, "old\n")

	mode.Store("lose previous")
	if r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "bad\n"); r.OK || r.Code != edgeproto.ManagedRestoreFailed {
		t.Fatalf("restore failure: %+v", r)
	}
	assertFile(t, file, "bad\n")
}

// Without root the Edge cannot read a file whose mode shuts it out, yet the directory grant still
// lets it replace the file: the mode bits stay and no previous digest is reported.
func TestManagedReplacesUnreadableFileWithoutRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file; run this test as an ordinary user")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, edgeproto.ManagedRulesFile)
	if err := os.WriteFile(file, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o200); err != nil {
		t.Fatal(err)
	}
	w := &managedWriter{cfg: ManagedConfig{RulesDir: dir, RulesReload: srv.URL + "/-/reload"}, client: srv.Client()}
	r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "new\n")
	if !r.OK || r.PreviousSHA256 != "" || r.Message != "" {
		t.Fatalf("unreadable file: %+v", r)
	}
	assertManagedMode(t, file, 0o200)
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	assertFile(t, file, "new\n")
}

func assertManagedMode(t *testing.T, file string, mode os.FileMode) {
	t.Helper()
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky); got != mode {
		t.Fatalf("mode of %s = %v, want %v", file, got, mode)
	}
}

func assertFile(t *testing.T, name, want string) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
	}
}

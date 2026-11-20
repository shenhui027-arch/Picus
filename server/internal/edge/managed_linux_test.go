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
	"sync/atomic"
	"testing"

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
	var fail atomic.Bool
	var reloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	cfg, err := ResolveManaged("", "", file, srv.URL+"/-/reload")
	if err != nil {
		t.Fatal(err)
	}
	w := &managedWriter{cfg: cfg, client: srv.Client()}

	if r := managedCall(t, w, edgeproto.ManagedPrometheusRules, "x"); r.Code != edgeproto.ManagedNotDeclared {
		t.Fatalf("undeclared target: %+v", r)
	}
	if r := managedCall(t, w, edgeproto.ManagedAlertmanager, "new\n"); !r.OK || r.PreviousSHA256 == "" {
		t.Fatalf("write: %+v", r)
	}
	assertFile(t, file, "new\n")
	assertFile(t, file+edgeproto.ManagedPreviousSuffix, "old\n")
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v not kept", st.Mode())
	}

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
	for _, reload := range []string{"http://10.0.0.5:9093/-/reload", "http://user@127.0.0.1:9093/-/reload", "http://example.com/-/reload"} {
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
}

func assertFile(t *testing.T, name, want string) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
	}
}

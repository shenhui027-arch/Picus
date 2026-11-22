//go:build linux

package edge

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Several commands at once each keep their entry: add holds a lock over its read, change and write.
func TestConnectionsAddIsLocked(t *testing.T) {
	rootOnly(t)
	file := filepath.Join(trustedDir(t), "connections.yaml")
	const n = 8
	codes := make(chan int, n)
	for i := range n {
		go func() {
			name := "cache-" + string(rune('a'+i))
			code, _, _ := connections(t, file, "pass-"+name+"\n", "add", name, "--component", "redis", "--address", "127.0.0.1:6379", "--password-stdin")
			codes <- code
		}()
	}
	for range n {
		if code := <-codes; code != 0 {
			t.Errorf("an add failed: %d", code)
		}
	}
	all, err := loadConnections(file)
	if err != nil || len(all) != n {
		t.Fatalf("%d of %d entries kept: %v", len(all), n, err)
	}
	for _, c := range all {
		if raw, _ := os.ReadFile(c.PasswordFile); string(raw) != "pass-"+c.Name {
			t.Errorf("%s: password file holds %q", c.Name, raw)
		}
	}
}

// An add whose connections file cannot be written leaves the file and the old password as they
// were, and no new password file behind.
func TestConnectionsAddFailureChangesNothing(t *testing.T) {
	rootOnly(t)
	file := filepath.Join(trustedDir(t), "connections.yaml")
	if code, _, errOut := connections(t, file, "first-pass\n", "add", "cache", "--component", "redis", "--address", "127.0.0.1:6379", "--password-stdin"); code != 0 {
		t.Fatalf("add: %q", errOut)
	}
	before, _ := os.ReadFile(file)
	// An address list too long for the 64 KiB file: the write fails after the password was staged.
	endpoints := make([]string, 5000)
	for i := range endpoints {
		endpoints[i] = "10.0.0.1:9092"
	}
	if code, _, _ := connections(t, file, "second-pass\n", "add", "cache", "--component", "redis", "--address", strings.Join(endpoints, ","), "--password-stdin"); code != 1 {
		t.Fatalf("an add that cannot be written: exit %d", code)
	}
	if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
		t.Error("the connections file changed")
	}
	if raw, _ := os.ReadFile(managedSecret(file, "cache")); string(raw) != "first-pass" {
		t.Errorf("the old password became %q", raw)
	}
	secrets := filepath.Dir(managedSecret(file, "cache"))
	if entries, _ := os.ReadDir(secrets); len(entries) != 1 {
		t.Errorf("left behind in %s: %v", secrets, entries)
	}
}

// What each client is told about TLS, from a connection's tls and ca_file.
func TestConnectTLS(t *testing.T) {
	rootOnly(t)
	dir := trustedDir(t)
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, []byte("-----BEGIN CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	defaults := func(c connection) string {
		t.Helper()
		_, _, cleanup, err := connect(&c, "mysql", "mysql", "127.0.0.1:3306", state)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		raw, _ := io.ReadAll(c.clientFiles[len(c.clientFiles)-1])
		return string(raw)
	}
	if got := defaults(connection{Name: "db", Username: "u"}); !strings.Contains(got, "loose-ssl-mode=VERIFY_CA") || !strings.Contains(got, "loose-ssl-verify-server-cert=1") {
		t.Errorf("MySQL verifies by default:\n%s", got)
	}
	if got := defaults(connection{Name: "db", Username: "u", TLS: "skip-verify"}); !strings.Contains(got, "loose-ssl-mode=REQUIRED") || !strings.Contains(got, "loose-ssl-verify-server-cert=0") {
		t.Errorf("MySQL skip-verify:\n%s", got)
	}
	if got := defaults(connection{Name: "db", Username: "u", TLS: "disable"}); !strings.Contains(got, "loose-ssl-mode=DISABLED") {
		t.Errorf("MySQL disable:\n%s", got)
	}
	if got := defaults(connection{Name: "db", Username: "u", CAFile: ca}); !strings.Contains(got, "ssl-ca=/proc/self/fd/") {
		t.Errorf("MySQL with a CA:\n%s", got)
	}

	args, _, cleanup, err := connect(&connection{Name: "cache", TLS: "skip-verify"}, "redis", "redis-cli", "127.0.0.1:6379", state)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if !slices.Contains(args, "--tls") || !slices.Contains(args, "--insecure") {
		t.Errorf("redis skip-verify: %v", args)
	}
	args, _, cleanup, err = connect(&connection{Name: "cache"}, "redis", "redis-cli", "127.0.0.1:6379", state)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if slices.Contains(args, "--tls") {
		t.Errorf("redis by default: %v", args)
	}
	_, env, cleanup, err := connect(&connection{Name: "pg", CAFile: ca}, "postgres", "psql", "127.0.0.1:5432", state)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if !slices.Contains(env, "PGSSLMODE=verify-ca") || !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "PGSSLROOTCERT=/proc/self/fd/") }) {
		t.Errorf("postgres with a CA: %v", env)
	}

	file := filepath.Join(dir, "connections.yaml")
	for _, args := range [][]string{
		{"add", "k", "--component", "kafka", "--address", "127.0.0.1:9092", "--tls", "verify"},
		{"add", "db", "--component", "mysql", "--address", "127.0.0.1:3306", "--tls", "skip-verify", "--ca-file", ca},
		{"add", "db", "--component", "mysql", "--address", "127.0.0.1:3306", "--tls", "maybe"},
	} {
		if code, _, _ := connections(t, file, "", args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

// Against MySQL with its own self-signed certificate: the default check fails and says what to do;
// the CA file passes (PICUS_TEST_MYSQL_TLS_CA, for a client that checks the chain only) and so does
// skip-verify. PICUS_TEST_MYSQL_TLS_ADDR, _USER and _PASSWORD name the server.
func TestConnectionsTLSAgainstMySQL(t *testing.T) {
	rootOnly(t)
	address, user, password := os.Getenv("PICUS_TEST_MYSQL_TLS_ADDR"), os.Getenv("PICUS_TEST_MYSQL_TLS_USER"), os.Getenv("PICUS_TEST_MYSQL_TLS_PASSWORD")
	if address == "" || user == "" || password == "" {
		t.Skip("PICUS_TEST_MYSQL_TLS_ADDR, PICUS_TEST_MYSQL_TLS_USER and PICUS_TEST_MYSQL_TLS_PASSWORD are not set")
	}
	dir := trustedDir(t)
	file := filepath.Join(dir, "connections.yaml")
	add := func(extra ...string) {
		t.Helper()
		args := append([]string{"add", "orders", "--component", "mysql", "--address", address, "--user", user, "--password-stdin"}, extra...)
		if code, _, errOut := connections(t, file, password+"\n", args...); code != 0 {
			t.Fatalf("add %v: %q", extra, errOut)
		}
	}
	test := func(name string) (int, string) {
		t.Helper()
		code, out, errOut := connections(t, file, "", "test")
		t.Logf("%s:\n%s%s", name, out, errOut)
		if strings.Contains(out+errOut, password) {
			t.Errorf("%s: the password was printed", name)
		}
		return code, out
	}

	add()
	if code, out := test("default"); code != 1 || !strings.Contains(out, "--ca-file") || !strings.Contains(out, "--tls skip-verify") {
		t.Errorf("a self-signed certificate under the default check: %d %q", code, out)
	}
	if source := os.Getenv("PICUS_TEST_MYSQL_TLS_CA"); source != "" {
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		ca := filepath.Join(dir, "mysql-ca.pem")
		if err := os.WriteFile(ca, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		add("--ca-file", ca)
		if code, out := test("ca-file"); code != 0 || !strings.Contains(out, "通过") {
			t.Errorf("with the CA file: %d %q", code, out)
		}
	}
	add("--tls", "skip-verify")
	if code, out := test("skip-verify"); code != 0 || !strings.Contains(out, "通过") {
		t.Errorf("skip-verify: %d %q", code, out)
	}
	if all, _ := loadConnections(file); len(all) != 1 || all[0].TLS != "skip-verify" || all[0].CAFile != "" {
		t.Errorf("kept as %+v", all)
	}
}

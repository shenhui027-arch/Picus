//go:build linux

package edge

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"picus/internal/skilltool"
)

// connections runs one connections subcommand with stdin from a file holding input.
func connections(t *testing.T, file, input string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	in, err := os.CreateTemp(t.TempDir(), "stdin-")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := in.WriteString(input); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code = RunConnections(args, file, in, &out, &errOut)
	return code, out.String(), errOut.String()
}

func mode(t *testing.T, path string) (os.FileMode, uint32) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm(), info.Sys().(*syscall.Stat_t).Uid
}

// add writes what the Edge loads, as root with mode 0600, and keeps the password in its own file;
// list and remove work; nothing printed holds the password.
func TestConnectionsCommand(t *testing.T) {
	rootOnly(t)
	dir := trustedDir(t)
	file := filepath.Join(dir, "connections.yaml")
	const password = "s3cret-pass"
	var printed strings.Builder
	run := func(input string, args ...string) (int, string, string) {
		t.Helper()
		code, out, errOut := connections(t, file, input, args...)
		printed.WriteString(out + errOut)
		return code, out, errOut
	}

	if code, out, errOut := run(password+"\n", "add", "cache", "--component", "redis", "--address", "127.0.0.1:6379", "--password-stdin"); code != 0 || !strings.Contains(out, "connections test cache") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	if perm, uid := mode(t, file); perm != 0o600 || uid != 0 {
		t.Errorf("connections file: %v uid %d", perm, uid)
	}
	secret := managedSecret(file, "cache")
	if perm, uid := mode(t, secret); perm != 0o600 || uid != 0 {
		t.Errorf("password file: %v uid %d", perm, uid)
	}
	if perm, _ := mode(t, filepath.Dir(secret)); perm != 0o700 {
		t.Errorf("secrets directory: %v", perm)
	}
	if raw, _ := os.ReadFile(secret); string(raw) != password {
		t.Errorf("password file holds %q", raw)
	}
	if raw, _ := os.ReadFile(file); strings.Contains(string(raw), password) {
		t.Errorf("the password is in the connections file:\n%s", raw)
	}
	all, err := loadConnections(file)
	if err != nil || len(all) != 1 || all[0].Name != "cache" || all[0].Component != "redis" || all[0].Address != "127.0.0.1:6379" || all[0].PasswordFile != secret {
		t.Fatalf("the Edge loads %+v %v", all, err)
	}

	// The same name again replaces the entry and says so; without a password source it keeps the old one.
	code, _, errOut := run("", "add", "cache", "--component", "redis", "--address", "10.0.0.5:6380")
	if code != 0 || !strings.Contains(errOut, "已存在，已覆盖") || !strings.Contains(errOut, "127.0.0.1:6379") {
		t.Fatalf("overwrite: %d %q", code, errOut)
	}
	if all, _ := loadConnections(file); len(all) != 1 || all[0].Address != "10.0.0.5:6380" || all[0].PasswordFile != secret {
		t.Fatalf("after the overwrite: %+v", all)
	}

	// A password file others can read is refused, and nothing changes.
	loose := filepath.Join(dir, "loose")
	if err := os.WriteFile(loose, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run("", "add", "orders", "--component", "mysql", "--address", "127.0.0.1:3306", "--password-file", loose); code != 1 || !strings.Contains(errOut, "不满足要求") {
		t.Errorf("a password file others can read: %d %q", code, errOut)
	}
	for _, args := range [][]string{
		{"add", "Bad Name", "--component", "redis", "--address", "127.0.0.1:6379"},
		{"add", "x", "--component", "redis", "--address", "nowhere"},
		{"add", "x", "--component", "redis", "--address", "127.0.0.1:6379", "--password-stdin", "--password-file", loose},
		{"add", "x", "--component", "redis", "--address", "127.0.0.1:6379", "--password", password},
	} {
		if code, _, _ := run(password, args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}

	if code, out, _ := run("", "list"); code != 0 || !strings.Contains(out, "cache") || !strings.Contains(out, "10.0.0.5:6380") || !strings.Contains(out, "已设置") {
		t.Errorf("list: %d %q", code, out)
	}
	if code, out, _ := run("", "remove", "cache"); code != 0 || !strings.Contains(out, "已删除") {
		t.Errorf("remove: %d %q", code, out)
	}
	if _, err := os.Stat(secret); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the password file outlived its connection: %v", err)
	}
	if code, _, _ := run("", "remove", "cache"); code != 1 {
		t.Errorf("removing a missing connection: %d", code)
	}
	if all, err := loadConnections(file); err != nil || len(all) != 0 {
		t.Errorf("after remove the Edge loads %+v %v", all, err)
	}
	if code, out, _ := run("", "list"); code != 0 || !strings.Contains(out, "还没有登记连接") {
		t.Errorf("empty list: %d %q", code, out)
	}
	if strings.Contains(printed.String(), password) {
		t.Errorf("the password was printed:\n%s", printed.String())
	}
}

// Only root may change the connections: anyone else is refused before anything is written.
func TestConnectionsCommandNeedsRoot(t *testing.T) {
	rootOnly(t)
	dir := trustedDir(t)
	file := filepath.Join(dir, "connections.yaml")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A copy nobody can run: the test binary's own directory, and /root, are private.
	exe, err := os.MkdirTemp("/tmp", "picus-conn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(exe) })
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(exe, "edge.test")
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	uid, gid := skillNobody()
	for _, sub := range []string{"add", "remove", "list", "test"} {
		args := []string{ConnectionsCommand, sub}
		if sub == "add" {
			args = append(args, "cache", "--component", "redis", "--address", "127.0.0.1:6379", "--password-stdin")
		} else if sub == "remove" {
			args = append(args, "cache")
		}
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"PICUS_TEST_CONNECTIONS_FILE=" + file}
		cmd.Stdin = strings.NewReader("s3cret-pass\n")
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "需要 root") {
			t.Errorf("%s as nobody: %v %q", sub, err, out)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a non-root add wrote the file: %v", err)
	}
}

// test runs the same read-only call a skill tool would against a real server: it passes with the
// right password and fails, saying why, with a wrong one. PICUS_TEST_REDIS_ADDR and
// PICUS_TEST_REDIS_PASSWORD name the server (with redis-cli installed); without them it skips.
func TestConnectionsTestAgainstRedis(t *testing.T) {
	rootOnly(t)
	address, password := os.Getenv("PICUS_TEST_REDIS_ADDR"), os.Getenv("PICUS_TEST_REDIS_PASSWORD")
	if address == "" || password == "" {
		t.Skip("PICUS_TEST_REDIS_ADDR and PICUS_TEST_REDIS_PASSWORD are not set")
	}
	testAgainst(t, "cache", "redis", address, "", password, "PONG")
}

// The same for MySQL: PICUS_TEST_MYSQL_ADDR, PICUS_TEST_MYSQL_USER and PICUS_TEST_MYSQL_PASSWORD,
// with a mysql or mariadb client installed.
func TestConnectionsTestAgainstMySQL(t *testing.T) {
	rootOnly(t)
	address, user, password := os.Getenv("PICUS_TEST_MYSQL_ADDR"), os.Getenv("PICUS_TEST_MYSQL_USER"), os.Getenv("PICUS_TEST_MYSQL_PASSWORD")
	if address == "" || user == "" || password == "" {
		t.Skip("PICUS_TEST_MYSQL_ADDR, PICUS_TEST_MYSQL_USER and PICUS_TEST_MYSQL_PASSWORD are not set")
	}
	testAgainst(t, "orders", "mysql", address, user, password, "SELECT 1")
}

func testAgainst(t *testing.T, name, component, address, user, password, pass string) {
	t.Helper()
	file := filepath.Join(trustedDir(t), "connections.yaml")
	add := []string{"add", name, "--component", component, "--address", address, "--password-stdin"}
	if user != "" {
		add = append(add, "--user", user)
	}
	var printed strings.Builder
	if code, out, errOut := connections(t, file, password+"\n", add...); code != 0 {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	code, out, errOut := connections(t, file, "", "test", name)
	printed.WriteString(out + errOut)
	t.Logf("right password:\n%s%s", out, errOut)
	if code != 0 || !strings.Contains(out, "通过") || !strings.Contains(out, pass) {
		t.Errorf("test with the right password: %d %q %q", code, out, errOut)
	}

	if code, _, errOut := connections(t, file, "wrong-"+password+"\n", add...); code != 0 {
		t.Fatalf("add with a wrong password: %d %q", code, errOut)
	}
	code, out, errOut = connections(t, file, "", "test")
	printed.WriteString(out + errOut)
	t.Logf("wrong password:\n%s%s", out, errOut)
	if code != 1 || !strings.Contains(out, "失败") || !strings.Contains(out, "1 条失败") {
		t.Errorf("test with a wrong password: %d %q %q", code, out, errOut)
	}
	// The reason is the server's own: the line after the verdict is not empty.
	if line := out[strings.Index(out, "失败"):]; !strings.Contains(line, address) || len(strings.TrimSpace(line)) <= len("失败")+len(name)+len(component)+len(address)+4 {
		t.Errorf("no reason given: %q", line)
	}
	if strings.Contains(printed.String(), password) {
		t.Errorf("the password was printed:\n%s", printed.String())
	}
}

// A change made with the command reaches the facts at the next heartbeat, not ten minutes later.
func TestConnectionsChangeSeenAtHeartbeat(t *testing.T) {
	rootOnly(t)
	file := filepath.Join(trustedDir(t), "connections.yaml")
	a := &Agent{SkillTools: SkillToolConfig{Enabled: true, ConnectionsFile: file}}
	if a.skillConnectionsChanged() || a.skillConnectionsChanged() {
		t.Fatal("changed with nothing done")
	}
	if code, _, errOut := connections(t, file, "", "add", "cache", "--component", "redis", "--address", "127.0.0.1:6379"); code != 0 {
		t.Fatalf("add: %q", errOut)
	}
	if !a.skillConnectionsChanged() {
		t.Error("a new connections file was not noticed")
	}
	if a.skillConnectionsChanged() {
		t.Error("changed twice for one change")
	}
}

// Every component's probe passes the checks a skill tool from the platform has to pass.
func TestConnectionProbesAreReadOnlyTools(t *testing.T) {
	for _, component := range skilltool.Components {
		probe, ok := connectionProbes[component]
		if !ok {
			t.Errorf("%s has no probe", component)
			continue
		}
		if problems := skilltool.Check(skilltool.Manifest{Version: skilltool.Version, Tools: []skilltool.Tool{probe.tool}}); len(problems) != 0 {
			t.Errorf("%s: %v", component, problems)
		}
		if v := skilltool.CheckReadOnly(probe.tool); v != nil {
			t.Errorf("%s: %v", component, v)
		}
	}
}

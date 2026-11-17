//go:build linux

package edge

import (
	"bytes"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

// A kernel before 3.17 has no /proc/thread-self, and one before 4.3 no CapAmb line: what such a
// kernel shows is laid out under a directory of its own.
func TestThreadStatusFallback(t *testing.T) {
	root := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := readThreadStatus(root, 42); err == nil {
		t.Fatal("no status file at all, but one was read")
	}
	want := func(rel, name string) {
		t.Helper()
		text, p, err := readThreadStatus(root, 42)
		if err != nil || p != root+"/"+rel || !strings.Contains(text, name) {
			t.Fatalf("read %q from %s (%v), want %s from %s", text, p, err, name, rel)
		}
	}
	write("self/status", "Name:\tleader\nCapInh:\t0000000000000000\n")
	want("self/status", "leader")
	write("self/task/42/status", "Name:\ttask\n")
	want("self/task/42/status", "task")
	write("thread-self/status", "Name:\tthread\n")
	want("thread-self/status", "thread")

	// Only a missing file moves on: one that is there and cannot be read is the answer.
	if err := os.Remove(filepath.Join(root, "thread-self/status")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "thread-self/status"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readThreadStatus(root, 42); err == nil {
		t.Fatal("an unreadable thread-self status was skipped")
	}
}

func TestStatusCapLine(t *testing.T) {
	// The status of a 3.10 kernel: no CapAmb.
	old := "Name:\tpicus-edge\nCapInh:\t0000000000000000\nCapPrm:\t00000000000000e0\nCapEff:\t00000000000000e0\nCapBnd:\t00000000000000e0\n"
	if v, found, err := statusCapLine(old, "CapAmb"); err != nil || found || v != 0 {
		t.Errorf("CapAmb on an old kernel: %x %v %v", v, found, err)
	}
	if v, found, err := statusCapLine(old, "CapEff"); err != nil || !found || v != 0xe0 {
		t.Errorf("CapEff: %x %v %v", v, found, err)
	}
	if _, _, err := statusCapLine("CapAmb:\tzz\n", "CapAmb"); err == nil {
		t.Error("a malformed CapAmb was accepted")
	}
}

// threadCaps reads through capget what the kernel also shows in the thread's status.
func TestThreadCapsAgreesWithProc(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	caps, err := threadCaps()
	if err != nil {
		t.Fatal(err)
	}
	status, err := os.ReadFile("/proc/self/task/" + strconv.Itoa(unix.Gettid()) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]uint64{"CapEff": caps.Effective, "CapPrm": caps.Permitted, "CapInh": caps.Inheritable, "CapAmb": caps.Ambient} {
		want, _, err := statusCapLine(string(status), name)
		if err != nil || got != want {
			t.Errorf("%s: capget %016x, status %016x (%v)", name, got, want, err)
		}
	}
}

// The slave of a pty opened for another user belongs to that user, as grantpt would leave it, and
// the thread that opened it is back on its own file system uid.
func TestOpenPtyOwner(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if caps, err := threadCaps(); err != nil || caps.Effective&(1<<capSetuid) == 0 {
		t.Skip("opening a pty for another user needs CAP_SETUID")
	}
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip(err)
	}
	uid, _ := strconv.Atoi(nobody.Uid)
	master, tty, err := openPty(uid)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer tty.Close()
	if cur, _ := unix.SetfsuidRetUid(-1); cur != os.Geteuid() {
		t.Fatalf("the thread kept file system uid %d", cur)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(tty.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	if int(st.Uid) != uid {
		t.Errorf("the slave belongs to %d, want %d", st.Uid, uid)
	}
	// Bytes pass from the slave to the master untouched.
	if _, err := tty.Write([]byte("p\xffng")); err != nil {
		t.Fatal(err)
	}
	_ = master.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 16)
	n, err := master.Read(buf)
	if err != nil || string(buf[:n]) != "p\xffng" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
}

func TestShellLang(t *testing.T) {
	root := t.TempDir()
	put := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := shellLang(root); got != "" {
		t.Errorf("nothing configured: %q", got)
	}
	// A system LANG that is not UTF-8 is not used, and without C.UTF-8 nothing is set.
	put("etc/locale.conf", "LANG=\"zh_CN.GB18030\"\n")
	if got := shellLang(root); got != "" {
		t.Errorf("non-UTF-8 system locale: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "usr/lib/locale/C.utf8"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := shellLang(root); got != "C.UTF-8" {
		t.Errorf("with C.utf8: %q", got)
	}
	put("etc/default/locale", "# comment\nLANG=de_DE.utf8\n")
	if got := shellLang(root); got != "de_DE.utf8" {
		t.Errorf("Debian style: %q", got)
	}
	put("etc/locale.conf", "LANG=\"en_US.UTF-8\"\n")
	if got := shellLang(root); got != "en_US.UTF-8" {
		t.Errorf("systemd style: %q", got)
	}
	put("etc/locale.conf", "LANG=\"x.UTF-8;id\"\n")
	put("etc/default/locale", "")
	if got := shellLang(root); got != "C.UTF-8" {
		t.Errorf("a malformed LANG was used: %q", got)
	}
}

// shellOutput reads a terminal's output, acknowledging it, until re matches.
func shellOutput(t *testing.T, tt *termTunnel, id string, out *bytes.Buffer, re *regexp.Regexp) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(out.String()); m != nil {
			return m
		}
		env := tt.next()
		if env.Type != edgeproto.TypeTermData {
			t.Fatalf("got %s %s; output so far %q", env.Type, env.Payload, out.String())
		}
		var data edgeproto.TermData
		_ = json.Unmarshal(env.Payload, &data)
		out.Write(data.Data)
		tt.send(edgeproto.TypeTermAck, id, edgeproto.TermAck{Bytes: len(data.Data)})
	}
	t.Fatalf("no %s in %q", re, out.String())
	return nil
}

// Output that is not UTF-8 reaches the server byte for byte.
func TestRealShellRawBytes(t *testing.T) {
	cfg := currentTerminal(t)
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("printf 'R<\\377\\376\\200\\344\\275>\\n'\n")})
		var out bytes.Buffer
		shellOutput(t, tt, "t1", &out, regexp.MustCompile(`R<[^>]+>\r?\n`))
		if !bytes.Contains(out.Bytes(), []byte("R<\xff\xfe\x80\xe4\xbd>")) {
			t.Fatalf("output %q", out.Bytes())
		}
	})
}

// Closing a terminal asks what is left in its session to terminate before it kills it: a job that
// ignores the hangup gets SIGTERM, and one that ignores that too is killed.
func TestRealShellTerminateEscalates(t *testing.T) {
	cfg := currentTerminal(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(dir, "term")
	var polite, stubborn int
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		cmd := "sh -c 'trap \"\" HUP; trap \"echo T > " + mark + "; exit 0\" TERM; while :; do sleep 1; done' & echo P=$!\n" +
			"sh -c 'trap \"\" HUP TERM; while :; do sleep 1; done' & echo S=$!\n"
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte(cmd)})
		var out bytes.Buffer
		m := shellOutput(t, tt, "t1", &out, regexp.MustCompile(`P=(\d+)[\s\S]*S=(\d+)\r?\n`))
		polite, _ = strconv.Atoi(m[1])
		stubborn, _ = strconv.Atoi(m[2])
		time.Sleep(200 * time.Millisecond) // the traps are set
		tt.send(edgeproto.TypeTermClose, "t1", edgeproto.TermClose{Reason: edgeproto.TermReasonClosed})
		deadline := time.Now().Add(10 * time.Second)
		for alive(polite) || alive(stubborn) {
			if time.Now().After(deadline) {
				t.Fatalf("still running after close: %v %v", alive(polite), alive(stubborn))
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	if data, err := os.ReadFile(mark); err != nil || strings.TrimSpace(string(data)) != "T" {
		t.Errorf("the job that ignores SIGHUP never got SIGTERM: %q %v", data, err)
	}
	_ = syscall.Kill(polite, syscall.SIGKILL)
	_ = syscall.Kill(stubborn, syscall.SIGKILL)
}

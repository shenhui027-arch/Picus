//go:build linux

package edge

import (
	"context"
	"encoding/json"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

func TestParseProcStat(t *testing.T) {
	for stat, want := range map[string][2]int{
		"1234 (sleep) S 1 1234 99 34816 0 0": {99, 'S'},
		"77 (a (weird) name) R 1 2 3 4":      {3, 'R'},
		"5 (zombie) Z 1 5 5 0 -1":            {5, 'Z'},
		"8 (spaces in  name ) D 2 8 12 0":    {12, 'D'},
	} {
		sid, state, ok := parseProcStat(stat)
		if !ok || sid != want[0] || int(state) != want[1] {
			t.Errorf("%q: %d %c %v, want %d %c", stat, sid, state, ok, want[0], want[1])
		}
	}
	for _, bad := range []string{"", "1 (x", "1 (x) S 1 2", "1 (x) S 1 2 abc"} {
		if _, _, ok := parseProcStat(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// currentTerminal resolves the terminal switch for the user running the test, with /bin/sh.
func currentTerminal(t *testing.T) TerminalConfig {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	cfg, err := ResolveTerminal(true, u.Username, "/bin/sh", true, DefaultTransferOptions())
	if err != nil {
		t.Skipf("cannot open terminals here: %v", err)
	}
	return cfg
}

// alive reports whether pid is a process that has not exited (a zombie has).
func alive(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, state, ok := parseProcStat(string(data))
	return ok && state != 'Z' && state != 'X'
}

func TestRealShell(t *testing.T) {
	cfg := currentTerminal(t)
	t.Setenv("PICUS_TEST_LEAK", "leaked")
	var shellPID, jobPID int
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		var out strings.Builder
		// readUntil collects output (acknowledging it) until it matches re.
		readUntil := func(re *regexp.Regexp) []string {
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
				tt.send(edgeproto.TypeTermAck, "t1", edgeproto.TermAck{Bytes: len(data.Data)})
			}
			t.Fatalf("no %s in %q", re, out.String())
			return nil
		}
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("echo h''i\n")})
		// The line typed reads h''i, so only the command's output can match (a prompt may come first).
		readUntil(regexp.MustCompile(`hi\r?\n`))

		// The shell's environment is the fixed one, and it holds no descriptor of the Edge's
		// (the test server's sockets live in this process).
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("echo SH=$$ EDGE_LEAK=${PICUS_TEST_LEAK:-none}; ls -l /proc/$$/fd | grep -c socket: ; echo FDS-DONE\n")})
		m := readUntil(regexp.MustCompile(`SH=(\d+) EDGE_LEAK=(\w+)\r?\n(\d+)\r?\nFDS-DONE`))
		shellPID, _ = strconv.Atoi(m[1])
		if m[2] != "none" {
			t.Errorf("the shell inherited the Edge's environment: %s", m[2])
		}
		if m[3] != "0" {
			t.Errorf("the shell holds %s sockets of the Edge's", m[3])
		}

		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("sleep 300 & echo JOB=$!\n")})
		m = readUntil(regexp.MustCompile(`JOB=(\d+)`))
		jobPID, _ = strconv.Atoi(m[1])
		if !alive(shellPID) || !alive(jobPID) {
			t.Fatalf("shell %d or job %d not running", shellPID, jobPID)
		}

		tt.send(edgeproto.TypeTermClose, "t1", edgeproto.TermClose{Reason: edgeproto.TermReasonClosed})
		deadline := time.Now().Add(8 * time.Second)
		for alive(shellPID) || alive(jobPID) {
			if time.Now().After(deadline) {
				t.Fatalf("still running after close: shell %v, background job %v", alive(shellPID), alive(jobPID))
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	if shellPID == 0 || jobPID == 0 {
		t.Fatal("script did not get the pids")
	}
}

func TestRealShellExit(t *testing.T) {
	cfg := currentTerminal(t)
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("exit 7\n")})
		for {
			env := tt.next()
			if env.Type == edgeproto.TypeTermData {
				continue
			}
			var closed edgeproto.TermClose
			_ = json.Unmarshal(env.Payload, &closed)
			if env.Type != edgeproto.TypeTermClose || closed.Reason != edgeproto.TermReasonExit || closed.ExitCode == nil || *closed.ExitCode != 7 {
				t.Fatalf("got %s %s, want exit 7", env.Type, env.Payload)
			}
			return
		}
	})
}

func TestRealShellWindow(t *testing.T) {
	cfg := currentTerminal(t)
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("yes\n")})
		received := 0
		for received < edgeproto.TermWindow {
			env := tt.next()
			var data edgeproto.TermData
			_ = json.Unmarshal(env.Payload, &data)
			received += len(data.Data)
		}
		if received != edgeproto.TermWindow || !tt.quiet(500*time.Millisecond) {
			t.Fatalf("unacknowledged output went past the window (%d bytes or more)", received)
		}
		tt.send(edgeproto.TypeTermAck, "t1", edgeproto.TermAck{Bytes: received})
		if tt.quiet(2 * time.Second) {
			t.Fatal("output did not resume after the ack")
		}
	})
}

// capsOf returns the Cap* lines of a /proc/<pid>/status text, by name.
func capsOf(status string) map[string]uint64 {
	out := map[string]uint64{}
	for _, line := range strings.Split(status, "\n") {
		name, v, ok := strings.Cut(line, ":")
		if !ok || !strings.HasPrefix(name, "Cap") {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64); err == nil {
			out[name] = n
		}
	}
	return out
}

// childCaps runs cat on its own status through runOne, the action executor's path.
func childCaps(t *testing.T) map[string]uint64 {
	t.Helper()
	out := &cappedBuffer{limit: 1 << 16}
	if code, _ := runOne(context.Background(), []string{"cat", "/proc/self/status"}, out); code != 0 {
		t.Fatalf("cat exited %d", code)
	}
	text, _ := out.result()
	caps := capsOf(text)
	if len(caps) < 4 {
		t.Fatalf("no capability lines in %q", text)
	}
	return caps
}

// TestClearInheritableCaps gives the whole process an ambient capability, shows a program started
// through runOne inherits it, then clears and shows that neither any thread of the Edge nor such
// a program keeps any. Run unprivileged (setpriv with ambient CAP_SETUID and friends, like the
// systemd unit), the program's permitted and effective sets must be empty too.
func TestClearInheritableCaps(t *testing.T) {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		t.Fatal(err)
	}
	bit := -1
	for i := range 32 {
		if data[0].Permitted&(1<<i) != 0 {
			bit = i
			break
		}
	}
	if bit >= 0 {
		data[0].Inheritable |= 1 << bit
		_, _, e1 := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
		_, _, e2 := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_RAISE, uintptr(bit))
		if e1 == syscall.ENOTSUP {
			t.Skip("process-wide capability changes need a build without cgo")
		}
		if e1 != 0 || e2 != 0 {
			t.Fatalf("raise capability %d: %v %v", bit, e1, e2)
		}
		if caps := childCaps(t); caps["CapAmb"]&(1<<bit) == 0 {
			t.Fatalf("raised ambient capability %d did not reach the child: %x", bit, caps)
		}
	} else {
		t.Log("no permitted capability to raise; checking the cleared state only")
	}

	if err := ClearInheritableCaps(); err != nil {
		t.Fatal(err)
	}
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		status, err := os.ReadFile("/proc/self/task/" + task.Name() + "/status")
		if err != nil {
			continue // the thread exited
		}
		if caps := capsOf(string(status)); caps["CapInh"] != 0 || caps["CapAmb"] != 0 {
			t.Errorf("thread %s keeps CapInh %x CapAmb %x", task.Name(), caps["CapInh"], caps["CapAmb"])
		}
	}
	caps := childCaps(t)
	want := []string{"CapInh", "CapAmb"}
	if os.Geteuid() != 0 {
		want = append(want, "CapPrm", "CapEff")
	}
	for _, name := range want {
		if caps[name] != 0 {
			t.Errorf("a program started by the Edge holds %s %016x", name, caps[name])
		}
	}
	t.Logf("euid %d, child capabilities after the clear: %v", os.Geteuid(), caps)
}

// TestRealShellAsAnotherUser runs a shell as nobody. Run as root it covers the setuid path; run
// unprivileged with ambient CAP_SETUID, CAP_SETGID and CAP_KILL (as the systemd unit grants them)
// it also shows the shell does not keep those capabilities and its leftovers are still killed.
func TestRealShellAsAnotherUser(t *testing.T) {
	cfg, err := ResolveTerminal(true, "nobody", "/bin/sh", false, DefaultTransferOptions())
	if err != nil {
		t.Skipf("cannot open terminals as nobody here: %v", err)
	}
	if uint32(os.Geteuid()) == cfg.uid {
		t.Skip("the test already runs as nobody")
	}
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", openAs(cfg))
		tt.expectOpened("t1")
		var out strings.Builder
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("sleep 300 & echo U=$(id -u) G=$(id -g) JOB=$! TTY=$(stat -c %u $(tty)); command grep -E '^(Cap|NoNewPrivs)' /proc/$$/status; echo E''ND\n")})
		re := regexp.MustCompile(`U=(\d+) G=(\d+) JOB=(\d+) TTY=(\d+)[\s\S]*\nEND\r?\n`)
		var m []string
		deadline := time.Now().Add(10 * time.Second)
		for m == nil && time.Now().Before(deadline) {
			env := tt.next()
			var data edgeproto.TermData
			_ = json.Unmarshal(env.Payload, &data)
			out.Write(data.Data)
			m = re.FindStringSubmatch(out.String())
		}
		if m == nil {
			t.Fatalf("output %q", out.String())
		}
		if m[1] != strconv.Itoa(int(cfg.uid)) || m[2] != strconv.Itoa(int(cfg.gid)) {
			t.Errorf("shell runs as %s:%s, want %d:%d", m[1], m[2], cfg.uid, cfg.gid)
		}
		if m[4] != m[1] {
			t.Errorf("the shell's terminal belongs to %s, not to the shell's user %s", m[4], m[1])
		}
		// A kernel before 4.3 has no CapAmb line.
		caps := regexp.MustCompile(`(Cap(?:Inh|Prm|Eff|Amb)):\s*([0-9a-f]{16})`).FindAllStringSubmatch(out.String(), -1)
		if len(caps) < 3 {
			t.Fatalf("capability lines %q in %q", caps, out.String())
		}
		for _, c := range caps {
			if strings.Trim(c[2], "0") != "" {
				t.Errorf("the shell holds capabilities: %s %s", c[1], c[2])
			}
		}
		// sudo and su cannot raise it, whatever the unit says (a kernel before 4.10 has no such line).
		if nnp := regexp.MustCompile(`NoNewPrivs:\s*(\d)`).FindStringSubmatch(out.String()); nnp != nil && nnp[1] != "1" {
			t.Errorf("the shell can gain privileges: NoNewPrivs %s", nnp[1])
		}
		job, _ := strconv.Atoi(m[3])
		tt.send(edgeproto.TypeTermClose, "t1", edgeproto.TermClose{Reason: edgeproto.TermReasonClosed})
		for alive(job) {
			if time.Now().After(deadline) {
				t.Fatal("the background job survived the close")
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Logf("uid %s, %q", m[1], caps)
	})
}

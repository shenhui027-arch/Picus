//go:build linux

package edge

import (
	"encoding/json"
	"os"
	"os/user"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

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
	cfg, err := ResolveTerminal(true, u.Username, "/bin/sh", true)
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
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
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
		readUntil(regexp.MustCompile(`\nhi\r?\n`))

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
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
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
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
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

// TestDropInheritableCaps checks that a thread that held ambient capabilities has none after the
// drop, so a shell forked from it cannot keep them across exec.
func TestDropInheritableCaps(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // never unlocked: this thread's capabilities are changed
		hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		var data [2]unix.CapUserData
		if err := unix.Capget(&hdr, &data[0]); err != nil {
			t.Error(err)
			return
		}
		if data[0].Permitted&(1<<unix.CAP_CHOWN) == 0 {
			t.Log("no CAP_CHOWN to raise; checking the drop only")
		} else {
			data[0].Inheritable |= 1 << unix.CAP_CHOWN
			if err := unix.Capset(&hdr, &data[0]); err == nil {
				_ = unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_RAISE, unix.CAP_CHOWN, 0, 0)
			}
		}
		if err := dropInheritableCaps(); err != nil {
			t.Error(err)
			return
		}
		status, err := os.ReadFile("/proc/thread-self/status")
		if err != nil {
			t.Error(err)
			return
		}
		for _, line := range strings.Split(string(status), "\n") {
			for _, key := range []string{"CapInh:", "CapAmb:"} {
				if v, ok := strings.CutPrefix(line, key); ok && strings.Trim(strings.TrimSpace(v), "0") != "" {
					t.Errorf("%s %s after the drop", key, strings.TrimSpace(v))
				}
			}
		}
	}()
	<-done
}

// TestRealShellAsAnotherUser runs a shell as nobody. Run as root it covers the setuid path; run
// unprivileged with ambient CAP_SETUID, CAP_SETGID and CAP_KILL (as the systemd unit grants them)
// it also shows the shell does not keep those capabilities and its leftovers are still killed.
func TestRealShellAsAnotherUser(t *testing.T) {
	cfg, err := ResolveTerminal(true, "nobody", "/bin/sh", false)
	if err != nil {
		t.Skipf("cannot open terminals as nobody here: %v", err)
	}
	if uint32(os.Geteuid()) == cfg.uid {
		t.Skip("the test already runs as nobody")
	}
	termScript(t, cfg, startShell, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		tt.expectOpened("t1")
		var out strings.Builder
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("sleep 300 & echo U=$(id -u) G=$(id -g) JOB=$!; grep ^Cap /proc/$$/status; echo E''ND\n")})
		re := regexp.MustCompile(`U=(\d+) G=(\d+) JOB=(\d+)[\s\S]*\nEND\r?\n`)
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
		caps := regexp.MustCompile(`(Cap(?:Inh|Prm|Eff|Amb)):\s*([0-9a-f]{16})`).FindAllStringSubmatch(out.String(), -1)
		if len(caps) != 4 {
			t.Fatalf("capability lines %q in %q", caps, out.String())
		}
		for _, c := range caps {
			if strings.Trim(c[2], "0") != "" {
				t.Errorf("the shell holds capabilities: %s %s", c[1], c[2])
			}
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

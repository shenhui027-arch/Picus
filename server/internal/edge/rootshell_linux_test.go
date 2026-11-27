//go:build linux

package edge

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/changes"
)

// fakeSocketUnit listens where the Edge looks for the helper and, like picus-edge-rootshell.socket
// with Accept=yes, starts this test binary as the helper for every connection, the connection as its
// stdin and stdout. It returns the helpers' exits.
func fakeSocketUnit(t *testing.T) <-chan error {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rootshell.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old := RootShellSocket
	RootShellSocket = path
	exits := make(chan error, 8)
	t.Cleanup(func() { ln.Close(); RootShellSocket = old })
	go func() {
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			file, err := conn.File()
			conn.Close()
			if err != nil {
				exits <- err
				continue
			}
			cmd := exec.Command(exe, RootShellCommand)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = file, file, os.Stderr
			if err := cmd.Start(); err != nil {
				exits <- err
				file.Close()
				continue
			}
			file.Close()
			go func() { exits <- cmd.Wait() }()
		}
	}()
	return exits
}

// readShell reads the shell's output until re matches, for at most 10 seconds.
func readShell(t *testing.T, r io.Reader, re *regexp.Regexp) []string {
	t.Helper()
	var out strings.Builder
	buf := make([]byte, 4096)
	deadline := time.Now().Add(10 * time.Second)
	got := make(chan []string, 1)
	go func() {
		for time.Now().Before(deadline) {
			n, err := r.Read(buf)
			out.Write(buf[:n])
			if m := re.FindStringSubmatch(out.String()); m != nil {
				got <- m
				return
			}
			if err != nil {
				break
			}
		}
		got <- nil
	}()
	select {
	case m := <-got:
		if m == nil {
			t.Fatalf("output %q", out.String())
		}
		return m
	case <-time.After(11 * time.Second):
		t.Fatal("no output from the root shell")
		return nil
	}
}

// TestRealRootShellHelper runs the real helper process: the shell it starts is root, the Edge only
// holds the pty, and the whole session dies when the Edge hangs up or the grant's time is over.
func TestRealRootShellHelper(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the helper runs as root")
	}
	exits := fakeSocketUnit(t)

	proc, shell, _, err := startRootShell(100, 30, time.Minute, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(shell, "/") {
		t.Errorf("shell %q", shell)
	}
	if _, err := proc.Write([]byte("sleep 300 & echo U=$(id -u) G=$(id -g) JOB=$! SIZE=$(stty size); command grep -E '^(CapEff|CapBnd)' /proc/$$/status; echo E''ND\n")); err != nil {
		t.Fatal(err)
	}
	m := readShell(t, proc, regexp.MustCompile(`U=(\d+) G=(\d+) JOB=(\d+) SIZE=(\d+ \d+)\s+CapEff:\s*([0-9a-f]+)\s+CapBnd:\s*([0-9a-f]+)[\s\S]*\nEND`))
	if m[1] != "0" || m[2] != "0" {
		t.Errorf("shell runs as %s:%s, want root", m[1], m[2])
	}
	if m[4] != "30 100" {
		t.Errorf("window size %q", m[4])
	}
	// Root with every capability the bounding set allows: a real root shell, not a crippled one.
	if m[5] != m[6] || strings.Trim(m[5], "0") == "" {
		t.Errorf("CapEff %s, CapBnd %s", m[5], m[6])
	}
	job, _ := strconv.Atoi(m[3])
	if err := proc.Resize(120, 40); err != nil {
		t.Error(err)
	}

	// The Edge hangs up: the helper ends everything in the session and exits.
	proc.Terminate()
	deadline := time.Now().Add(10 * time.Second)
	for alive(job) {
		if time.Now().After(deadline) {
			t.Fatal("the background job survived the hang-up")
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-exits:
		if err != nil {
			t.Errorf("helper exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the helper did not exit")
	}

	// The helper's own clock ends a shell even while the Edge stays connected.
	proc, _, _, err = startRootShell(80, 24, time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	select {
	case <-proc.Exited():
		if d := time.Since(start); d > 6*time.Second {
			t.Errorf("ended after %v", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the helper did not end the shell at its time")
	}
	if code := proc.Terminate(); code != -1 {
		t.Errorf("exit code %d of a shell ended by time", code)
	}
	<-exits

	for _, request := range []string{
		"open 80 24 999999",
		"open 80 24 60 capture /tmp/example.bash",
		"open 80 24 60 capture 'echo sample'",
		"open 80 24 60 capture ROOTCAP /tmp/example.bash",
		"open 80 24 60 capture " + strings.Repeat("A", maxRootShellNonce+1),
	} {
		conn, err := net.DialTimeout("unix", RootShellSocket, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(conn, request+"\n"); err != nil {
			t.Fatal(err)
		}
		reply, err := io.ReadAll(conn)
		if string(reply) != "error invalid_request\n" || err != nil {
			t.Errorf("request %q: reply %q, err %v", request, reply, err)
		}
	}
}

func TestRealRootShellCapture(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the helper runs as root")
	}
	fakeSocketUnit(t)
	for _, tc := range []struct{ name, nonce string }{
		{name: "unlinked"},
		{name: "linked", nonce: "ROOTCAP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, shell, capture, err := startRootShell(80, 24, time.Minute, tc.nonce)
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Terminate()
			wantArgs := []string{"-" + filepath.Base(shell)}
			wantCapture := ""
			if tc.nonce != "" {
				if filepath.Base(shell) != "bash" {
					t.Skipf("the root shell is %q", shell)
				}
				wantArgs = []string{shell, "--rcfile", "/proc/self/fd/3", "-i"}
				wantCapture = "bash"

				prefix := regexp.QuoteMeta("\x1b]6973;" + tc.nonce + ";D;")
				readShell(t, proc, regexp.MustCompile(prefix+`0;[A-Za-z0-9+/=]+\x07`))
				const command = "cd / && false"
				if _, err := io.WriteString(proc, command+"\n"); err != nil {
					t.Fatal(err)
				}
				var out bytes.Buffer
				readShell(t, io.TeeReader(proc, &out), regexp.MustCompile(prefix+`1;[A-Za-z0-9+/=]+\x07`))
				events := changes.NewParser(tc.nonce).Feed(out.Bytes(), time.Now())
				if len(events) != 1 || events[0].Kind != changes.KindCommand ||
					events[0].Command != command || events[0].Cwd != "/" ||
					events[0].ExitCode == nil || *events[0].ExitCode != 1 {
					t.Fatalf("capture: %+v, output %q", events, out.Bytes())
				}
			}
			if capture != wantCapture {
				t.Errorf("capture mode %q, want %q", capture, wantCapture)
			}

			// Linux exposes the initial exec environment even after the hook unsets the nonce.
			if _, err := io.WriteString(proc, "printf 'PI''D=%s\\n' \"$$\"\n"); err != nil {
				t.Fatal(err)
			}
			pid := readShell(t, proc, regexp.MustCompile(`PID=(\d+)\r?\n`))[1]
			args, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00"); !slices.Equal(got, wantArgs) {
				t.Errorf("shell args %q, want %q", got, wantArgs)
			}
			env, err := os.ReadFile(filepath.Join("/proc", pid, "environ"))
			if err != nil {
				t.Fatal(err)
			}
			const key = "PICUS_CAPTURE_NONCE="
			wantEnv := ""
			if tc.nonce != "" {
				wantEnv = key + tc.nonce
			}
			var gotEnv string
			for _, entry := range strings.Split(string(env), "\x00") {
				if strings.HasPrefix(entry, key) {
					gotEnv = entry
					break
				}
			}
			if gotEnv != wantEnv {
				t.Errorf("shell nonce env %q, want %q", gotEnv, wantEnv)
			}
		})
	}
}

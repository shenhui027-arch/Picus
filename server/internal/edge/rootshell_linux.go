//go:build linux

package edge

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

const maxRootShellNonce = 64

// A nonce is an OSC identifier, so it cannot contain protocol or OSC delimiters.
func validRootShellNonce(nonce string) bool {
	return len(nonce) > 0 && len(nonce) <= maxRootShellNonce && !strings.ContainsFunc(nonce, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '-' || r == '_')
	})
}

// RunRootShell serves one root shell on the socket systemd supplied as stdin.
func RunRootShell(conn *os.File) int {
	if os.Geteuid() != 0 {
		_, _ = io.WriteString(conn, "error 需要以 root 运行\n")
		return 1
	}
	raw, err := net.FileConn(conn)
	if err != nil {
		return 1
	}
	defer raw.Close()
	socket, ok := raw.(*net.UnixConn)
	if !ok {
		return 1
	}
	if err := socket.SetReadDeadline(time.Now().Add(HelperRequestWait)); err != nil {
		return 1
	}
	reader := bufio.NewReader(socket)
	line, err := readLine(reader, 64+len(" capture ")+maxRootShellNonce)
	fields := strings.Fields(string(line))
	if err != nil || (len(fields) != 4 && len(fields) != 6) || fields[0] != "open" ||
		len(fields) == 6 && (fields[4] != "capture" || !validRootShellNonce(fields[5])) {
		_, _ = io.WriteString(socket, "error invalid_request\n")
		return 0
	}
	cols, colErr := strconv.Atoi(fields[1])
	rows, rowErr := strconv.Atoi(fields[2])
	seconds, secErr := strconv.Atoi(fields[3])
	if colErr != nil || rowErr != nil || secErr != nil || seconds < 1 || seconds > int(edgeproto.TermMaxWindow/time.Second) {
		_, _ = io.WriteString(socket, "error invalid_request\n")
		return 0
	}
	if err := socket.SetReadDeadline(time.Time{}); err != nil {
		return 1
	}
	cols, rows = clampSize(cols, rows)

	passwd, _ := os.ReadFile("/etc/passwd")
	shells, _ := os.ReadFile("/etc/shells")
	entry, _ := lookupPasswd(string(passwd), "root")
	var shell string
	for _, candidate := range []string{entry.shell, "/bin/sh"} {
		if !listedShell(string(shells), candidate) {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			shell = candidate
			break
		}
	}
	if shell == "" {
		_, _ = io.WriteString(socket, "error no_shell\n")
		return 0
	}
	home := entry.home
	if home == "" {
		home = "/root"
	}
	master, tty, err := openPty(-1)
	if err != nil {
		_, _ = fmt.Fprintf(socket, "error open pty: %v\n", err)
		return 1
	}
	if err := setWinsize(master, cols, rows); err != nil {
		master.Close()
		tty.Close()
		_, _ = fmt.Fprintf(socket, "error set window size: %v\n", err)
		return 1
	}
	cmd := loginShellCmd("root", home, shell, tty)
	var hook *os.File
	if len(fields) == 6 && filepath.Base(shell) == "bash" {
		hook = useShellHook(cmd, fields[5])
	}
	err = cmd.Start()
	if hook != nil {
		hook.Close()
	}
	tty.Close() // the shell has its own copies of the slave
	if err != nil {
		master.Close()
		_, _ = fmt.Fprintf(socket, "error start shell: %v\n", err)
		return 1
	}
	p := &ptyShell{cmd: cmd, master: master, exited: make(chan struct{})}
	go p.watch() // keep the pid reserved until after the session sweep
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()

	status := "ok"
	if hook != nil {
		status = "ok-capture"
	}
	reply := []byte(status + " " + shell + "\n")
	rights := unix.UnixRights(int(master.Fd()))
	n, oobn, err := socket.WriteMsgUnix(reply, rights, nil)
	master.Close()
	sent := err == nil && n == len(reply) && oobn == len(rights)
	if sent {
		disconnected := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, reader)
			close(disconnected)
		}()
		select {
		case <-p.exited:
		case <-disconnected:
		case <-timer.C:
		}
	}

	pid := cmd.Process.Pid
	_ = unix.Kill(-pid, unix.SIGHUP)
	select {
	case <-p.exited:
	case <-time.After(hangupGrace):
	}
	terminateSession(pid, termGrace)
	killSession(pid)
	_ = cmd.Wait()
	// systemd also removes any processes left in this instance's cgroup, even if they called setsid.
	if !sent {
		return 1
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	_, _ = fmt.Fprintf(socket, "exit %d\n", code)
	return 0
}

func startRootShell(cols, rows int, limit time.Duration, nonce string) (shellProcess, string, string, error) {
	if nonce != "" && !validRootShellNonce(nonce) {
		return nil, "", "", errors.New("invalid root shell capture nonce")
	}
	raw, err := net.DialTimeout("unix", RootShellSocket, 5*time.Second)
	if err != nil {
		return nil, "", "", fmt.Errorf("connect to root shell helper: %w", err)
	}
	conn := raw.(*net.UnixConn)
	var fds []int
	keep := false
	defer func() {
		if !keep {
			for _, fd := range fds {
				_ = unix.Close(fd)
			}
			conn.Close()
		}
	}()
	seconds := max(1, int(math.Ceil(min(limit, edgeproto.TermMaxWindow).Seconds())))
	request := fmt.Sprintf("open %d %d %d", cols, rows, seconds)
	if nonce != "" {
		request += " capture " + nonce
	}
	if _, err := io.WriteString(conn, request+"\n"); err != nil {
		return nil, "", "", fmt.Errorf("request root shell: %w", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return nil, "", "", err
	}

	const maxLine = 512
	var data [maxLine + 1]byte // space for the newline as well
	oob := make([]byte, unix.CmsgSpace(4))
	var used, lineEnd int
	for {
		// On Linux ReadMsgUnix receives descriptors close-on-exec.
		n, oobn, flags, _, err := conn.ReadMsgUnix(data[used:], oob)
		if oobn > 0 {
			messages, err := unix.ParseSocketControlMessage(oob[:oobn])
			if err != nil {
				return nil, "", "", fmt.Errorf("read root shell helper control message: %w", err)
			}
			for _, msg := range messages {
				rights, err := unix.ParseUnixRights(&msg)
				if err == nil {
					fds = append(fds, rights...)
				}
			}
		}
		if flags&unix.MSG_CTRUNC != 0 {
			return nil, "", "", errors.New("truncated control message from root shell helper")
		}
		if err != nil {
			return nil, "", "", fmt.Errorf("read root shell helper response: %w", err)
		}
		used += n
		lineEnd = bytes.IndexByte(data[:used], '\n')
		if lineEnd >= 0 {
			break
		}
		if used == len(data) {
			return nil, "", "", errors.New("root shell helper response line too long")
		}
	}
	line := string(data[:lineEnd])
	if why, ok := strings.CutPrefix(line, "error "); ok {
		return nil, "", "", fmt.Errorf("root shell helper: %s", why)
	}
	status, shell, ok := strings.Cut(line, " ")
	if !ok || (status != "ok" && status != "ok-capture") || shell == "" || len(fds) != 1 {
		return nil, "", "", fmt.Errorf("invalid root shell helper response: %q (%d descriptors)", line, len(fds))
	}
	var capture string
	if status == "ok-capture" {
		capture = "bash"
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return nil, "", "", err
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		return nil, "", "", fmt.Errorf("set root pty nonblocking: %w", err)
	}
	p := &rootShell{
		conn: conn, master: os.NewFile(uintptr(fds[0]), "/dev/ptmx"),
		exited: make(chan struct{}), code: -1,
	}
	keep = true
	reader := bufio.NewReader(io.MultiReader(bytes.NewReader(data[lineEnd+1:used]), conn))
	go func() {
		defer close(p.exited)
		for {
			line, err := readLine(reader, maxLine)
			if err != nil {
				return
			}
			if value, ok := strings.CutPrefix(string(line), "exit "); ok {
				if code, err := strconv.Atoi(value); err == nil {
					p.code = code
					return
				}
			}
		}
	}()
	return p, shell, capture, nil
}

// rootShell is a root shell the helper runs: the Edge holds the pty master and the connection;
// the helper holds the shell, and ends it when the connection ends.
type rootShell struct {
	conn   *net.UnixConn
	master *os.File
	exited chan struct{} // closed when the helper said exit, or the connection ended
	code   int           // from the "exit <code>" line; -1 otherwise
	once   sync.Once
}

func (p *rootShell) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *rootShell) Write(b []byte) (int, error) { return p.master.Write(b) }
func (p *rootShell) Resize(cols, rows int) error { return setWinsize(p.master, cols, rows) }
func (p *rootShell) Exited() <-chan struct{}     { return p.exited }

func (p *rootShell) Terminate() int {
	p.once.Do(func() {
		_ = p.master.Close()
		_ = p.conn.Close()
	})
	select {
	case <-p.exited:
		return p.code
	case <-time.After(reapWait):
		return -1
	}
}

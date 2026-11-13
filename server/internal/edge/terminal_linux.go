//go:build linux

package edge

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const (
	// hangupGrace is how long a hung-up shell gets to exit before its whole session is killed.
	hangupGrace = 2 * time.Second
	// reapWait bounds the wait for a killed shell to exit, should killing it have failed.
	reapWait  = 5 * time.Second
	shellPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

func resolveTerminalHost(user, shell string, allowRoot bool) (TerminalConfig, error) {
	var files [3]string
	for i, name := range []string{"/etc/passwd", "/etc/shells", "/etc/group"} {
		data, err := os.ReadFile(name)
		if err != nil {
			return TerminalConfig{}, fmt.Errorf("读取 %s 失败：%w", name, err)
		}
		files[i] = string(data)
	}
	cfg, err := resolveTerminalScope(user, shell, allowRoot, files[0], files[1], files[2])
	if err != nil {
		return TerminalConfig{}, err
	}
	info, err := os.Stat(cfg.Shell)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return TerminalConfig{}, fmt.Errorf("shell %s 不是可执行的普通文件", cfg.Shell)
	}
	euid := os.Geteuid()
	// A shell under the Edge's own account could read the device credential in the state directory
	// and signal the Edge. Root as root is the owner's explicit --terminal-allow-root.
	if euid != 0 && uint32(euid) == cfg.uid {
		return TerminalConfig{}, fmt.Errorf("终端用户 %s 就是 Edge 自己的运行用户：终端里能读到设备凭据，请指定另一个系统用户", user)
	}
	if euid != 0 {
		status, err := os.ReadFile("/proc/self/status")
		if err != nil {
			return TerminalConfig{}, fmt.Errorf("读取 /proc/self/status 失败：%w", err)
		}
		missing, err := missingCaps(string(status))
		if err != nil {
			return TerminalConfig{}, err
		}
		if len(missing) > 0 {
			return TerminalConfig{}, fmt.Errorf("终端用户 %s 不是 Edge 自己的运行用户，Edge 需要能力 %s 才能以它启动 shell 并在结束时清理进程（用 install.sh --allow-terminal 安装会授予）", user, strings.Join(missing, "、"))
		}
	}
	return cfg, nil
}

// ClearInheritableCaps empties the ambient and inheritable capability sets of every thread of the
// Edge, keeping the permitted and effective ones. The unit grants the Edge's capabilities as
// ambient ones, and those, unlike the permitted set, survive an exec by a non-root user: left in
// place, every program the Edge starts (systemctl, lldpcli, a terminal's shell) would hold
// CAP_SETUID and could make itself root. main calls this once at startup, before anything runs.
//
// It needs the whole-process syscall Go only offers without cgo; the Edge is built with
// CGO_ENABLED=0, and a cgo build fails here (ENOTSUP) rather than start with the leak.
func ClearInheritableCaps() error {
	// EINVAL: a kernel older than 4.3 has no ambient set, so there is nothing to clear.
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0); errno != 0 && errno != syscall.EINVAL {
		return fmt.Errorf("clear ambient capabilities: %w", errno)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return fmt.Errorf("read capabilities: %w", err)
	}
	data[0].Inheritable, data[1].Inheritable = 0, 0
	// Every thread has the same sets (none is ever changed alone), so one capget serves them all.
	_, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
	runtime.KeepAlive(&hdr)
	runtime.KeepAlive(&data)
	if errno != 0 {
		return fmt.Errorf("clear inheritable capabilities: %w", errno)
	}
	return nil
}

// inheritableCapsClear reports whether the calling thread has empty ambient and inheritable sets.
func inheritableCapsClear() (bool, error) {
	status, err := os.ReadFile("/proc/thread-self/status")
	if err != nil {
		return false, err
	}
	seen := 0
	for _, line := range strings.Split(string(status), "\n") {
		for _, key := range []string{"CapInh:", "CapAmb:"} {
			if v, ok := strings.CutPrefix(line, key); ok {
				seen++
				if strings.Trim(strings.TrimSpace(v), "0") != "" {
					return false, nil
				}
			}
		}
	}
	return seen == 2, nil
}

// startShell starts cfg's login shell on a new pty. It refuses to while the Edge still has
// capabilities a shell would inherit, should ClearInheritableCaps not have run.
func startShell(cfg TerminalConfig, cols, rows int) (shellProcess, error) {
	// The check and the fork happen on the same thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	clear, err := inheritableCapsClear()
	if err != nil {
		return nil, fmt.Errorf("read capabilities: %w", err)
	}
	if !clear {
		return nil, errors.New("the Edge still holds ambient or inheritable capabilities; ClearInheritableCaps has not run")
	}
	p, err := spawnShell(cfg, cols, rows)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// openPty opens a pty pair. The master is made non-blocking and handed to Go's poller, so closing
// it interrupts a Read or Write in progress (the pty library's own ioctls put it in blocking mode).
func openPty() (master, tty *os.File, err error) {
	p, tty, err := pty.Open()
	if err != nil {
		return nil, nil, err
	}
	fd, err := unix.FcntlInt(p.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	p.Close()
	if err == nil {
		err = unix.SetNonblock(fd, true)
	}
	if err != nil {
		tty.Close()
		return nil, nil, err
	}
	return os.NewFile(uintptr(fd), "/dev/ptmx"), tty, nil
}

func setWinsize(master *os.File, cols, rows int) error {
	rc, err := master.SyscallConn()
	if err != nil {
		return err
	}
	ws := &unix.Winsize{Col: uint16(cols), Row: uint16(rows)}
	var ioctlErr error
	if err := rc.Control(func(fd uintptr) { ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, ws) }); err != nil {
		return err
	}
	return ioctlErr
}

func spawnShell(cfg TerminalConfig, cols, rows int) (*ptyShell, error) {
	master, tty, err := openPty()
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}
	defer tty.Close() // the shell has its own copies
	if err := setWinsize(master, cols, rows); err != nil {
		master.Close()
		return nil, fmt.Errorf("set window size: %w", err)
	}
	home := cfg.home
	if home == "" {
		home = "/"
	}
	dir := home
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = "/"
	}
	cmd := &exec.Cmd{
		Path: cfg.Shell,
		Args: []string{"-" + filepath.Base(cfg.Shell)}, // a leading dash makes it a login shell
		// Nothing of the Edge's own environment: it may point at credentials or carry tokens.
		Env: []string{"HOME=" + home, "USER=" + cfg.User, "LOGNAME=" + cfg.User, "SHELL=" + cfg.Shell,
			shellPath, "TERM=xterm-256color", "LANG=C.UTF-8"},
		Dir:    dir,
		Stdin:  tty,
		Stdout: tty,
		Stderr: tty,
		// Go opens every descriptor close-on-exec and no ExtraFiles are passed, so the shell gets
		// the pty and nothing else of the Edge's (its tunnel, its credential file).
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	}
	if uint32(os.Geteuid()) != cfg.uid {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: cfg.uid, Gid: cfg.gid, Groups: cfg.groups}
	}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	p := &ptyShell{cmd: cmd, master: master, exited: make(chan struct{})}
	go p.watch()
	return p, nil
}

// ptyShell is a shell started by spawnShell.
type ptyShell struct {
	cmd    *exec.Cmd
	master *os.File
	exited chan struct{}
	once   sync.Once
	code   int
}

// watch waits for the shell to exit without reaping it: while it is a zombie its pid, which is
// also its session id, cannot be reused, so the session sweep in Terminate cannot hit a stranger.
func (p *ptyShell) watch() {
	defer close(p.exited)
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, p.cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return
		}
	}
}

func (p *ptyShell) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *ptyShell) Write(b []byte) (int, error) { return p.master.Write(b) }
func (p *ptyShell) Resize(cols, rows int) error { return setWinsize(p.master, cols, rows) }
func (p *ptyShell) Exited() <-chan struct{}     { return p.exited }

// Terminate ends the shell and everything it started. Closing the master hangs the terminal up;
// SIGHUP to the shell's process group then asks it to go. After the grace period every process
// still in the shell's session is killed: job control puts background jobs in process groups of
// their own, so the session is what holds them all.
//
// Known limit: a process that called setsid itself (a daemon, nohup with setsid, a user's own
// double fork) has left the session and survives. The unit's sandbox still applies to it, and
// systemd kills it when the Edge's unit stops.
func (p *ptyShell) Terminate() int {
	p.once.Do(func() {
		_ = p.master.Close()
		pid := p.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGHUP)
		select {
		case <-p.exited:
		case <-time.After(hangupGrace):
		}
		killSession(pid)
		p.code = -1
		select {
		case <-p.exited:
			_ = p.cmd.Wait()
			if p.cmd.ProcessState != nil {
				p.code = p.cmd.ProcessState.ExitCode()
			}
		case <-time.After(reapWait):
			go func() { _ = p.cmd.Wait() }()
		}
	})
	return p.code
}

// killSession sends SIGKILL to every live process whose session id is sid, again until none is
// left (a process may fork while the sweep runs), for a bounded number of rounds.
func killSession(sid int) {
	for range 10 {
		if killSessionOnce(sid) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func killSessionOnce(sid int) (found int) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // gone already
		}
		session, state, ok := parseProcStat(string(data))
		if !ok || session != sid || state == 'Z' || state == 'X' {
			continue
		}
		found++
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return found
}

// parseProcStat reads the state and session id from /proc/<pid>/stat. The command name in
// parentheses may contain anything, so the fields are counted from the last ')'.
func parseProcStat(stat string) (session int, state byte, ok bool) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(stat[i+1:])
	// state ppid pgrp session ...
	if len(f) < 4 || len(f[0]) != 1 {
		return 0, 0, false
	}
	session, err := strconv.Atoi(f[3])
	if err != nil {
		return 0, 0, false
	}
	return session, f[0][0], true
}

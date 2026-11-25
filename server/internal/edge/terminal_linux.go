//go:build linux

package edge

import (
	"bufio"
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

	"golang.org/x/sys/unix"
)

const (
	// hangupGrace is how long a hung-up shell gets to exit before what is left of its session is
	// asked to terminate; termGrace is how long that gets before everything still there is killed.
	hangupGrace = 2 * time.Second
	termGrace   = time.Second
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
	// and signal the Edge.
	if euid != 0 && uint32(euid) == cfg.uid {
		return TerminalConfig{}, fmt.Errorf("终端用户 %s 就是 Edge 自己的运行用户：终端里能读到设备凭据，请指定另一个系统用户", user)
	}
	if euid != 0 {
		runtime.LockOSThread()
		caps, err := threadCaps()
		runtime.UnlockOSThread()
		if err != nil {
			return TerminalConfig{}, fmt.Errorf("读取 Edge 的能力失败：%w", err)
		}
		if missing := missingCaps(caps.Effective); len(missing) > 0 {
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

// SetNoNewPrivs sets no_new_privs on every thread of the Edge, so nothing it starts can gain
// privileges through a setuid or file-capability program (sudo, su, ping), whatever its unit
// says. main calls it once at startup after ClearInheritableCaps; it cannot be undone.
func SetNoNewPrivs() error {
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0); errno != 0 {
		return fmt.Errorf("set no_new_privs: %w", errno)
	}
	return nil
}

// inheritableCapsClear reports whether the calling thread has empty ambient and inheritable sets.
func inheritableCapsClear() (bool, error) {
	caps, err := threadCaps()
	if err != nil {
		return false, err
	}
	return caps.Inheritable == 0 && caps.Ambient == 0, nil
}

// startShell starts cfg's login shell on a new pty, after checking the thread's capabilities and
// no_new_privs.
func startShell(cfg TerminalConfig, cols, rows int) (shellProcess, error) {
	p, _, err := startShellCapture(cfg, cols, rows, "")
	return p, err
}

func startShellCapture(cfg TerminalConfig, cols, rows int, nonce string) (shellProcess, string, error) {
	// The check, the pty and the fork happen on the same thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	clear, err := inheritableCapsClear()
	if err != nil {
		return nil, "", fmt.Errorf("read capabilities: %w", err)
	}
	if !clear {
		return nil, "", errors.New("the Edge still holds ambient or inheritable capabilities; ClearInheritableCaps has not run")
	}
	if nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0); err != nil || nnp != 1 {
		return nil, "", errors.New("the Edge has not set no_new_privs; SetNoNewPrivs has not run")
	}
	return spawnShell(cfg, cols, rows, nonce)
}

// probePty opens and closes a pty pair with the same owner as spawnShell on its own OS thread.
// The goroutine never unlocks it: exiting destroys the thread even if openPty fails to restore
// its fsuid, keeping the caller's file system identity unchanged.
func probePty(cfg TerminalConfig) error {
	owner := -1
	if uint32(os.Geteuid()) != cfg.uid && cfg.uid != 0 {
		owner = int(cfg.uid)
	}
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		master, tty, err := openPty(owner)
		if err == nil {
			master.Close()
			tty.Close()
		}
		result <- err
	}()
	return <-result
}

// openPty opens a new pty pair the way every Linux since 2.6 allows: /dev/ptmx gives the master,
// TIOCGPTN names its slave in /dev/pts and TIOCSPTLCK unlocks it. The master is non-blocking and
// handed to Go's poller, so closing it interrupts a Read or Write in progress; both ends are
// close-on-exec (the shell gets the slave as its standard descriptors only).
//
// owner, when not -1, is the account the slave should belong to, as grantpt would make it: devpts
// gives a new slave the file system uid of the thread that opened /dev/ptmx, so the calling thread
// takes that uid for the two opens (CAP_SETUID allows it) and returns to its own before anything
// else runs on it. The caller has locked the goroutine to its thread.
// owner must not be 0: an fsuid round trip between 0 and nonzero clears the thread's file system
// capabilities.
func openPty(owner int) (master, tty *os.File, err error) {
	if owner >= 0 {
		prev, serr := unix.SetfsuidRetUid(owner)
		if serr != nil {
			return nil, nil, fmt.Errorf("setfsuid: %w", serr)
		}
		defer func() {
			_, _ = unix.SetfsuidRetUid(prev)
			// setfsuid(-1) changes nothing and returns the current value.
			if cur, _ := unix.SetfsuidRetUid(-1); cur != prev {
				// Never hand on a thread with a stranger's file system uid.
				if master != nil {
					master.Close()
					tty.Close()
				}
				master, tty, err = nil, nil, errors.New("setfsuid: could not return to the Edge's own uid")
				runtime.LockOSThread() // never unlocked: the thread ends with its goroutine
			}
		}()
		if cur, _ := unix.SetfsuidRetUid(-1); cur != owner {
			return nil, nil, fmt.Errorf("setfsuid %d: not permitted", owner)
		}
	}
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	n, err := unix.IoctlGetUint32(mfd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0)
	}
	if err != nil {
		unix.Close(mfd)
		return nil, nil, fmt.Errorf("pty ioctl: %w", err)
	}
	name := "/dev/pts/" + strconv.FormatUint(uint64(n), 10)
	sfd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(mfd)
		return nil, nil, fmt.Errorf("open %s: %w", name, err)
	}
	return os.NewFile(uintptr(mfd), "/dev/ptmx"), os.NewFile(uintptr(sfd), name), nil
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

// shellLang picks LANG for a shell from the machine's own locale settings under root ("" in
// production): the system LANG when it is a UTF-8 one, else C.UTF-8 when the C library has it, else
// nothing, and the shell's profile decides. Older C libraries have no C.UTF-8 (glibc before 2.35
// unless the distribution adds it), and a LANG naming a locale that does not exist breaks every
// program's character handling.
func shellLang(root string) string {
	for _, name := range []string{"/etc/locale.conf", "/etc/default/locale", "/etc/sysconfig/i18n"} {
		if lang := langOf(root + name); isUTF8Locale(lang) {
			return lang
		}
	}
	for _, name := range []string{"C.utf8", "C.UTF-8"} {
		if info, err := os.Stat(root + "/usr/lib/locale/" + name); err == nil && info.IsDir() {
			return "C.UTF-8"
		}
	}
	return ""
}

// langOf reads the LANG assignment of a shell-style locale file, or "" without one.
func langOf(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "LANG=")
		if !ok {
			continue
		}
		v = strings.Trim(v, "\"'")
		for _, r := range v {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._@-", r)) {
				return ""
			}
		}
		return v
	}
	return ""
}

func isUTF8Locale(lang string) bool {
	l := strings.ToLower(lang)
	return strings.HasSuffix(l, ".utf-8") || strings.HasSuffix(l, ".utf8") ||
		strings.Contains(l, ".utf-8@") || strings.Contains(l, ".utf8@")
}

func spawnShell(cfg TerminalConfig, cols, rows int, nonce string) (shellProcess, string, error) {
	owner := -1
	switchUser := uint32(os.Geteuid()) != cfg.uid
	if switchUser && cfg.uid != 0 {
		owner = int(cfg.uid)
	}
	master, tty, err := openPty(owner)
	if err != nil {
		return nil, "", fmt.Errorf("open pty: %w", err)
	}
	defer tty.Close() // the shell has its own copies
	if err := setWinsize(master, cols, rows); err != nil {
		master.Close()
		return nil, "", fmt.Errorf("set window size: %w", err)
	}
	cmd := loginShellCmd(cfg.User, cfg.home, cfg.Shell, tty)
	var capture string
	if nonce != "" {
		if hook := useShellHook(cmd, nonce); hook != nil {
			defer hook.Close()
			capture = "bash"
		}
	}
	// If the Edge dies, closing the pty master hangs the shell up; Pdeathsig covers a shell that
	// is not reading its terminal then.
	cmd.SysProcAttr.Pdeathsig = syscall.SIGHUP
	if switchUser {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: cfg.uid, Gid: cfg.gid, Groups: cfg.groups}
	}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, "", err
	}
	p := &ptyShell{cmd: cmd, master: master, exited: make(chan struct{})}
	go p.watch()
	return p, capture, nil
}

func loginShellCmd(user, home, shell string, tty *os.File) *exec.Cmd {
	if home == "" {
		home = "/"
	}
	dir := home
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		dir = "/"
	}
	// Nothing of the Edge's own environment: it may point at credentials or carry tokens.
	env := []string{"HOME=" + home, "USER=" + user, "LOGNAME=" + user, "SHELL=" + shell,
		shellPath, "TERM=xterm-256color"}
	if lang := shellLang(""); lang != "" {
		env = append(env, "LANG="+lang)
	}
	return &exec.Cmd{
		Path:   shell,
		Args:   []string{"-" + filepath.Base(shell)}, // a leading dash makes it a login shell
		Env:    env,
		Dir:    dir,
		Stdin:  tty,
		Stdout: tty,
		Stderr: tty,
		// Go opens every descriptor close-on-exec and no ExtraFiles are passed, so the shell gets
		// pty and nothing else.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	}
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

// Terminate ends the shell and everything it started, in three steps. Closing the master hangs the
// terminal up and SIGHUP to the shell's process group asks it to go; after hangupGrace whatever is
// left in the shell's session gets SIGTERM, and after termGrace SIGKILL. Job control puts
// background jobs in process groups of their own, so the session is what holds them all.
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
		terminateSession(pid, termGrace)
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

// terminateSession sends SIGTERM to every live process of session sid and waits up to grace for them
// to be gone.
func terminateSession(sid int, grace time.Duration) {
	if signalSession(sid, syscall.SIGTERM) == 0 {
		return
	}
	for deadline := time.Now().Add(grace); time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		if signalSession(sid, 0) == 0 {
			return
		}
	}
}

// killSession sends SIGKILL to every live process whose session id is sid, again until none is
// left (a process may fork while the sweep runs), for a bounded number of rounds.
func killSession(sid int) {
	for range 10 {
		if signalSession(sid, syscall.SIGKILL) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// signalSession sends sig (0: none, only count) to every live process of session sid and returns
// how many there were.
func signalSession(sid int, sig syscall.Signal) (found int) {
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
		_ = syscall.Kill(pid, sig)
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

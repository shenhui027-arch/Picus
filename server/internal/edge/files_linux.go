//go:build linux

package edge

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const filesSupported = true

// helperTermGrace is how long a helper asked to stop gets before it is killed.
const helperTermGrace = 500 * time.Millisecond

// startFileHelper starts the Edge's own binary as a file helper of cfg's terminal user.
func startFileHelper(cfg TerminalConfig) (*helperProcess, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the Edge's binary: %w", err)
	}
	return spawnFileHelper(exe, cfg)
}

// spawnFileHelper starts exe as a file helper the way startShell starts a shell: as the terminal
// user with that user's groups, in a session of its own, with an empty environment, "/" as its
// directory and nothing of the Edge's but two pipes (stderr goes to /dev/null). It refuses while
// the Edge still holds capabilities the helper would inherit.
func spawnFileHelper(exe string, cfg TerminalConfig) (*helperProcess, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	clear, err := inheritableCapsClear()
	if err != nil {
		return nil, fmt.Errorf("read capabilities: %w", err)
	}
	if !clear {
		return nil, errors.New("the Edge still holds ambient or inheritable capabilities; ClearInheritableCaps has not run")
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	cmd := &exec.Cmd{
		Path:   exe,
		Args:   []string{"picus-edge", FileHelperCommand},
		Env:    []string{},
		Dir:    "/",
		Stdin:  inR,
		Stdout: outW,
		// Should the Edge die, the helper gets SIGTERM and removes its temporary file.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGTERM},
	}
	if uint32(os.Geteuid()) != cfg.uid {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: cfg.uid, Gid: cfg.gid, Groups: cfg.groups}
	}
	err = cmd.Start()
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, err
	}
	exited := make(chan struct{})
	pid := cmd.Process.Pid
	// Wait without reaping: while the helper is a zombie its pid cannot go to a stranger, so kill
	// below never signals someone else's process.
	go func() {
		defer close(exited)
		for {
			var info unix.Siginfo
			if err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil); !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()
	var once sync.Once
	kill := func() {
		once.Do(func() {
			_ = inW.Close()
			select {
			case <-exited:
			default:
				// SIGTERM first: an upload's helper removes its temporary file on it.
				_ = syscall.Kill(pid, syscall.SIGTERM)
				select {
				case <-exited:
				case <-time.After(helperTermGrace):
				}
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			select {
			case <-exited:
				_ = cmd.Wait()
			case <-time.After(reapWait):
				go func() { _ = cmd.Wait() }()
			}
			_ = outR.Close()
		})
	}
	return &helperProcess{stdin: inW, stdout: outR, exited: exited, kill: kill}, nil
}

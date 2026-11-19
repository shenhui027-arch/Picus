//go:build linux

package edge

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ToolExecCommand is the hidden "picus-edge tool-exec" command.
const ToolExecCommand = "tool-exec"

const (
	toolCPUEnv   = "PICUS_TOOL_CPU_SECONDS"
	toolNProcEnv = "PICUS_TOOL_NPROC"
)

func skillNobody() (uid, gid int) {
	if u, err := user.Lookup("nobody"); err == nil {
		uid, uidErr := strconv.ParseUint(u.Uid, 10, 32)
		gid, gidErr := strconv.ParseUint(u.Gid, 10, 32)
		if uidErr == nil && gidErr == nil && uid > 0 && gid > 0 && uid < 0xffffffff && gid < 0xffffffff {
			return int(uid), int(gid)
		}
	}
	return 65534, 65534
}

// RunToolExec drops what the Edge holds and replaces itself with argv. It never returns on
// success. argv contains the absolute executable path followed by the client's argv.
func RunToolExec(argv []string) int {
	fail := func(reason string) int {
		fmt.Fprintln(os.Stderr, "tool-exec: "+reason)
		return exitCannotRun
	}
	if len(argv) < 2 || !filepath.IsAbs(argv[0]) {
		return fail("an absolute program path and an invocation name are required")
	}
	cpu, err := strconv.ParseUint(os.Getenv(toolCPUEnv), 10, 64)
	if err != nil || cpu == 0 {
		cpu = 60
	}
	nproc, err := strconv.ParseUint(os.Getenv(toolNProcEnv), 10, 64)
	if err != nil || nproc == 0 {
		nproc = 64
	}

	// The capability and prctl changes must apply on the thread that calls exec.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if os.Geteuid() == 0 {
		uid, gid := skillNobody()
		if err := syscall.Setgroups(nil); err != nil {
			return fail("cannot clear supplementary groups")
		}
		if err := syscall.Setresgid(gid, gid, gid); err != nil {
			return fail("cannot drop group identity")
		}
		if err := syscall.Setresuid(uid, uid, uid); err != nil {
			return fail("cannot drop user identity")
		}
	}

	limits := []struct {
		resource int
		max      uint64
		reason   string
	}{
		{unix.RLIMIT_CORE, 0, "cannot limit core dumps"},
		{unix.RLIMIT_FSIZE, 8 << 20, "cannot limit file size"},
		{unix.RLIMIT_NOFILE, 256, "cannot limit open files"},
		{unix.RLIMIT_CPU, cpu, "cannot limit CPU time"},
		{unix.RLIMIT_NPROC, nproc, "cannot limit processes"},
	}
	for _, limit := range limits {
		var current unix.Rlimit
		if err := unix.Getrlimit(limit.resource, &current); err != nil {
			return fail(limit.reason)
		}
		current.Cur, current.Max = min(current.Cur, limit.max), min(current.Max, limit.max)
		if err := unix.Setrlimit(limit.resource, &current); err != nil {
			return fail(limit.reason)
		}
	}

	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) {
		return fail("cannot clear ambient capabilities")
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err := unix.Capset(&header, &caps[0]); err != nil {
		return fail("cannot clear capabilities")
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) {
		return fail("cannot disable privilege escalation")
	}

	env := os.Environ()
	kept := env[:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, toolCPUEnv+"=") && !strings.HasPrefix(entry, toolNProcEnv+"=") {
			kept = append(kept, entry)
		}
	}
	if err := syscall.Exec(argv[0], argv[1:], kept); err != nil {
		return fail("cannot execute program")
	}
	return exitCannotRun
}

func skillChildIDs() (int, int) {
	return skillNobody()
}

func skillCanIsolateTool() bool {
	uid, _ := skillChildIDs()
	if uid == os.Geteuid() {
		return false
	}
	// A root UID alone does not recover capabilities dropped by a container runtime.
	const needed = 1<<unix.CAP_SETUID | 1<<unix.CAP_SETGID | 1<<unix.CAP_KILL
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	return unix.Capget(&header, &caps[0]) == nil && caps[0].Effective&needed == needed
}

func skillOwnContainer(id string) bool {
	if cgroup, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		if self := containerOfCgroup(cgroup); self != "" {
			return self == id
		}
	}
	hostname, _ := os.Hostname()
	return len(hostname) >= 12 && strings.HasPrefix(id, hostname)
}

func setSkillHostUser(cmd *exec.Cmd, uid, gid int) {
	// Root drops identity in the helper. A service with set-ID capabilities can
	// delegate the identity change to fork/exec without passing its capabilities on.
	if os.Geteuid() != 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	}
}

func skillFileUID(info os.FileInfo) int {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return int(stat.Uid)
	}
	return -1
}

func openSkillFile(file string) (*os.File, error) {
	fd, err := unix.Open(file, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), file), nil
}

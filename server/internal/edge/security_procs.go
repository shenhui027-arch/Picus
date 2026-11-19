package edge

import (
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"picus/internal/edgeproto"
)

// secProc is one process as the scan saw it. Fields it could not read are zero ("" or -1 for uid).
type secProc struct {
	PID, PPID int
	UID       int    // real uid from status; -1 unknown
	Comm      string // /proc/<pid>/comm
	Exe       string // readlink of exe as the kernel prints it; "" when unreadable
	ExeDenied bool   // permission denied reading exe
	Cmdline   string // NULs as spaces, control characters removed, at most 300 bytes
	FD0, FD1  string // readlink of fd/0 and fd/1
	CPUTicks  uint64 // utime + stime from stat
	StartTick uint64 // starttime from stat
	RSSKiB    int64  // VmRSS from status; 0 unknown
}

// secClockTicks is the kernel's USER_HZ; 100 on every Linux the Edge supports.
const secClockTicks = 100

type secProcCoverage struct {
	Truncated  bool // more processes than the snapshot holds
	Unreadable int  // processes that exist but could not be read
}

type secProcSnapshot struct {
	procs    []secProc
	coverage secProcCoverage
	err      error
}

// secProcesses is every process of the host's pid namespace, by pid, at most 8192, without the Edge
// itself; read once per scan. err is set when /proc cannot be listed.
func secProcesses(e *secEnv) ([]secProc, error) {
	snapshot := secProcessSnapshot(e)
	return snapshot.procs, snapshot.err
}

func secProcessCoverage(e *secEnv) secProcCoverage {
	return secProcessSnapshot(e).coverage
}

// secApplyProcCoverage turns an ok result of a process rule into degraded when the snapshot was
// partial, so a quiet answer is not taken for a complete one.
func secApplyProcCoverage(out *edgeproto.SecurityCheck, e *secEnv) {
	if out.State != edgeproto.SecurityOK {
		return
	}
	coverage := secProcessCoverage(e)
	switch {
	case coverage.Truncated:
		out.State, out.Detail = edgeproto.SecurityDegraded, "truncated: /proc"
		out.Truncated = true
	case coverage.Unreadable > 0:
		out.State, out.Detail = edgeproto.SecurityDegraded, "permission_denied: /proc"
	}
}

func secProcessSnapshot(e *secEnv) secProcSnapshot {
	return secCached(e, "procs", func() secProcSnapshot {
		const limit = 8192
		root := cmp.Or(e.proc, "/proc")
		dir, err := os.Open(root)
		if err != nil {
			return secProcSnapshot{err: err}
		}
		defer dir.Close()

		var snapshot secProcSnapshot
		self := os.Getpid()
		var pids []int
	list:
		for {
			// Look ahead by one PID to distinguish a full snapshot from a truncated one.
			entries, err := dir.ReadDir(min(128, limit-len(pids)+1))
			for _, entry := range entries {
				pid, err := strconv.Atoi(entry.Name())
				if !entry.IsDir() || err != nil || pid <= 0 || pid == self {
					continue
				}
				if len(pids) == limit {
					snapshot.coverage.Truncated = true
					break list
				}
				pids = append(pids, pid)
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return secProcSnapshot{err: err}
			}
		}
		slices.Sort(pids)

		snapshot.procs = make([]secProc, 0, len(pids))
		for _, pid := range pids {
			proc, unreadable := secReadProcess(filepath.Join(root, strconv.Itoa(pid)), pid)
			if unreadable {
				snapshot.coverage.Unreadable++
			}
			if proc.PID != 0 {
				snapshot.procs = append(snapshot.procs, proc)
			}
		}
		return snapshot
	})
}

func secProcReadFailed(err error) bool {
	return err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ESRCH)
}

// The boolean records a read failure that cannot be explained by a process exiting.
func secReadProcess(dir string, pid int) (secProc, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return secProc{}, secProcReadFailed(err)
	}
	proc := secProc{PID: pid, UID: -1}
	stat := string(data)
	if end := strings.LastIndexByte(stat, ')'); end >= 0 {
		fields := strings.Fields(stat[end+1:])
		if len(fields) > 19 {
			if ppid, err := strconv.Atoi(fields[1]); err == nil {
				proc.PPID = ppid
			}
			utime, uerr := strconv.ParseUint(fields[11], 10, 64)
			stime, serr := strconv.ParseUint(fields[12], 10, 64)
			if uerr == nil && serr == nil {
				proc.CPUTicks = utime + stime
			}
			if start, err := strconv.ParseUint(fields[19], 10, 64); err == nil {
				proc.StartTick = start
			}
		}
	}

	status, statusErr := os.ReadFile(filepath.Join(dir, "status"))
	for line := range strings.SplitSeq(string(status), "\n") {
		key, value, _ := strings.Cut(line, ":")
		if key != "Uid" && key != "VmRSS" {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		switch key {
		case "Uid":
			if uid, err := strconv.Atoi(fields[0]); err == nil {
				proc.UID = uid
			}
		case "VmRSS":
			if rss, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
				proc.RSSKiB = rss
			}
		}
	}

	comm, commErr := os.ReadFile(filepath.Join(dir, "comm"))
	proc.Comm = strings.TrimSuffix(string(comm), "\n")
	proc.Exe, err = os.Readlink(filepath.Join(dir, "exe"))
	proc.ExeDenied = errors.Is(err, os.ErrPermission)
	cmdline, _, cmdlineErr := secReadLines(filepath.Join(dir, "cmdline"), 300)
	proc.Cmdline = strings.Map(func(r rune) rune {
		if r == 0 {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSuffix(strings.ToValidUTF8(string(cmdline), ""), "\x00"))
	var fd0Err, fd1Err error
	proc.FD0, fd0Err = os.Readlink(filepath.Join(dir, "fd", "0"))
	proc.FD1, fd1Err = os.Readlink(filepath.Join(dir, "fd", "1"))
	return proc, secProcReadFailed(statusErr) || secProcReadFailed(commErr) || secProcReadFailed(cmdlineErr) ||
		secProcReadFailed(fd0Err) || secProcReadFailed(fd1Err)
}

// secUptime is the host's uptime in seconds (first field of /proc/uptime), 0 when unreadable.
func secUptime(e *secEnv) float64 {
	return secCached(e, "uptime", func() float64 {
		data, err := os.ReadFile(filepath.Join(cmp.Or(e.proc, "/proc"), "uptime"))
		if err != nil {
			return 0
		}
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if uptime, err := strconv.ParseFloat(fields[0], 64); err == nil {
				return uptime
			}
		}
		return 0
	})
}

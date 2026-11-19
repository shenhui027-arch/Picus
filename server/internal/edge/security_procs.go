package edge

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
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

// secProcesses is every process of the host's pid namespace, by pid, at most 8192, without the Edge
// itself; read once per scan. err is set when /proc cannot be listed.
func secProcesses(e *secEnv) ([]secProc, error) {
	type result struct {
		procs []secProc
		err   error
	}
	snapshot := secCached(e, "procs", func() result {
		const limit = 8192
		root := cmp.Or(e.proc, "/proc")
		entries, err := os.ReadDir(root)
		if err != nil {
			return result{err: err}
		}

		self := os.Getpid()
		pids := make([]int, 0, len(entries))
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if entry.IsDir() && err == nil && pid > 0 && pid != self {
				pids = append(pids, pid)
			}
		}
		slices.Sort(pids)

		procs := make([]secProc, 0, min(len(pids), limit))
		for _, pid := range pids {
			if len(procs) == limit {
				break
			}
			proc, ok := secReadProcess(filepath.Join(root, strconv.Itoa(pid)), pid)
			if ok {
				procs = append(procs, proc)
			}
		}
		return result{procs: procs}
	})
	return snapshot.procs, snapshot.err
}

func secReadProcess(dir string, pid int) (secProc, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return secProc{}, false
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

	status, _ := os.ReadFile(filepath.Join(dir, "status"))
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

	comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
	proc.Comm = strings.TrimSuffix(string(comm), "\n")
	proc.Exe, err = os.Readlink(filepath.Join(dir, "exe"))
	proc.ExeDenied = errors.Is(err, os.ErrPermission)
	cmdline, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	text := strings.Map(func(r rune) rune {
		if r == 0 {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSuffix(string(cmdline), "\x00"))
	proc.Cmdline = strings.ToValidUTF8(text[:min(len(text), 300)], "")
	proc.FD0, _ = os.Readlink(filepath.Join(dir, "fd", "0"))
	proc.FD1, _ = os.Readlink(filepath.Join(dir, "fd", "1"))
	return proc, true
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

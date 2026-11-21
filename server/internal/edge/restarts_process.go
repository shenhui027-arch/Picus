package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	"picus/internal/edgeproto"
)

// The bare-process watcher: a listening process that no service manager or container runtime owns
// (started from a shell, nohup, a script's loop) has nobody to report its restarts. Every
// processEvery the watcher lists the TCP listeners with their processes and keys each process by
// a signature: its executable, its command line and its sorted listening addresses. A restart is
// recorded only when none of the signature's previous instances remains and new processes are
// present. An instance is identified by boot_id, PID and starttime ticks. Wall time dates the
// records: trigger unknown, reason unknown, DownAt an upper bound (the earlier of the first look
// that missed the old process and the new process's start), UpAt the new process's start, and
// PrecisionDownBound. A signature still missing at a complete look after processForget is forgotten
// and reported removed (stopped, not restarted). Only a digest leaves the machine, never the
// command line.
//
// Processes in a systemd service's or a container's cgroup are left out: their restarts are the
// other watchers'.

const (
	processEvery  = 15 * time.Second
	processForget = time.Hour
)

// processSeen is one listening process at one look.
type processSeen struct {
	Signature string // "proc:" + 16 hex characters of a SHA-256 of executable, command line, addresses
	Name      string // the process name (javaProgram for a JVM), as the topology collector names it
	PID       int32
	Instance  string    // boot_id:pid:starttime ticks
	Started   time.Time // the process's wall-clock start time
	Ports     []uint16
}

// processTrack is the last known state of one signature.
type processTrack struct {
	members  map[int32]string // every PID and instance present in the last look
	missedAt time.Time        // first look without it; zero while it is there
}

// readBootID returns the boot ID when procfs exposes it.
func readBootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// procStartTicks reads field 22 of /proc/<pid>/stat. The command name can contain ')'.
func procStartTicks(stat []byte) (uint64, bool) {
	raw := string(stat)
	end := strings.LastIndexByte(raw, ')')
	if end < 0 {
		return 0, false
	}
	fields := strings.Fields(raw[end+1:])
	if len(fields) <= 19 {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

// processMachine compares looks. Pure: the time of each look is given.
type processMachine struct {
	known map[string]*processTrack
}

func newProcessMachine() *processMachine { return &processMachine{known: map[string]*processTrack{}} }

// look applies one look taken at `at` and returns the restart records it reveals and the signatures
// still absent after processForget. Only complete looks forget signatures, after applying seen.
func (m *processMachine) look(at time.Time, seen []processSeen, complete bool) ([]edgeproto.RestartRecord, []string) {
	out := []edgeproto.RestartRecord{}
	var removed []string
	// Workers sharing a listening socket have one signature. Replacing its representative while
	// another previously seen worker remains does not mean the whole process group restarted.
	groups := map[string][]processSeen{}
	for _, p := range seen {
		groups[p.Signature] = append(groups[p.Signature], p)
	}
	for signature, workers := range groups {
		p := workers[0]
		members := make(map[int32]string, len(workers))
		old, remains := m.known[signature], false
		for _, worker := range workers {
			members[worker.PID] = worker.Instance
			if worker.Started.Before(p.Started) || worker.Started.Equal(p.Started) && worker.PID < p.PID {
				p = worker
			}
			if old != nil {
				if instance, ok := old.members[worker.PID]; ok && instance == worker.Instance {
					remains = true
				}
			}
		}
		if old != nil && !remains {
			down := old.missedAt
			if down.IsZero() || p.Started.Before(down) {
				down = p.Started
			}
			up := p.Started
			out = append(out, edgeproto.RestartRecord{Form: edgeproto.FormProcess, Object: p.Signature,
				Name: p.Name, Ports: p.Ports, DownAt: &down, UpAt: &up, Reason: edgeproto.ReasonUnknown,
				Trigger: edgeproto.TriggerUnknown, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionDownBound})
		}
		m.known[signature] = &processTrack{members: members}
	}
	for key, t := range m.known {
		if len(groups[key]) != 0 {
			continue
		}
		if t.missedAt.IsZero() {
			t.missedAt = at
		}
		if complete && at.Sub(t.missedAt) > processForget {
			delete(m.known, key)
			removed = append(removed, key)
		}
	}
	return out, removed
}

// bareCgroup reports whether the content of /proc/<pid>/cgroup belongs to no systemd service and
// no container: no path segment ending in ".service" and none naming docker, containerd, crio,
// libpod, kubepods or lxc. A login session's scope (".../user-1000.slice/session-3.scope") and the
// root cgroup are bare; anything under a user manager (".../user@1000.service/...") is not.
func bareCgroup(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		for _, segment := range strings.Split(parts[2], "/") {
			if strings.HasSuffix(segment, ".service") {
				return false
			}
			for _, owner := range []string{"docker", "containerd", "crio", "libpod", "kubepods", "lxc"} {
				if segment == owner || strings.HasPrefix(segment, owner+"-") || strings.HasPrefix(segment, owner+".") {
					return false
				}
			}
		}
	}
	return true
}

// listBareProcesses lists the TCP listeners (gopsutil, as the topology collector does), groups their
// listening addresses by PID, keeps the processes whose cgroup is bare, and builds their signatures
// (executable from /proc/<pid>/exe, command line, addresses). Unreadable processes are left out;
// errors other than ENOENT and ESRCH return a partial look and their count. A failed listener list
// or a timed-out look returns nil and an error.
func listBareProcesses(ctx context.Context) ([]processSeen, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := []processSeen{}
	connections, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return nil, err
	}
	listeners := map[int32]map[string]uint16{}
	for _, c := range connections {
		if c.Status == "LISTEN" && c.Pid > 0 && c.Laddr.Port > 0 && c.Laddr.Port <= 65535 {
			if listeners[c.Pid] == nil {
				listeners[c.Pid] = map[string]uint16{}
			}
			address := net.JoinHostPort(c.Laddr.IP, strconv.FormatUint(uint64(c.Laddr.Port), 10))
			listeners[c.Pid][address] = uint16(c.Laddr.Port)
		}
	}
	names := newProcessNames(ctx)
	boot := readBootID()
	unreadable := 0
	for pid, set := range listeners {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pidText := strconv.FormatInt(int64(pid), 10)
		base := "/proc/" + pidText
		cg, err := os.ReadFile(base + "/cgroup")
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ESRCH) {
				unreadable++
			}
			continue
		}
		if !bareCgroup(string(cg)) {
			continue
		}
		stat, err := os.ReadFile(base + "/stat")
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ESRCH) {
				unreadable++
			}
			continue
		}
		ticks, ok := procStartTicks(stat)
		if !ok {
			unreadable++
			continue
		}
		exe, err := os.Readlink(base + "/exe")
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ESRCH) {
				unreadable++
			}
			continue
		}
		p, err := process.NewProcessWithContext(ctx, pid)
		if err != nil {
			continue
		}
		args, err := p.CmdlineSliceWithContext(ctx)
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ESRCH) {
				unreadable++
			}
			continue
		}
		started, err := p.CreateTimeWithContext(ctx)
		if err != nil {
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ESRCH) {
				unreadable++
			}
			continue
		}
		name := names.name(pid)
		if name == "" {
			continue
		}
		addresses := make([]string, 0, len(set))
		ports := map[uint16]bool{}
		for address, port := range set {
			addresses = append(addresses, address)
			ports[port] = true
		}
		sort.Strings(addresses)
		list := make([]uint16, 0, len(ports))
		for port := range ports {
			list = append(list, port)
		}
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		h := sha256.New()
		fmt.Fprintf(h, "%s\x00%s\x00%v", exe, strings.Join(args, "\x00"), addresses)
		out = append(out, processSeen{Signature: "proc:" + hex.EncodeToString(h.Sum(nil)[:8]), Name: name,
			PID: pid, Instance: boot + ":" + pidText + ":" + strconv.FormatUint(ticks, 10),
			Started: time.UnixMilli(started).UTC(), Ports: list})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Signature < out[j].Signature })
	if unreadable > 0 {
		return out, fmt.Errorf("%d 个监听进程读不到", unreadable)
	}
	return out, nil
}

// watchProcesses looks every processEvery until ctx ends; observable on Linux, unsupported_os
// elsewhere. A partial look still updates the machine but marks the observer read_failed and never
// forgets signatures. Only a failed listener list or a timed-out look leaves the machine's previous
// look intact. Forgotten signatures are reported removed only after a complete look.
func watchProcesses(ctx context.Context, l *restartLog) {
	o := edgeproto.RestartObserver{Form: edgeproto.FormProcess, Observable: runtime.GOOS == "linux"}
	if !o.Observable {
		o.Reason = edgeproto.ObserverUnsupportedOS
	}
	l.observe(o)
	if !o.Observable {
		return
	}
	m := newProcessMachine()
	tick := time.NewTicker(processEvery)
	defer tick.Stop()
	for {
		started := time.Now().UTC()
		seen, err := listBareProcesses(ctx)
		running := make(map[string]edgeproto.RestartRunning, len(seen))
		if err != nil {
			o.Observable, o.Reason, o.Detail = false, edgeproto.ObserverReadFailed, err.Error()
		} else {
			o.Observable, o.Reason, o.Detail = true, "", ""
		}
		if err == nil {
			for _, p := range seen {
				if since := running[p.Signature].Since; !p.Started.IsZero() && (since.IsZero() || p.Started.Before(since)) {
					running[p.Signature] = edgeproto.RestartRunning{At: started, Since: p.Started}
				}
			}
		}
		l.mu.Lock()
		// Revoke disappeared signatures before any removal or restart records are buffered.
		for signature := range l.Running[edgeproto.FormProcess] {
			if _, present := running[signature]; !present {
				delete(l.Running[edgeproto.FormProcess], signature)
			}
		}
		l.mu.Unlock()
		if seen != nil {
			at := time.Now().UTC()
			records, removed := m.look(at, seen, err == nil)
			for _, r := range records {
				l.add(r)
			}
			if err == nil {
				for _, signature := range removed {
					l.removed(edgeproto.FormProcess, signature, at)
				}
			}
		}
		l.mu.Lock()
		l.Running[edgeproto.FormProcess] = running
		l.mu.Unlock()
		l.observe(o)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	"picus/internal/edgeproto"
)

// The bare-process watcher: a listening process that no service manager or container runtime owns
// (started from a shell, nohup, a script's loop) has nobody to report its restarts. Every
// processEvery the watcher lists the TCP listeners with their processes and keys each process by
// a signature: its executable, its command line and its sorted listening ports. When a signature it
// knew is listed again under a new PID or a new start time, the process restarted: one record
// with trigger unknown, reason unknown, DownAt the first look that missed the old process (or the
// new process's start, whichever is earlier: an upper bound), UpAt the new process's start,
// PrecisionDownBound. A signature missing for longer than processForget is forgotten (stopped,
// not restarted). Only a digest of the signature leaves the machine, never the command line.
//
// Processes in a systemd service's or a container's cgroup are left out: their restarts are the
// other watchers'.

const (
	processEvery  = 15 * time.Second
	processForget = time.Hour
)

// processSeen is one listening process at one look.
type processSeen struct {
	Signature string // "proc:" + 16 hex characters of a SHA-256 of executable, command line, ports
	Name      string // the process name (javaProgram for a JVM), as the topology collector names it
	PID       int32
	Started   time.Time // the process's start time
	Ports     []uint16
}

// processTrack is the last known state of one signature.
type processTrack struct {
	pid      int32
	started  time.Time
	missedAt time.Time // first look without it; zero while it is there
	seenAt   time.Time
}

// processMachine compares looks. Pure: the time of each look is given.
type processMachine struct {
	known map[string]*processTrack
}

func newProcessMachine() *processMachine { return &processMachine{known: map[string]*processTrack{}} }

// look applies one look taken at `at` and returns the restart records it reveals.
func (m *processMachine) look(at time.Time, seen []processSeen) []edgeproto.RestartRecord {
	out := []edgeproto.RestartRecord{}
	present := make(map[string]bool, len(seen))
	for key, t := range m.known {
		if !t.missedAt.IsZero() && at.Sub(t.missedAt) > processForget {
			delete(m.known, key)
		}
	}
	// Workers that share the listening socket of their parent carry its signature: the process is
	// the one that started first.
	first := map[string]processSeen{}
	for _, p := range seen {
		if q, ok := first[p.Signature]; !ok || p.Started.Before(q.Started) || p.Started.Equal(q.Started) && p.PID < q.PID {
			first[p.Signature] = p
		}
	}
	for _, p := range first {
		present[p.Signature] = true
		if old := m.known[p.Signature]; old != nil && (old.pid != p.PID || !old.started.Equal(p.Started)) {
			down := old.missedAt
			if down.IsZero() || p.Started.Before(down) {
				down = p.Started
			}
			up := p.Started
			out = append(out, edgeproto.RestartRecord{Form: edgeproto.FormProcess, Object: p.Signature,
				Name: p.Name, Ports: p.Ports, DownAt: &down, UpAt: &up, Reason: edgeproto.ReasonUnknown,
				Trigger: edgeproto.TriggerUnknown, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionDownBound})
		}
		m.known[p.Signature] = &processTrack{pid: p.PID, started: p.Started, seenAt: at}
	}
	for key, t := range m.known {
		if !present[key] && t.missedAt.IsZero() {
			t.missedAt = at
		}
	}
	return out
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
// ports by PID, keeps the processes whose cgroup is bare, and builds their signatures (executable
// from /proc/<pid>/exe, command line, start time). A process it cannot read is left out.
func listBareProcesses(ctx context.Context) []processSeen {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := []processSeen{}
	connections, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return out
	}
	ports := map[int32]map[uint16]bool{}
	for _, c := range connections {
		if c.Status == "LISTEN" && c.Pid > 0 && c.Laddr.Port > 0 && c.Laddr.Port <= 65535 {
			if ports[c.Pid] == nil {
				ports[c.Pid] = map[uint16]bool{}
			}
			ports[c.Pid][uint16(c.Laddr.Port)] = true
		}
	}
	names := newProcessNames(ctx)
	for pid, set := range ports {
		if ctx.Err() != nil {
			break
		}
		base := "/proc/" + strconv.FormatInt(int64(pid), 10)
		cg, err := os.ReadFile(base + "/cgroup")
		if err != nil || !bareCgroup(string(cg)) {
			continue
		}
		exe, err := os.Readlink(base + "/exe")
		if err != nil {
			continue
		}
		p, err := process.NewProcessWithContext(ctx, pid)
		if err != nil {
			continue
		}
		args, err := p.CmdlineSliceWithContext(ctx)
		if err != nil {
			continue
		}
		started, err := p.CreateTimeWithContext(ctx)
		if err != nil {
			continue
		}
		name := names.name(pid)
		if name == "" {
			continue
		}
		list := make([]uint16, 0, len(set))
		for port := range set {
			list = append(list, port)
		}
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		h := sha256.New()
		fmt.Fprintf(h, "%s\x00%s\x00%v", exe, strings.Join(args, "\x00"), list)
		out = append(out, processSeen{Signature: "proc:" + hex.EncodeToString(h.Sum(nil)[:8]), Name: name,
			PID: pid, Started: time.UnixMilli(started).UTC(), Ports: list})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Signature < out[j].Signature })
	return out
}

// watchProcesses looks every processEvery until ctx ends; observable on Linux, unsupported_os elsewhere.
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
		seen := listBareProcesses(ctx)
		for _, r := range m.look(time.Now().UTC(), seen) {
			l.add(r)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

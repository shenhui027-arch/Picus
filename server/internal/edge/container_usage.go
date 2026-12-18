package edge

import (
	"context"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// One baseline per running runtime ID, bounded by the inventory cap. No background
// polling: the interval is the actual elapsed time between topology observations.
type containerSampler struct {
	mu  sync.Mutex
	at  time.Time
	cpu map[string]containerCounter
}

type containerCounter struct {
	start time.Time
	ns    uint64
}

// Even the longest JSON encodings of the three optional fields fit in 128 bytes
// (including keys, punctuation, uint64, float64 and a UTC RFC3339Nano timestamp).
const containerSampleBudget = 128

func (s *containerSampler) sample(ctx context.Context, c *collector, groups procReader, spare int, now time.Time) {
	if !s.mu.TryLock() {
		return
	}
	defer s.mu.Unlock()
	elapsed := now.Sub(s.at)
	if elapsed < time.Second || ctx.Err() != nil {
		return
	}
	next := make(map[string]containerCounter)
	at := now.UTC()
	for i := range c.obs.Containers {
		if spare < containerSampleBudget || ctx.Err() != nil {
			break
		}
		item := &c.obs.Containers[i]
		pids := c.scan.members[item.ID]
		if item.State != "running" || len(pids) == 0 || len(item.ID) != 64 {
			continue
		}
		// Recheck the lowest PID after runtime enumeration. A PID may have
		// disappeared or been reused; only the original full ID may match.
		data, err := c.proc.ReadFile(pidPath(pids[0], "cgroup"), cgroupLimit)
		if err != nil || len(data) == cgroupLimit {
			continue
		}
		cpu, memory := cgroupUsage(groups, string(data), item.ID)
		if cpu != nil {
			cur := containerCounter{ns: *cpu}
			if item.StartedAt != nil {
				cur.start = *item.StartedAt
			}
			next[item.ID] = cur
			if prev, ok := s.cpu[item.ID]; ok && prev.start.Equal(cur.start) && cur.ns >= prev.ns {
				cores := float64(cur.ns-prev.ns) / float64(elapsed)
				item.CPUCores = &cores
			}
		}
		if item.CPUCores != nil || memory != nil {
			item.MemoryBytes = memory
			item.SampledAt = &at
			spare -= containerSampleBudget
		}
	}
	s.cpu, s.at = next, now
}

// cgroupUsage reads the container root, never a pod, the host, or a nested
// process's own resource group. Only exact runtime directory names are accepted.
func cgroupUsage(groups procReader, membership, id string) (cpuNS, memory *uint64) {
	for line := range strings.SplitSeq(membership, "\n") {
		hierarchy, rest, _ := strings.Cut(line, ":")
		controllers, dir, ok := strings.Cut(rest, ":")
		if !ok || !path.IsAbs(dir) || path.Clean(dir) != dir {
			continue
		}
		pos := strings.Index(dir, id)
		if pos < 0 {
			continue
		}
		tail, _, _ := strings.Cut(dir[pos:], "/")
		rel := dir[1 : pos+len(tail)]
		switch path.Base(rel) {
		case id, "docker-" + id + ".scope", "cri-containerd-" + id + ".scope", "crio-" + id + ".scope", "libpod-" + id + ".scope":
		default:
			continue
		}
		if hierarchy == "0" && controllers == "" {
			if cpuNS == nil {
				if us := cgroupNumber(groups, rel+"/cpu.stat", "usage_usec"); us != nil && *us <= ^uint64(0)/1000 {
					ns := *us * 1000
					cpuNS = &ns
				}
			}
			if memory == nil {
				memory = cgroupNumber(groups, rel+"/memory.current", "")
			}
			continue
		}
		for controller := range strings.SplitSeq(controllers, ",") {
			switch controller {
			case "cpuacct":
				for _, mount := range []string{"cpuacct", "cpu,cpuacct", "cpuacct,cpu"} {
					cpuNS = cgroupNumber(groups, mount+"/"+rel+"/cpuacct.usage", "")
					if cpuNS != nil {
						break
					}
				}
			case "memory":
				memory = cgroupNumber(groups, "memory/"+rel+"/memory.usage_in_bytes", "")
			}
		}
	}
	return cpuNS, memory
}

func cgroupNumber(groups procReader, file, field string) *uint64 {
	data, err := groups.ReadFile(file, 4096)
	if err != nil || len(data) == 4096 {
		return nil
	}
	value := strings.TrimSpace(string(data))
	if field != "" {
		lines := value
		value = ""
		for line := range strings.SplitSeq(lines, "\n") {
			if key, raw, ok := strings.Cut(line, " "); ok && key == field {
				value = strings.TrimSpace(raw)
				break
			}
		}
	}
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

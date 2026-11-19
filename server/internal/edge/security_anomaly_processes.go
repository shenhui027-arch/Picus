package edge

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

func secAnomalyProcEnv(env *secEnv) *secEnv {
	if env.proc != "" || env.root == "" {
		return env
	}
	return secCached(env, "anomaly-proc-env", func() *secEnv {
		return &secEnv{proc: env.path("/proc")}
	})
}

func secAnomalyProcessEvidence(p secProc) string {
	return fmt.Sprintf("pid=%d uid=%d comm=%s", p.PID, p.UID, p.Comm)
}

func secAnomalyProcessMatches(ctx context.Context, env *secEnv, match func(secProc) (float64, map[string]string)) edgeproto.SecurityCheck {
	const source = "/proc"
	procs, err := secProcesses(secAnomalyProcEnv(env))
	if err != nil {
		return secAnomalyIncomplete(source, false, err)
	}

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	if len(procs) == 8192 {
		secAnomalyDegrade(&out, secDetail("truncated", source), true)
	}
	type group struct {
		item  edgeproto.SecurityItem
		score float64
		count int
	}
	groups := make(map[string]group)
	for _, p := range procs {
		if ctx.Err() != nil {
			secAnomalyDegrade(&out, "timeout", false)
			out.Detail = "timeout"
			break
		}
		key := cmp.Or(p.Exe, p.Comm)
		if key == "" {
			continue
		}
		score, attrs := match(p)
		if attrs == nil {
			continue
		}
		g := groups[key]
		g.count++
		if g.count == 1 || score > g.score {
			g.score = score
			g.item.Key = key
			g.item.Summary = fmt.Sprintf("%s: %s%%", key, secAnomalyDecimal(score))
			g.item.Attrs = attrs
		}
		if len(g.item.Evidence) < edgeproto.MaxSecurityEvidenceLines {
			g.item.Evidence = append(g.item.Evidence, secAnomalyProcessEvidence(p))
		}
		groups[key] = g
	}
	for _, g := range groups {
		g.item.Attrs["count"] = strconv.Itoa(g.count)
		out.Items = append(out.Items, g.item)
	}
	return out
}

func secCPURunawayProcess(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const uptimeFile = "/proc/uptime"
	uptime := secUptime(secAnomalyProcEnv(env))
	if uptime <= 0 || math.IsNaN(uptime) || math.IsInf(uptime, 0) {
		// The shared reading uses zero for both a missing value and a just-booted host.
		data, truncated, err := secAnomalyReadProc(env, uptimeFile)
		if err != nil || truncated {
			return secAnomalyIncomplete(uptimeFile, truncated, err)
		}
		fields := bytes.Fields(data)
		if len(fields) == 0 {
			return secAnomalyIncomplete(uptimeFile, false, errSecAnomalyValue)
		}
		uptime, err = strconv.ParseFloat(string(fields[0]), 64)
		if err != nil || uptime < 0 || math.IsNaN(uptime) || math.IsInf(uptime, 0) {
			return secAnomalyIncomplete(uptimeFile, false, errSecAnomalyValue)
		}
	}
	if uptime < 30*60 {
		return edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: uptimeFile}
	}
	return secAnomalyProcessMatches(ctx, env, func(p secProc) (float64, map[string]string) {
		runtime := uptime - float64(p.StartTick)/secClockTicks
		if runtime < 30*60 {
			return 0, nil
		}
		percent := 100 * float64(p.CPUTicks) / secClockTicks / runtime
		if percent < 90 {
			return 0, nil
		}
		return percent, map[string]string{
			"cpu_percent": secAnomalyDecimal(percent), "runtime_minutes": secAnomalyDecimal(runtime / 60),
		}
	})
}

func secMemoryHogProcess(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const filename = "/proc/meminfo"
	data, truncated, err := secAnomalyReadProc(env, filename)
	if err != nil || truncated {
		return secAnomalyIncomplete(filename, truncated, err)
	}
	var memTotal uint64
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if value, ok := bytes.CutPrefix(line, []byte("MemTotal:")); ok {
			memTotal, err = secAnomalyUint(value, 0)
			break
		}
	}
	if err != nil || memTotal == 0 {
		return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
	}
	return secAnomalyProcessMatches(ctx, env, func(p secProc) (float64, map[string]string) {
		percent := 100 * float64(p.RSSKiB) / float64(memTotal)
		if percent < 60 {
			return 0, nil
		}
		return percent, map[string]string{"rss_percent": secAnomalyDecimal(percent)}
	})
}

func secAnomalyWalkProcDirs(ctx context.Context, env *secEnv, visit func(int, string, *edgeproto.SecurityCheck) bool) edgeproto.SecurityCheck {
	const proc = "/proc"
	f, err := os.OpenFile(secAnomalyProcPath(env, proc), os.O_RDONLY|secOpenFlags, 0)
	if err != nil {
		return secAnomalyIncomplete(proc, false, err)
	}
	defer f.Close()

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: proc}
	read := false
	remaining := 50000
	for ctx.Err() == nil {
		entries, err := f.ReadDir(min(remaining+1, 128))
		read = read || len(entries) > 0 || err == nil || errors.Is(err, io.EOF)
		for _, entry := range entries {
			if ctx.Err() != nil {
				break
			}
			if remaining == 0 {
				secAnomalyDegrade(&out, secDetail("truncated", proc), true)
				return out
			}
			remaining--
			pid, err := strconv.Atoi(entry.Name())
			if err == nil && pid > 0 && entry.IsDir() && !visit(pid, proc+"/"+entry.Name(), &out) {
				return out
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				if !read {
					return secAnomalyIncomplete(proc, false, err)
				}
				secAnomalyDegrade(&out, secAnomalyReadDetail(proc, err), false)
			}
			break
		}
	}
	if ctx.Err() != nil {
		secAnomalyDegrade(&out, "timeout", false)
		out.Detail = "timeout"
	}
	return out
}

func secPIDUsageHigh(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	var maximum uint64
	var evidence []string
	for _, filename := range [...]string{"/proc/sys/kernel/pid_max", "/proc/sys/kernel/threads-max"} {
		data, truncated, err := secAnomalyReadProc(env, filename)
		if err != nil || truncated {
			return secAnomalyIncomplete(filename, truncated, err)
		}
		value, err := secAnomalyUint(data, 0)
		if err != nil || value == 0 {
			return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
		}
		if maximum == 0 || value < maximum {
			maximum = value
		}
		evidence = append(evidence, filename+":1: "+strings.TrimRight(string(data), "\r\n"))
	}

	// The process cache omits Edge itself and does not contain thread counts.
	var used uint64
	out := secAnomalyWalkProcDirs(ctx, env, func(_ int, dir string, out *edgeproto.SecurityCheck) bool {
		filename := dir + "/status"
		data, truncated, err := secAnomalyReadProc(env, filename)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return true // The process exited after the directory was listed.
		case truncated:
			secAnomalyDegrade(out, secDetail("truncated", filename), true)
			return true
		case err != nil:
			secAnomalyDegrade(out, secAnomalyReadDetail(filename, err), false)
			return true
		}

		for line := range bytes.SplitSeq(data, []byte("\n")) {
			if value, ok := bytes.CutPrefix(line, []byte("Threads:")); ok {
				threads, err := secAnomalyUint(value, 0)
				if err == nil && threads > 0 {
					used += min(threads, ^uint64(0)-used)
					return true
				}
				break
			}
		}
		secAnomalyDegrade(out, secAnomalyReadDetail(filename, errSecAnomalyValue), false)
		return true
	})
	if used == 0 && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	if out.State != edgeproto.SecurityFailed && float64(used)/float64(maximum) >= 0.8 {
		item := secAnomalyUsageItem("pids", used, maximum)
		item.Evidence = evidence
		out.Items = []edgeproto.SecurityItem{item}
	}
	return out
}

type secAnomalyDeletedFile struct {
	files []fs.FileInfo
	pids  map[int]struct{}
	size  uint64
}

func (g *secAnomalyDeletedFile) add(ctx context.Context, info fs.FileInfo, pid int) {
	g.pids[pid] = struct{}{}
	size := uint64(info.Size())
	// Multiple descriptors can hold the same inode after an unlink.
	for i, previous := range g.files {
		if ctx.Err() != nil {
			return
		}
		if os.SameFile(previous, info) {
			if previous.Size() < info.Size() {
				g.size += min(size-uint64(previous.Size()), ^uint64(0)-g.size)
				g.files[i] = info
			}
			return
		}
	}
	g.files = append(g.files, info)
	g.size += min(size, ^uint64(0)-g.size)
}

func secAnomalyScanDeletedFDs(ctx context.Context, env *secEnv, pid int, dir string, remaining *int, groups map[string]*secAnomalyDeletedFile, out *edgeproto.SecurityCheck) bool {
	f, err := os.OpenFile(secAnomalyProcPath(env, dir), os.O_RDONLY|secOpenFlags, 0)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			secAnomalyDegrade(out, secAnomalyReadDetail(dir, err), false)
		}
		return true
	}
	defer f.Close()

	for ctx.Err() == nil {
		fds, readErr := f.ReadDir(min(*remaining+1, 128))
		for _, fd := range fds {
			if ctx.Err() != nil {
				return true
			}
			if *remaining == 0 {
				secAnomalyDegrade(out, secDetail("truncated", dir), true)
				return false
			}
			(*remaining)--
			filename := dir + "/" + fd.Name()
			full := secAnomalyProcPath(env, filename)
			target, err := os.Readlink(full)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secAnomalyDegrade(out, secAnomalyReadDetail(filename, err), false)
				}
				continue
			}
			original, deleted := strings.CutSuffix(target, " (deleted)")
			if !deleted || !path.IsAbs(original) {
				continue
			}
			info, err := os.Stat(full)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secAnomalyDegrade(out, secAnomalyReadDetail(filename, err), false)
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			// A descriptor may be reused between readlink and stat.
			if current, err := os.Readlink(full); err != nil || current != target {
				continue
			}
			g := groups[original]
			if g == nil {
				g = &secAnomalyDeletedFile{pids: make(map[int]struct{})}
				groups[original] = g
			}
			g.add(ctx, info, pid)
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, fs.ErrNotExist) {
				secAnomalyDegrade(out, secAnomalyReadDetail(dir, readErr), false)
			}
			break
		}
	}
	return true
}

func secDeletedFilesHoldingSpace(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	groups := make(map[string]*secAnomalyDeletedFile)
	remaining := 200000
	out := secAnomalyWalkProcDirs(ctx, env, func(pid int, dir string, out *edgeproto.SecurityCheck) bool {
		return secAnomalyScanDeletedFDs(ctx, env, pid, dir+"/fd", &remaining, groups, out)
	})

	var snapshot map[int]secProc
	for filename, g := range groups {
		if g.size < secAnomalyGiB {
			continue
		}
		if snapshot == nil && ctx.Err() == nil {
			procs, _ := secProcesses(secAnomalyProcEnv(env))
			snapshot = make(map[int]secProc, len(procs))
			for _, p := range procs {
				snapshot[p.PID] = p
			}
		}
		item := secAnomalySizeItem(filename, g.size)
		item.Attrs["count"] = strconv.Itoa(len(g.pids))
		item.Attrs["process"] = ""
		pids := make([]int, 0, len(g.pids))
		for pid := range g.pids {
			pids = append(pids, pid)
		}
		slices.Sort(pids)
		for _, pid := range pids[:min(len(pids), edgeproto.MaxSecurityEvidenceLines)] {
			p, ok := snapshot[pid]
			if !ok {
				p = secProc{PID: pid, UID: -1}
			}
			if p.Comm == "" && ctx.Err() == nil {
				if data, truncated, err := secAnomalyReadProc(env, fmt.Sprintf("/proc/%d/comm", pid)); err == nil && !truncated {
					p.Comm = strings.TrimSuffix(string(data), "\n")
				}
			}
			if item.Attrs["process"] == "" {
				item.Attrs["process"] = p.Comm
			}
			item.Evidence = append(item.Evidence, secAnomalyProcessEvidence(p))
		}
		out.Items = append(out.Items, item)
	}
	return out
}

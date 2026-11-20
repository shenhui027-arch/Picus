package edge

import (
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
	"picus/internal/hostrules"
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
	return secText(secRedact(fmt.Sprintf("pid=%d uid=%d comm=%s", p.PID, p.UID, p.Comm)), edgeproto.MaxSecurityText)
}

func secAnomalyProcessMatches(ctx context.Context, env *secEnv, match func(secProc) (float64, map[string]string)) edgeproto.SecurityCheck {
	const source = "/proc"
	procEnv := secAnomalyProcEnv(env)
	procs, err := secProcesses(procEnv)
	if err != nil {
		return secAnomalyIncomplete(source, false, err)
	}

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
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
			g.item.Summary = secText(fmt.Sprintf("%s: %s%%", secRedact(key), secAnomalyDecimal(score)), edgeproto.MaxSecurityText)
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
	secApplyProcCoverage(&out, procEnv)
	return out
}

func secCPURunawayProcess(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const uptimeFile = "/proc/uptime"
	uptime := secUptime(secAnomalyProcEnv(env))
	if uptime <= 0 || math.IsNaN(uptime) || math.IsInf(uptime, 0) {
		// The shared reading uses zero for both a missing value and a just-booted host.
		data, truncated, err := secAnomalyReadProc(env, uptimeFile)
		if err != nil || truncated {
			return secAnomalyIncomplete(uptimeFile, truncated, err)
		}
		fields := strings.Fields(string(data))
		if len(fields) == 0 {
			return secAnomalyIncomplete(uptimeFile, false, errSecAnomalyValue)
		}
		uptime, err = strconv.ParseFloat(fields[0], 64)
		if err != nil || uptime < 0 || math.IsNaN(uptime) || math.IsInf(uptime, 0) {
			return secAnomalyIncomplete(uptimeFile, false, errSecAnomalyValue)
		}
	}
	runtimeMin := secParam(p, hostrules.CPURunawayProcess, "runtime_minutes_min") * 60
	if uptime < runtimeMin {
		return edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: uptimeFile}
	}
	cpuPercentMin := secParam(p, hostrules.CPURunawayProcess, "cpu_percent_min")
	return secAnomalyProcessMatches(ctx, env, func(p secProc) (float64, map[string]string) {
		runtime := uptime - float64(p.StartTick)/secClockTicks
		if runtime < runtimeMin {
			return 0, nil
		}
		percent := 100 * float64(p.CPUTicks) / secClockTicks / runtime
		if percent < cpuPercentMin {
			return 0, nil
		}
		return percent, map[string]string{
			"cpu_percent": secAnomalyDecimal(percent), "runtime_minutes": secAnomalyDecimal(runtime / 60),
		}
	})
}

func secMemoryHogProcess(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const filename = "/proc/meminfo"
	var memTotal uint64
	var valueErr error
	truncated, err := secFaultReadLines(secAnomalyProcPath(env, filename), secAnomalyProcValueLimit, func(_ int, line string) bool {
		if value, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			memTotal, valueErr = secAnomalyUint([]byte(value), 0)
			return false
		}
		return true
	})
	if err != nil || truncated {
		return secAnomalyIncomplete(filename, truncated, err)
	}
	if valueErr != nil || memTotal == 0 {
		return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
	}
	rssPercentMin := secParam(p, hostrules.MemoryHogProcess, "rss_percent_min")
	return secAnomalyProcessMatches(ctx, env, func(p secProc) (float64, map[string]string) {
		percent := 100 * float64(p.RSSKiB) / float64(memTotal)
		if percent < rssPercentMin {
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

func secPIDUsageHigh(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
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
		evidence = append(evidence, secFaultEvidence(filename, 1, strings.TrimRight(string(data), "\r")))
	}

	// The process cache omits Edge itself and does not contain thread counts.
	var used uint64
	out := secAnomalyWalkProcDirs(ctx, env, func(_ int, dir string, out *edgeproto.SecurityCheck) bool {
		filename := dir + "/status"
		var threads uint64
		truncated, err := secFaultReadLines(secAnomalyProcPath(env, filename), secAnomalyProcValueLimit, func(_ int, line string) bool {
			if value, ok := strings.CutPrefix(line, "Threads:"); ok {
				threads, _ = secAnomalyUint([]byte(value), 0)
				return false
			}
			return true
		})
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

		if threads == 0 {
			secAnomalyDegrade(out, secAnomalyReadDetail(filename, errSecAnomalyValue), false)
		} else {
			used += min(threads, ^uint64(0)-used)
		}
		return true
	})
	if used == 0 && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	percentMin := secParam(p, hostrules.PIDUsageHigh, "percent_min")
	if out.State != edgeproto.SecurityFailed && float64(used)*100 >= percentMin*float64(maximum) {
		item := secAnomalyUsageItem("pids", used, maximum)
		item.Evidence = evidence
		out.Items = []edgeproto.SecurityItem{item}
	}
	return out
}

type secAnomalyDeletedInode struct {
	info fs.FileInfo
	size uint64
}

type secAnomalyDeletedFile struct {
	files []secAnomalyDeletedInode
	pids  map[int]struct{}
	size  uint64
}

func (g *secAnomalyDeletedFile) add(ctx context.Context, info fs.FileInfo, size uint64, pid int) {
	g.pids[pid] = struct{}{}
	// Multiple descriptors can hold the same inode after an unlink.
	for i, previous := range g.files {
		if ctx.Err() != nil {
			return
		}
		if os.SameFile(previous.info, info) {
			if previous.size < size {
				g.size += min(size-previous.size, ^uint64(0)-g.size)
				g.files[i].size = size
			}
			return
		}
	}
	g.files = append(g.files, secAnomalyDeletedInode{info: info, size: size})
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
			if !deleted || !path.IsAbs(original) || strings.HasPrefix(original, "/memfd:") {
				continue
			}
			info, size, err := secAnomalyDeletedStat(full)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secAnomalyDegrade(out, secAnomalyReadDetail(filename, err), false)
				}
				continue
			}
			if info == nil {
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
			g.add(ctx, info, size, pid)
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

func secDeletedFilesHoldingSpace(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	groups := make(map[string]*secAnomalyDeletedFile)
	remaining := 200000
	out := secAnomalyWalkProcDirs(ctx, env, func(pid int, dir string, out *edgeproto.SecurityCheck) bool {
		return secAnomalyScanDeletedFDs(ctx, env, pid, dir+"/fd", &remaining, groups, out)
	})

	var snapshot map[int]secProc
	procEnv := secAnomalyProcEnv(env)
	sizeMin := secParam(p, hostrules.DeletedFilesHoldingSpace, "size_gib_min") * secAnomalyGiB
	for filename, g := range groups {
		if float64(g.size) < sizeMin {
			continue
		}
		if snapshot == nil && ctx.Err() == nil {
			procs, err := secProcesses(procEnv)
			if err != nil && out.State == edgeproto.SecurityOK {
				secAnomalyDegrade(&out, secAnomalyReadDetail("/proc", err), false)
			}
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
					p.Comm = string(data)
				}
			}
			if item.Attrs["process"] == "" {
				item.Attrs["process"] = secText(secRedact(p.Comm), edgeproto.MaxSecurityText)
			}
			item.Evidence = append(item.Evidence, secAnomalyProcessEvidence(p))
		}
		out.Items = append(out.Items, item)
	}
	if snapshot != nil {
		secApplyProcCoverage(&out, procEnv)
	}
	return out
}

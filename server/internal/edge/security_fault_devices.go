package edge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

func secZombieProcesses(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const source = "/proc"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	procEnv := env
	if env.proc == "" && env.root != "" {
		procEnv = &secEnv{proc: env.path(source)}
	}
	procs, err := secProcesses(procEnv)
	if err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, source)
		return out
	}
	type zombies struct {
		count    int
		evidence []string
	}
	all := 0
	parents := make(map[int]*zombies)
	byPID := make(map[int]secProc, len(procs))
	for _, proc := range procs {
		if ctx.Err() != nil {
			break
		}
		byPID[proc.PID] = proc
		pid := strconv.Itoa(proc.PID)
		filename := "/proc/" + pid + "/stat"
		actual := env.path(filename)
		if procEnv.proc != "" {
			actual = filepath.Join(procEnv.proc, pid, "stat")
		}
		data, truncated, err := secFaultReadPath(actual, 4096)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // The process can exit after the snapshot.
		case err != nil:
			secFaultIssue(&out, secFaultError(err, filename), false)
			continue
		case truncated:
			secFaultIssue(&out, secDetail("truncated", filename), true)
			continue
		}
		stat := string(data)
		end := strings.LastIndexByte(stat, ')')
		if end < 0 {
			secFaultIssue(&out, filename, false)
			continue
		}
		fields := strings.Fields(stat[end+1:])
		if len(fields) == 0 || fields[0] != "Z" {
			continue
		}
		group := parents[proc.PPID]
		if group == nil {
			group = &zombies{}
			parents[proc.PPID] = group
		}
		group.count++
		all++
		if len(group.evidence) < edgeproto.MaxSecurityEvidenceLines {
			group.evidence = append(group.evidence, secText(secRedact(fmt.Sprintf("pid=%d uid=%d comm=%s", proc.PID, proc.UID, proc.Comm)), edgeproto.MaxSecurityText))
		}
	}
	type report struct {
		zombies
		parent  string
		trigger bool
	}
	groups := make(map[string]*report)
	perParentMin := secParam(p, hostrules.ZombieProcesses, "per_parent_min")
	totalMin := secParam(p, hostrules.ZombieProcesses, "total_min")
	for _, pid := range slices.Sorted(maps.Keys(parents)) {
		group := parents[pid]
		parent := byPID[pid]
		comm := cmp.Or(parent.Comm, "unknown")
		key := comm + " " + cmp.Or(parent.Exe, comm)
		merged := groups[key]
		if merged == nil {
			merged = &report{parent: comm}
			groups[key] = merged
		}
		merged.count += group.count
		merged.trigger = merged.trigger || float64(group.count) >= perParentMin
		merged.evidence = append(merged.evidence, group.evidence[:min(len(group.evidence), edgeproto.MaxSecurityEvidenceLines-len(merged.evidence))]...)
	}
	for key, group := range groups {
		if float64(all) < totalMin && !group.trigger {
			continue
		}
		count := strconv.Itoa(group.count)
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: key, Summary: secText(secRedact(key)+": "+count, edgeproto.MaxSecurityText), Evidence: group.evidence,
			Attrs: map[string]string{"count": count, "parent": secText(secRedact(group.parent), edgeproto.MaxSecurityText)},
		})
	}
	secApplyProcCoverage(&out, procEnv)
	return out
}

func secNICLinkDown(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const source = "/sys/class/net"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	remaining := 4096
	truncated, err := secFaultReadDir(ctx, env, source, &remaining, func(entry fs.DirEntry) {
		dir := source + "/" + entry.Name()
		device := dir + "/device"
		if _, err := os.Stat(env.path(device)); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				secFaultIssue(&out, secFaultError(err, device), false)
			}
			return
		}
		read := func(name string) (string, error) {
			filename := dir + "/" + name
			data, truncated, err := secFaultRead(env, filename, 4096)
			if truncated {
				secFaultIssue(&out, secDetail("truncated", filename), true)
				return "", fs.ErrInvalid
			}
			return strings.TrimSpace(string(data)), err
		}
		flags, err := read("flags")
		if err != nil {
			secFaultIssue(&out, secFaultError(err, dir+"/flags"), false)
			return
		}
		flagsValue, err := strconv.ParseUint(flags, 0, 64)
		if err != nil {
			secFaultIssue(&out, dir+"/flags", false)
			return
		}
		if flagsValue&1 == 0 {
			return
		}

		state, stateErr := read("operstate")
		evidence := []string{secFaultEvidence(dir+"/flags", 1, flags)}
		if stateErr == nil {
			evidence = append(evidence, secFaultEvidence(dir+"/operstate", 1, state))
		}
		if state != "down" {
			carrier, carrierErr := read("carrier")
			if carrierErr == nil {
				evidence = append(evidence, secFaultEvidence(dir+"/carrier", 1, carrier))
			}
			switch {
			case stateErr != nil && !errors.Is(stateErr, fs.ErrNotExist):
				secFaultIssue(&out, secFaultError(stateErr, dir+"/operstate"), false)
			case carrierErr != nil && (stateErr != nil || !errors.Is(carrierErr, fs.ErrNotExist)):
				secFaultIssue(&out, secFaultError(carrierErr, dir+"/carrier"), false)
			}
			if carrierErr != nil || carrier != "0" {
				return
			}
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: entry.Name(), Summary: entry.Name() + ": link down", Evidence: evidence,
		})
	})
	if err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, source)
		if len(out.Items) > 0 {
			out.State = edgeproto.SecurityDegraded
		}
	} else if truncated {
		secFaultIssue(&out, secDetail("truncated", source), true)
	}
	return out
}

func secBondDegraded(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const source = "/proc/net/bonding"
	if !secSameNetNS(env) {
		return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "other_netns", Source: source}
	}
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	remaining := 4096
	truncated, err := secFaultReadDir(ctx, env, source, &remaining, func(entry fs.DirEntry) {
		bond := entry.Name()
		filename := source + "/" + bond
		slave := ""
		truncated, err := secFaultReadLines(env.path(filename), 256<<10, func(lineNumber int, line string) bool {
			if ctx.Err() != nil {
				return false
			}
			key, val, found := strings.Cut(strings.TrimSpace(line), ":")
			if !found {
				return true
			}
			val = strings.TrimSpace(val)
			if key == "Slave Interface" {
				slave = val
			}
			if key == "MII Status" && val == "down" {
				itemKey := bond
				if slave != "" {
					itemKey += "/" + slave
				}
				out.Items = append(out.Items, edgeproto.SecurityItem{
					Key: itemKey, Summary: secText(secRedact(itemKey)+": MII Status: down", edgeproto.MaxSecurityText),
					Evidence: []string{secFaultEvidence(filename, lineNumber, line)},
				})
			}
			return true
		})
		if err != nil {
			secFaultIssue(&out, secFaultError(err, filename), false)
		}
		if truncated {
			secFaultIssue(&out, secDetail("truncated", filename), true)
		}
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, source)
		if len(out.Items) > 0 {
			out.State = edgeproto.SecurityDegraded
		}
	} else if truncated {
		secFaultIssue(&out, secDetail("truncated", source), true)
	}
	return out
}

var (
	secFaultKernelParts = regexp.MustCompile("[0-9]+|[^0-9]+")
	secFaultPackageName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9+.@:_-]*$")
)

func secFaultCompareKernels(a, b string) int {
	aParts, bParts := secFaultKernelParts.FindAllString(a, -1), secFaultKernelParts.FindAllString(b, -1)
	for i := 0; i < min(len(aParts), len(bParts)); i++ {
		x, y := aParts[i], bParts[i]
		if x[0] >= '0' && x[0] <= '9' && y[0] >= '0' && y[0] <= '9' {
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			if diff := cmp.Compare(len(x), len(y)); diff != 0 {
				return diff
			}
		}
		if diff := strings.Compare(x, y); diff != 0 {
			return diff
		}
	}
	return cmp.Compare(len(aParts), len(bParts))
}

func secRebootRequired(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK}
	for _, marker := range []string{"/var/run/reboot-required", "/run/reboot-required"} {
		if _, err := secFaultFollow(env, marker); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				secFaultIssue(&out, secFaultError(err, marker), false)
			}
			continue
		}
		out.Source = marker
		item := edgeproto.SecurityItem{Key: "reboot", Summary: marker, Evidence: []string{marker}}
		filename := marker + ".pkgs"
		actual, err := secFaultFollow(env, filename)
		var truncated bool
		if err == nil {
			truncated, err = secFaultReadLines(env.path(actual), 64<<10, func(lineNumber int, line string) bool {
				if len(item.Evidence) < edgeproto.MaxSecurityEvidenceLines && secFaultPackageName.MatchString(strings.TrimSpace(line)) {
					item.Evidence = append(item.Evidence, secFaultEvidence(filename, lineNumber, line))
				}
				return ctx.Err() == nil
			})
		}
		switch {
		case truncated:
			secFaultIssue(&out, secDetail("truncated", filename), true)
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			secFaultIssue(&out, secFaultError(err, filename), false)
		}
		out.Items = append(out.Items, item)
		return out
	}

	const dpkg = "/var/lib/dpkg"
	if secHostHas(env, dpkg) {
		out.Source = dpkg
		if out.State != edgeproto.SecurityOK {
			out.State = edgeproto.SecurityFailed
		}
		return out
	}

	rpm := false
	for _, dir := range []string{"/usr/lib/sysimage/rpm", "/var/lib/rpm"} {
		for _, file := range []string{"rpmdb.sqlite", "Packages", "Packages.db"} {
			filename := dir + "/" + file
			actual, err := secFaultFollow(env, filename)
			if err == nil {
				info, err := os.Stat(env.path(actual))
				rpm = rpm || (err == nil && info.Mode().IsRegular())
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					secFaultIssue(&out, secFaultError(err, filename), false)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				secFaultIssue(&out, secFaultError(err, filename), false)
			}
		}
	}
	if !rpm {
		if out.State == edgeproto.SecurityOK {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_reboot_hint"
		} else {
			out.State = edgeproto.SecurityFailed
		}
		return out
	}

	const boot = "/boot"
	const release = "/proc/sys/kernel/osrelease"
	out.Source = boot
	latest := ""
	remaining := 4096
	truncated, err := secFaultReadDir(ctx, env, boot, &remaining, func(entry fs.DirEntry) {
		version, ok := strings.CutPrefix(entry.Name(), "vmlinuz-")
		if !ok || version == "" || strings.HasPrefix(version, "0-rescue-") || entry.IsDir() {
			return
		}
		if latest == "" || secFaultCompareKernels(version, latest) > 0 {
			latest = version
		}
	})
	switch {
	case truncated:
		secFaultIssue(&out, secDetail("truncated", boot), true)
		return out
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, boot)
		return out
	case latest == "":
		if out.State == edgeproto.SecurityOK {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_reboot_hint"
		} else {
			out.State = edgeproto.SecurityFailed
		}
		return out
	}
	data, truncated, err := secFaultRead(env, release, 4096)
	running := strings.TrimSpace(string(data))
	switch {
	case truncated:
		secFaultIssue(&out, secDetail("truncated", release), true)
	case errors.Is(err, fs.ErrNotExist), err == nil && running == "":
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_reboot_hint"
	case err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, release)
	case running != latest:
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: "reboot", Summary: secText(secRedact(running)+" -> "+secRedact(latest), edgeproto.MaxSecurityText),
			Evidence: []string{secFaultEvidence(release, 1, running), secText(boot+"/vmlinuz-"+latest, edgeproto.MaxSecurityText)},
		})
	}
	return out
}

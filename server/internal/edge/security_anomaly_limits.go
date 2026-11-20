package edge

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

const secAnomalyProcValueLimit = 64 << 10

var errSecAnomalyValue = errors.New("invalid proc value")

func secAnomalyProcPath(env *secEnv, filename string) string {
	if env.proc != "" && env.proc != "/proc" {
		return env.proc + strings.TrimPrefix(filename, "/proc")
	}
	return env.path(filename)
}

func secAnomalyReadProc(env *secEnv, filename string) ([]byte, bool, error) {
	var data []byte
	truncated, err := secFaultReadLines(secAnomalyProcPath(env, filename), secAnomalyProcValueLimit, func(_ int, line string) bool {
		data = []byte(line)
		return false
	})
	return data, truncated, err
}

func secAnomalyReadDetail(filename string, err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return secDetail("permission_denied", filename)
	case errors.Is(err, fs.ErrNotExist):
		return secDetail("not_found", filename)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return filename
	}
}

func secAnomalyIncomplete(filename string, truncated bool, err error) edgeproto.SecurityCheck {
	if truncated {
		return edgeproto.SecurityCheck{
			State: edgeproto.SecurityDegraded, Detail: secDetail("truncated", filename),
			Source: filename, Truncated: true,
		}
	}
	return edgeproto.SecurityCheck{
		State: edgeproto.SecurityFailed, Detail: secAnomalyReadDetail(filename, err), Source: filename,
	}
}

func secAnomalyDegrade(out *edgeproto.SecurityCheck, detail string, truncated bool) {
	if out.Detail == "" || (truncated && !out.Truncated) {
		out.Detail = detail
	}
	out.State = edgeproto.SecurityDegraded
	out.Truncated = out.Truncated || truncated
}

func secAnomalyUint(data []byte, column int) (uint64, error) {
	fields := bytes.Fields(data)
	if len(fields) <= column {
		return 0, errSecAnomalyValue
	}
	return strconv.ParseUint(string(fields[column]), 10, 64)
}

func secAnomalyDecimal(n float64) string {
	return strconv.FormatFloat(math.Round(n*100)/100, 'f', -1, 64)
}

func secAnomalyUsageItem(key string, used, max uint64) edgeproto.SecurityItem {
	return edgeproto.SecurityItem{
		Key: key, Summary: fmt.Sprintf("%d/%d", used, max),
		Attrs: map[string]string{
			"used": strconv.FormatUint(used, 10), "max": strconv.FormatUint(max, 10),
		},
	}
}

func secFileDescriptorsHigh(_ context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const filename = "/proc/sys/fs/file-nr"
	data, truncated, err := secAnomalyReadProc(env, filename)
	if err != nil || truncated {
		return secAnomalyIncomplete(filename, truncated, err)
	}
	used, usedErr := secAnomalyUint(data, 0)
	maximum, maxErr := secAnomalyUint(data, 2)
	if usedErr != nil || maxErr != nil || maximum == 0 {
		return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
	}

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: filename}
	if percent := 100 * float64(used) / float64(maximum); percent >= secParam(p, hostrules.FileDescriptorsHigh, "percent_min") {
		item := secAnomalyUsageItem("file-nr", used, maximum)
		item.Attrs["percent"] = secAnomalyDecimal(percent)
		item.Evidence = []string{secFaultEvidence(filename, 1, strings.TrimRight(string(data), "\r"))}
		out.Items = append(out.Items, item)
	}
	return out
}

func secConntrackHigh(_ context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const (
		countFile = "/proc/sys/net/netfilter/nf_conntrack_count"
		maxFile   = "/proc/sys/net/netfilter/nf_conntrack_max"
	)
	if !secSameNetNS(env) {
		return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "other_netns", Source: countFile}
	}
	var values [2]uint64
	var evidence []string
	for i, filename := range [...]string{countFile, maxFile} {
		data, truncated, err := secAnomalyReadProc(env, filename)
		if errors.Is(err, fs.ErrNotExist) {
			return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "not_found", Source: filename}
		}
		if err != nil || truncated {
			return secAnomalyIncomplete(filename, truncated, err)
		}
		values[i], err = secAnomalyUint(data, 0)
		if err != nil || (i == 1 && values[i] == 0) {
			return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
		}
		evidence = append(evidence, secFaultEvidence(filename, 1, strings.TrimRight(string(data), "\r")))
	}

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: countFile}
	if percent := 100 * float64(values[0]) / float64(values[1]); percent >= secParam(p, hostrules.ConntrackHigh, "percent_min") {
		item := secAnomalyUsageItem("conntrack", values[0], values[1])
		item.Attrs["percent"], item.Evidence = secAnomalyDecimal(percent), evidence
		out.Items = append(out.Items, item)
	}
	return out
}

func secLoadExceedsCores(_ context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const filename = "/proc/loadavg"
	proc := cmp.Or(env.proc, env.path("/proc"))
	value := ""
	truncated, err := secFaultReadLines(filepath.Join(proc, "loadavg"), secAnomalyProcValueLimit, func(_ int, line string) bool {
		if fields := strings.Fields(line); len(fields) > 0 {
			value = fields[0]
		}
		return false
	})
	if err != nil {
		return secAnomalyIncomplete(filename, false, fs.ErrPermission)
	}
	if truncated {
		return secAnomalyIncomplete(filename, true, nil)
	}
	load, err := strconv.ParseFloat(value, 64)
	if err != nil || load < 0 || math.IsNaN(load) || math.IsInf(load, 0) {
		return secAnomalyIncomplete(filename, false, errSecAnomalyValue)
	}

	cores := 0
	truncated, err = secFaultReadLines(filepath.Join(proc, "cpuinfo"), 8<<20, func(_ int, line string) bool {
		key, _, found := strings.Cut(line, ":")
		if found && strings.TrimSpace(key) == "processor" {
			cores++
		}
		return true
	})
	if err != nil || truncated || cores == 0 {
		cores = runtime.NumCPU()
	}

	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: filename}
	ratio := math.Round(load/float64(cores)*100) / 100
	if ratio >= secParam(p, hostrules.LoadExceedsCores, "ratio_min") {
		out.Items = []edgeproto.SecurityItem{{
			Key: "load", Summary: fmt.Sprintf("load1 %.2f / %d cores", load, cores),
			Attrs: map[string]string{"ratio": strconv.FormatFloat(ratio, 'f', -1, 64)},
		}}
	}
	return out
}

func secTimeWaitExhaustion(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const portsFile = "/proc/sys/net/ipv4/ip_local_port_range"
	if !secSameNetNS(env) {
		return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "other_netns", Source: portsFile}
	}
	data, truncated, err := secAnomalyReadProc(env, portsFile)
	if err != nil || truncated {
		return secAnomalyIncomplete(portsFile, truncated, err)
	}
	low, lowErr := secAnomalyUint(data, 0)
	high, highErr := secAnomalyUint(data, 1)
	if lowErr != nil || highErr != nil || low < 1 || low > high || high > 65535 {
		return secAnomalyIncomplete(portsFile, false, errSecAnomalyValue)
	}

	count, out, missing := secAnomalyTimeWaitTables(ctx, env, "/proc/1/net")
	if missing {
		count, out, _ = secAnomalyTimeWaitTables(ctx, env, "/proc/net")
	}
	width := high - low + 1
	percentMin := secParam(p, hostrules.TimeWaitExhaustion, "port_percent_min")
	if out.State != edgeproto.SecurityFailed && float64(count)*100 >= percentMin*float64(width) {
		portRange := fmt.Sprintf("%d-%d", low, high)
		out.Items = []edgeproto.SecurityItem{{
			Key: "time_wait", Summary: fmt.Sprintf("%d/%d TIME_WAIT (%s)", count, width, portRange),
			Evidence: []string{secFaultEvidence(portsFile, 1, strings.TrimRight(string(data), "\r"))},
			Attrs:    map[string]string{"count": strconv.Itoa(count), "range": portRange},
		}}
	}
	return out
}

func secAnomalyTimeWaitTables(ctx context.Context, env *secEnv, dir string) (int, edgeproto.SecurityCheck, bool) {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: dir}
	var count, readable int
	missing := true
	for _, name := range [...]string{"tcp", "tcp6"} {
		filename := dir + "/" + name
		n, truncated, err := secAnomalyTimeWaitCount(ctx, env, filename)
		count += n
		missing = missing && errors.Is(err, fs.ErrNotExist)
		if err != nil {
			if n > 0 {
				readable++
			}
			// A missing tcp6 table is normal if IPv6 support is disabled.
			if name != "tcp6" || !errors.Is(err, fs.ErrNotExist) {
				secAnomalyDegrade(&out, secAnomalyReadDetail(filename, err), false)
			}
			continue
		}
		readable++
		if truncated {
			secAnomalyDegrade(&out, secDetail("truncated", filename), true)
		}
	}
	if readable == 0 {
		out.State = edgeproto.SecurityFailed
	}
	return count, out, missing
}

func secAnomalyTimeWaitCount(ctx context.Context, env *secEnv, filename string) (int, bool, error) {
	// The shared socket view discards raw states, so count only the state column here.
	count := 0
	truncated, err := secFaultReadLines(secAnomalyProcPath(env, filename), 16<<20, func(_ int, line string) bool {
		if ctx.Err() != nil {
			return false
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[3] == "06" {
			count++
		}
		return true
	})
	if err == nil {
		err = ctx.Err()
	}
	return count, truncated, err
}

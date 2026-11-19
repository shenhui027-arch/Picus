package edge

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

type secFaultKernelLog struct {
	data  [][]byte
	check edgeproto.SecurityCheck
}

func secFaultKernelLogs(ctx context.Context, env *secEnv) secFaultKernelLog {
	return secCached(env, "fault.kernel_log", func() secFaultKernelLog {
		var failure edgeproto.SecurityCheck
		if env.run != nil {
			const source = "journalctl"
			start := secFaultNow(env).Add(-24 * time.Hour)
			data, err := secFaultRun(ctx, env, []string{source, "-k", "--no-pager", "-o", "short-iso", "--since", start.Format("2006-01-02 15:04:05")})
			output := strings.ToLower(string(data))
			switch {
			case errors.Is(err, errSecOutputLimit):
				out := edgeproto.SecurityCheck{State: edgeproto.SecurityDegraded, Source: source, Detail: secDetail("truncated", source), Truncated: true}
				return secFaultKernelLog{[][]byte{data}, out}
			case secFaultCommandDenied(err, output):
				failure = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Source: source, Detail: secDetail("permission_denied", source)}
			case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist), strings.Contains(output, "no journal files"):
			case err == nil:
				return secFaultKernelLog{[][]byte{data}, edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}}
			default:
				failure = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Source: source, Detail: secFaultError(err, source)}
			}
		}
		log := secFaultKernelLog{check: edgeproto.SecurityCheck{State: edgeproto.SecurityOK}}
		var sources []string
		for _, filename := range []string{"/var/log/kern.log", "/var/log/messages"} {
			if ctx.Err() != nil {
				break
			}
			data, truncated, err := secReadAuthTail(env.path(filename))
			if err == nil {
				log.data = append(log.data, data)
				sources = append(sources, filename)
				if truncated {
					secFaultIssue(&log.check, secDetail("truncated", filename), true)
				}
				continue
			}
			if !errors.Is(err, fs.ErrNotExist) {
				detail := secFaultError(err, filename)
				secFaultIssue(&log.check, detail, false)
				if failure.State == "" || errors.Is(err, fs.ErrPermission) {
					failure = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Source: filename, Detail: detail}
				}
			}
		}
		if len(sources) != 0 {
			log.check.Source = strings.Join(sources, ", ")
			return log
		}
		if failure.State != "" {
			return secFaultKernelLog{check: failure}
		}
		return secFaultKernelLog{check: edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "no_kernel_log"}}
	})
}

type secFaultKernelEvent struct {
	key, pid string
	oomStage int
}

type secFaultKernelGroup struct {
	count      int
	latest     time.Time
	evidence   []secFaultKernelEvidence
	lastRecord map[string]secFaultOOMRecord
}

type secFaultKernelEvidence struct {
	at   time.Time
	line string
}

type secFaultOOMRecord struct {
	at    time.Time
	stage int
}

func secFaultKernelCheck(ctx context.Context, env *secEnv, match func(string) secFaultKernelEvent) edgeproto.SecurityCheck {
	log := secFaultKernelLogs(ctx, env)
	out := log.check
	now := secFaultNow(env)
	start := now.Add(-24 * time.Hour)
	groups := make(map[string]*secFaultKernelGroup)
	firstSource := make(map[string]bool)
	for source, data := range log.data {
		for line := range strings.SplitSeq(string(data), "\n") {
			if ctx.Err() != nil {
				break
			}
			i := strings.Index(line, " kernel:")
			if i < 0 {
				continue
			}
			at := secAuthTime(line, now)
			if at.Before(start) || at.After(now) {
				continue
			}
			message := strings.TrimSpace(line[i+len(" kernel:"):])
			if strings.HasPrefix(message, "[") {
				// Traditional syslog may retain the bracketed kernel uptime.
				if end := strings.IndexByte(message, ']'); end >= 0 {
					if _, err := strconv.ParseFloat(strings.TrimSpace(message[1:end]), 64); err == nil {
						message = strings.TrimSpace(message[end+1:])
					}
				}
			}
			event := match(message)
			if event.key == "" || (source != 0 && firstSource[line]) {
				continue
			}
			if source == 0 && len(log.data) > 1 {
				firstSource[line] = true
			}
			group := groups[event.key]
			if group == nil {
				if len(groups) == edgeproto.MaxSecurityItems {
					secFaultIssue(&out, secDetail("truncated", out.Source), true)
					continue
				}
				group = &secFaultKernelGroup{}
				groups[event.key] = group
			}
			duplicate := false
			if event.pid != "" {
				if group.lastRecord == nil {
					group.lastRecord = make(map[string]secFaultOOMRecord)
				}
				last := group.lastRecord[event.pid]
				// The kernel commonly emits a selection and a kill line for the same victim.
				if delta := at.Sub(last.at); last.stage != 0 && last.stage != event.oomStage &&
					-2*time.Second <= delta && delta <= 2*time.Second {
					duplicate = true
					delete(group.lastRecord, event.pid)
				} else {
					group.lastRecord[event.pid] = secFaultOOMRecord{at, event.oomStage}
				}
			}
			if !duplicate {
				group.count++
			}
			if at.After(group.latest) {
				group.latest = at
			}
			evidence := secFaultSecret.ReplaceAllString(line, "$1$2***")
			group.evidence = append(group.evidence, secFaultKernelEvidence{at, secText(evidence, edgeproto.MaxSecurityText)})
			slices.SortStableFunc(group.evidence, func(a, b secFaultKernelEvidence) int { return a.at.Compare(b.at) })
			if len(group.evidence) > 3 {
				copy(group.evidence, group.evidence[1:])
				group.evidence = group.evidence[:3]
			}
		}
	}
	for key, group := range groups {
		evidence := make([]string, 0, len(group.evidence))
		for _, record := range group.evidence {
			evidence = append(evidence, record.line)
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: key, Summary: key + ": " + strconv.Itoa(group.count), Evidence: evidence,
			Attrs: map[string]string{"count": strconv.Itoa(group.count), "latest": group.latest.UTC().Format(time.RFC3339)},
		})
	}
	return out
}

var (
	secFaultOOMKilled = regexp.MustCompile("(?i)(?:^|[[:space:]])(?:out of memory|memory cgroup out of memory):[[:space:]]+kill(?:ed)? process[[:space:]]+([0-9]+)[[:space:]]+\\(([^)]+)\\)")
	secFaultHungTask  = regexp.MustCompile("(?i)\\btask[[:space:]]+(.+?)(?::[0-9]+)?[[:space:]]+(?:blocked for more than\\b|hung\\b)")
	secFaultIODev     = regexp.MustCompile("(?i)\\bdev(?:ice)?[[:space:]]+([a-z0-9_/-][a-z0-9_.:/-]*)")
	secFaultIOParen   = regexp.MustCompile("\\(([a-zA-Z/][a-zA-Z0-9_.:/-]*)\\)")
	secFaultIOBracket = regexp.MustCompile("\\[([a-zA-Z][a-zA-Z0-9_.:/-]*)\\]")
)

func secOOMKill(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secFaultKernelCheck(ctx, env, func(message string) secFaultKernelEvent {
		if fields := secFaultOOMKilled.FindStringSubmatch(message); fields != nil {
			return secFaultKernelEvent{key: fields[2], pid: fields[1], oomStage: 2}
		}
		if data, found := strings.CutPrefix(message, "oom-kill:"); found {
			event := secFaultKernelEvent{oomStage: 1}
			for part := range strings.SplitSeq(data, ",") {
				key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
				switch key {
				case "task":
					event.key = value
				case "pid":
					if _, err := strconv.ParseUint(value, 10, 64); err == nil {
						event.pid = value
					}
				}
			}
			return event
		}
		return secFaultKernelEvent{}
	})
}

func secDiskIOErrors(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secFaultKernelCheck(ctx, env, func(message string) secFaultKernelEvent {
		lower := strings.ToLower(message)
		if !strings.Contains(lower, "i/o error") && !strings.Contains(lower, "ext4-fs error") &&
			!strings.Contains(lower, "medium error") {
			return secFaultKernelEvent{}
		}
		for _, pattern := range []*regexp.Regexp{secFaultIODev, secFaultIOParen, secFaultIOBracket} {
			if fields := pattern.FindStringSubmatch(message); fields != nil {
				return secFaultKernelEvent{key: strings.TrimSuffix(strings.TrimPrefix(fields[1], "/dev/"), ":")}
			}
		}
		return secFaultKernelEvent{}
	})
}

func secHungTasks(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secFaultKernelCheck(ctx, env, func(message string) secFaultKernelEvent {
		if fields := secFaultHungTask.FindStringSubmatch(message); fields != nil {
			return secFaultKernelEvent{key: fields[1]}
		}
		return secFaultKernelEvent{}
	})
}

package edge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

type secFaultKernelLog struct {
	data  []byte
	check edgeproto.SecurityCheck
}

func secFaultKernelLogs(ctx context.Context, env *secEnv) secFaultKernelLog {
	return secCached(env, "fault.kernel_log", func() secFaultKernelLog {
		const source = "journalctl"
		start := secFaultNow(env).Add(-24 * time.Hour)
		data, err := secFaultRun(ctx, env, []string{
			source, "--no-pager", "-o", "short-iso", "_TRANSPORT=kernel",
			"--since", start.Format("2006-01-02 15:04:05"),
		})
		if secFaultCommandMissing(err) {
			return secFaultKernelLog{}
		}

		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
		denied := bytes.Contains(data, []byte("insufficient permissions")) ||
			bytes.Contains(data, []byte("Insufficient permissions"))
		switch {
		case denied:
			out.State, out.Detail = edgeproto.SecurityFailed, secDetail("permission_denied", "journal")
		case errors.Is(err, errSecOutputLimit):
			secFaultIssue(&out, secDetail("truncated", source), true)
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			out.State, out.Detail = edgeproto.SecurityFailed, "timeout"
		case err != nil:
			out.State, out.Detail = edgeproto.SecurityFailed, secDetail("permission_denied", "journal")
		case bytes.Contains(data, []byte("No journal files")) || bytes.Contains(data, []byte("no journal files")):
			return secFaultKernelLog{}
		}
		if out.State == edgeproto.SecurityFailed {
			data = nil
		}
		return secFaultKernelLog{data: data, check: out}
	})
}

func secFaultKernelFiles(ctx context.Context, env *secEnv, visit func(int, string)) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK}
	var sources []string
	for source, filename := range []string{"/var/log/kern.log", "/var/log/messages"} {
		if ctx.Err() != nil {
			break
		}
		f, size, err := secOpenRegular(env.path(filename))
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				secFaultIssue(&out, secFaultError(err, filename), false)
			}
			continue
		}
		const limit = 8 << 20
		start := max(size-limit, 0)
		_, err = secFaultLines(io.NewSectionReader(f, start, size-start), limit+1, func(number int, line string) bool {
			if ctx.Err() != nil {
				return false
			}
			// The first line after seeking may be missing its timestamp.
			if start == 0 || number > 1 {
				visit(source, line)
			}
			return true
		})
		f.Close()
		if err != nil {
			secFaultIssue(&out, secFaultError(err, filename), false)
			continue
		}
		sources = append(sources, filename)
		if start > 0 {
			secFaultIssue(&out, secDetail("truncated", filename), true)
		}
	}
	out.Source = strings.Join(sources, ", ")
	if len(sources) == 0 {
		if out.State == edgeproto.SecurityOK {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_kernel_log"
		} else {
			out.State = edgeproto.SecurityFailed
		}
	}
	return out
}

type secFaultKernelEvent struct {
	key, pid     string
	evidenceOnly bool
}

type secFaultKernelGroup struct {
	count    int
	latest   time.Time
	evidence []secFaultKernelEvidence
}

type secFaultKernelEvidence struct {
	at   time.Time
	line string
}

func secFaultKernelCheck(ctx context.Context, env *secEnv, match func(string) secFaultKernelEvent) edgeproto.SecurityCheck {
	log := secFaultKernelLogs(ctx, env)
	out := log.check
	now := secFaultNow(env)
	start := now.Add(-24 * time.Hour)
	groups := make(map[string]*secFaultKernelGroup)
	firstSource := make(map[[sha256.Size]byte]struct{})
	pending := make(map[string][]secFaultKernelEvidence)
	groupsFull := false
	visit := func(source int, line string) {
		i := strings.Index(line, " kernel:")
		if i < 0 {
			return
		}
		at := secAuthTime(line, now)
		if at.Before(start) || at.After(now) {
			return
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
		if event.key == "" && !event.evidenceOnly {
			return
		}
		if source >= 0 {
			hash := sha256.Sum256([]byte(line))
			if _, duplicate := firstSource[hash]; source > 0 && duplicate {
				return
			}
			if source == 0 {
				firstSource[hash] = struct{}{}
			}
		}
		evidence := secFaultKernelEvidence{at, secText(secRedact(line), edgeproto.MaxSecurityText)}
		if event.evidenceOnly {
			rows := pending[event.pid]
			if len(rows) == 0 && len(pending) == edgeproto.MaxSecurityItems {
				return
			}
			if len(rows) == 2 {
				rows[0], rows[1] = rows[1], evidence
			} else {
				pending[event.pid] = append(rows, evidence)
			}
			return
		}
		key := event.key
		group := groups[key]
		if group == nil {
			if len(groups) == edgeproto.MaxSecurityItems {
				groupsFull = true
				return
			}
			group = &secFaultKernelGroup{}
			groups[key] = group
		}
		group.count++
		if at.After(group.latest) {
			group.latest = at
		}
		for _, record := range pending[event.pid] {
			if delta := at.Sub(record.at); 0 <= delta && delta <= 2*time.Second {
				group.evidence = append(group.evidence, record)
			}
		}
		delete(pending, event.pid)
		group.evidence = append(group.evidence, evidence)
		slices.SortStableFunc(group.evidence, func(a, b secFaultKernelEvidence) int { return a.at.Compare(b.at) })
		if len(group.evidence) > 3 {
			copy(group.evidence, group.evidence[len(group.evidence)-3:])
			clear(group.evidence[3:])
			group.evidence = group.evidence[:3]
		}
	}

	if out.State == "" {
		out = secFaultKernelFiles(ctx, env, visit)
	} else if len(log.data) != 0 {
		secFaultLines(bytes.NewReader(log.data), int64(len(log.data))+1, func(_ int, line string) bool {
			if ctx.Err() != nil {
				return false
			}
			visit(-1, line)
			return true
		})
	}
	if groupsFull {
		secFaultIssue(&out, secDetail("truncated", out.Source), true)
	}
	for key, group := range groups {
		evidence := make([]string, 0, len(group.evidence))
		for _, record := range group.evidence {
			evidence = append(evidence, record.line)
		}
		count := strconv.Itoa(group.count)
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: key, Summary: secText(secRedact(key)+": "+count, edgeproto.MaxSecurityText), Evidence: evidence,
			Attrs: map[string]string{"count": count, "latest": group.latest.UTC().Format(time.RFC3339)},
		})
	}
	return out
}

var (
	secFaultOOMKilled    = regexp.MustCompile("(?i)^(?:(?:out of memory|memory cgroup out of memory):[[:space:]]+)?killed process[[:space:]]+([0-9]+)[[:space:]]+\\(([^)]+)\\)")
	secFaultOOMCandidate = regexp.MustCompile("(?i)^(?:out of memory|memory cgroup out of memory):[[:space:]]+kill process[[:space:]]+([0-9]+)\\b")
	secFaultHungTask     = regexp.MustCompile("(?i)\\btask[[:space:]]+(.+?)(?::[0-9]+)?[[:space:]]+(?:blocked for more than\\b|hung\\b)")
	secFaultIODev        = regexp.MustCompile("(?i)\\bdev(?:ice)?[[:space:]]+([a-z0-9_/-][a-z0-9_.:/-]*)")
	secFaultIOParen      = regexp.MustCompile("\\(([a-zA-Z/][a-zA-Z0-9_.:/-]*)\\)")
	secFaultIOBracket    = regexp.MustCompile("\\[([a-zA-Z][a-zA-Z0-9_.:/-]*)\\]")
)

func secOOMKill(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secFaultKernelCheck(ctx, env, func(message string) secFaultKernelEvent {
		if fields := secFaultOOMKilled.FindStringSubmatch(message); fields != nil {
			return secFaultKernelEvent{key: fields[2], pid: fields[1]}
		}
		if fields := secFaultOOMCandidate.FindStringSubmatch(message); fields != nil {
			return secFaultKernelEvent{pid: fields[1], evidenceOnly: true}
		}
		if data, found := strings.CutPrefix(message, "oom-kill:"); found {
			for part := range strings.SplitSeq(data, ",") {
				key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
				if key == "pid" {
					if _, err := strconv.ParseUint(value, 10, 64); err == nil {
						return secFaultKernelEvent{pid: value, evidenceOnly: true}
					}
				}
			}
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

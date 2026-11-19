package edge

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"path"
	"regexp"
	"strings"

	"picus/internal/edgeproto"
)

func secFaultRun(ctx context.Context, env *secEnv, args []string) ([]byte, error) {
	if env.run == nil {
		return nil, exec.ErrNotFound
	}
	// Keep the command deadline visible to callers of the runner.
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := env.run(ctx, args)
	if ctx.Err() != nil {
		return data, ctx.Err()
	}
	return data, err
}

func secFaultCommandMissing(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

func secFaultCommandDenied(err error, lower string) bool {
	return errors.Is(err, fs.ErrPermission) || strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "operation not permitted") || strings.Contains(lower, "access denied") ||
		strings.Contains(lower, "must be root")
}

func secFaultNoSystemd(lower string) bool {
	return strings.Contains(lower, "not been booted with systemd") ||
		strings.Contains(lower, "failed to connect to bus: no such file") ||
		strings.Contains(lower, "failed to connect to bus: host is down") ||
		strings.Contains(lower, "failed to connect to bus: no medium found")
}

func secFaultCommandDetail(err error, source, output string) string {
	if secFaultCommandDenied(err, output) {
		return secDetail("permission_denied", source)
	}
	return secFaultError(err, source)
}

func secClockUnsynchronized(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	var failure edgeproto.SecurityCheck
	for _, args := range [][]string{
		{"timedatectl", "show", "-p", "NTPSynchronized", "--value"},
		{"chronyc", "tracking"},
		{"ntpq", "-pn"},
	} {
		source := args[0]
		data, err := secFaultRun(ctx, env, args)
		output := strings.TrimSpace(string(data))
		lower := strings.ToLower(output)
		if secFaultCommandMissing(err) || (source == "timedatectl" && secFaultNoSystemd(lower)) ||
			(source == "chronyc" && strings.Contains(lower, "cannot talk to daemon")) ||
			(source == "ntpq" && strings.Contains(lower, "connection refused")) {
			continue
		}
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
		if errors.Is(err, errSecOutputLimit) {
			secFaultIssue(&out, secDetail("truncated", source), true)
			return out
		}
		if err != nil {
			failure = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Source: source, Detail: secFaultCommandDetail(err, source, lower)}
			continue
		}
		status := ""
		switch source {
		case "timedatectl":
			if output == "yes" {
				return out
			}
			if output == "no" {
				status = "NTPSynchronized=no"
			}
		case "chronyc":
			for line := range strings.SplitSeq(output, "\n") {
				key, value, found := strings.Cut(line, ":")
				if found && strings.TrimSpace(key) == "Leap status" {
					if strings.TrimSpace(value) == "Normal" {
						return out
					}
					if strings.TrimSpace(value) != "" {
						status = "Leap status: " + secFaultSecret.ReplaceAllString(strings.TrimSpace(value), "$1$2***")
					}
					break
				}
			}
		case "ntpq":
			for line := range strings.SplitSeq(output, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "*") {
					return out
				}
			}
			status = "no selected peer"
		}
		if status == "" {
			failure = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Source: source, Detail: source}
			continue
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{Key: "clock", Summary: status, Attrs: map[string]string{"source": source}})
		return out
	}
	if failure.State != "" {
		return failure
	}
	return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "no_time_sync"}
}

var secFaultUnitName = regexp.MustCompile("^[A-Za-z0-9@._:-]+$")

func secSystemdUnitsFailed(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const source = "systemctl"
	data, err := secFaultRun(ctx, env, []string{source, "list-units", "--state=failed", "--no-legend", "--plain", "--no-pager"})
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	lower := strings.ToLower(string(data))
	switch {
	case secFaultCommandMissing(err), secFaultNoSystemd(lower):
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_systemd"
		return out
	case errors.Is(err, errSecOutputLimit):
		secFaultIssue(&out, secDetail("truncated", source), true)
	case err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultCommandDetail(err, source, lower)
		return out
	}
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(string(data), "\n") {
		if ctx.Err() != nil {
			break
		}
		fields := strings.Fields(strings.TrimLeft(strings.TrimSpace(line), "●"))
		if len(fields) < 4 || fields[2] != "failed" {
			continue
		}
		if !secFaultUnitName.MatchString(fields[0]) {
			secFaultIssue(&out, source, false)
			continue
		}
		if seen[fields[0]] {
			continue
		}
		unit := fields[0]
		if len(seen) == edgeproto.MaxSecurityItems {
			secFaultIssue(&out, secDetail("truncated", source), true)
			break
		}
		seen[unit] = true
		// The option terminator also protects valid units such as -.mount.
		result, err := secFaultRun(ctx, env, []string{source, "show", "-p", "Result,ExecMainStatus", "--", unit})
		item := edgeproto.SecurityItem{Key: unit, Summary: unit + " failed"}
		for row := range strings.SplitSeq(string(result), "\n") {
			row = strings.TrimSpace(row)
			if strings.HasPrefix(row, "Result=") || strings.HasPrefix(row, "ExecMainStatus=") {
				item.Evidence = append(item.Evidence, secFaultSecret.ReplaceAllString(row, "$1$2***"))
				if len(item.Evidence) == edgeproto.MaxSecurityEvidenceLines {
					break
				}
			}
		}
		if err != nil {
			truncated := errors.Is(err, errSecOutputLimit)
			detail := secFaultCommandDetail(err, source, strings.ToLower(string(result)))
			if truncated {
				detail = secDetail("truncated", source)
			}
			secFaultIssue(&out, detail, truncated)
		}
		out.Items = append(out.Items, item)
	}
	return out
}

var (
	secFaultSMARTDevice = regexp.MustCompile("^/dev/[a-z0-9/_-]+$")
	secFaultSMARTFailed = regexp.MustCompile("\\bFAILED\\b")
)

func secFaultSMARTHealth(output string) (string, bool, bool) {
	known := false
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if secFaultSMARTFailed.MatchString(line) {
			return line, true, true
		}
		switch key {
		case "SMART overall-health self-assessment test result", "SMART Health Status":
			if value == "" {
				continue
			}
			known = true
			if value != "PASSED" && !(key == "SMART Health Status" && value == "OK") {
				return line, true, true
			}
		case "Critical Warning":
			if value == "" {
				continue
			}
			known = true
			if value != "0x00" {
				return line, true, true
			}
		}
	}
	return "", false, known
}

func secDiskSMARTFailing(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const source = "smartctl"
	data, err := secFaultRun(ctx, env, []string{source, "--scan"})
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
	switch {
	case secFaultCommandMissing(err):
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_smartctl"
		return out
	case secFaultCommandDenied(err, strings.ToLower(string(data))):
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_raw_io"
		return out
	case errors.Is(err, errSecOutputLimit):
		secFaultIssue(&out, secDetail("truncated", source), true)
	case err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, source)
		return out
	}
	seen := make(map[string]bool)
	readCount, deniedCount, failedCount := 0, 0, 0
	firstFailure := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		if ctx.Err() != nil {
			break
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || !secFaultSMARTDevice.MatchString(fields[0]) {
			continue
		}
		dev := path.Clean(fields[0])
		if dev == "/dev" || seen[dev] {
			continue
		}
		if len(seen) == edgeproto.MaxSecurityItems {
			secFaultIssue(&out, secDetail("truncated", source), true)
			break
		}
		seen[dev] = true
		status, err := secFaultRun(ctx, env, []string{source, "-H", dev})
		output := string(status)
		evidence, bad, known := secFaultSMARTHealth(output)
		if bad {
			// Health failures are reported through both stdout and a nonzero exit status.
			evidence = secFaultSecret.ReplaceAllString(evidence, "$1$2***")
			out.Items = append(out.Items, edgeproto.SecurityItem{Key: dev, Summary: dev + ": " + evidence, Evidence: []string{evidence}})
		}
		if errors.Is(err, errSecOutputLimit) {
			secFaultIssue(&out, secDetail("truncated", dev), true)
		}
		if known {
			readCount++
		}
		lower := strings.ToLower(output)
		var exitErr *exec.ExitError
		switch {
		case secFaultCommandDenied(err, lower):
			deniedCount++
			if firstFailure == "" {
				firstFailure = secDetail("permission_denied", dev)
			}
		case err == nil && known:
		case bad && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled):
		case known && errors.As(err, &exitErr) && exitErr.ExitCode() > 0 && exitErr.ExitCode()&7 == 0:
		default:
			failedCount++
			if firstFailure == "" {
				firstFailure = secFaultError(err, dev)
			}
		}
	}
	switch {
	case deniedCount == 0 && failedCount == 0:
	case readCount == 0 && failedCount == 0 && !out.Truncated:
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_raw_io"
	case readCount == 0 && !out.Truncated:
		out.State, out.Detail = edgeproto.SecurityFailed, firstFailure
	default:
		secFaultIssue(&out, firstFailure, false)
	}
	return out
}

package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

func secFaultNow(env *secEnv) time.Time {
	if env.now != nil {
		return env.now()
	}
	return time.Now()
}

func secFaultRead(env *secEnv, filename string, limit int64) ([]byte, bool, error) {
	return secFaultReadPath(env.path(filename), limit)
}

func secFaultReadPath(filename string, limit int64) ([]byte, bool, error) {
	f, _, err := secOpenRegular(filename)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return data[:limit], true, err
	}
	return data, false, err
}

func secFaultReadDir(ctx context.Context, env *secEnv, dir string, remaining *int, visit func(fs.DirEntry)) (bool, error) {
	f, err := os.OpenFile(env.path(dir), os.O_RDONLY|secOpenFlags, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	for ctx.Err() == nil {
		entries, err := f.ReadDir(min(128, *remaining+1))
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if *remaining == 0 {
				return true, nil
			}
			*remaining -= 1
			visit(entry)
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, ctx.Err()
}

func secFaultError(err error, source string) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	case errors.Is(err, fs.ErrPermission):
		return secDetail("permission_denied", source)
	case errors.Is(err, fs.ErrNotExist):
		return secDetail("not_found", source)
	default:
		return source
	}
}

func secFaultIssue(out *edgeproto.SecurityCheck, detail string, truncated bool) {
	if out.State == edgeproto.SecurityOK || (truncated && !out.Truncated) {
		out.State, out.Detail = edgeproto.SecurityDegraded, detail
	}
	out.Truncated = out.Truncated || truncated
}

var secFaultSecret = regexp.MustCompile("(?i)\\b(password|passwd|secret|token)([ \\t]*[=:][ \\t]*|[ \\t]+)(?:\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|[^ \\t,;]+)")

func secFaultEvidence(filename string, line int, raw string) string {
	return fmt.Sprintf("%s:%d: %s", filename, line, secFaultSecret.ReplaceAllString(raw, "$1$2***"))
}

type secFaultMount struct {
	target, kind, options, evidence string
}

func secFaultMountRows(data []byte, filename string, truncated bool) []secFaultMount {
	text := string(data)
	if truncated {
		// A partial last record cannot establish the mount options.
		if end := strings.LastIndexByte(text, '\n'); end >= 0 {
			text = text[:end]
		} else {
			return nil
		}
	}
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	var mounts []secFaultMount
	lineNumber := 0
	for line := range strings.SplitSeq(text, "\n") {
		lineNumber++
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 {
			mounts = append(mounts, secFaultMount{
				target: unescape.Replace(fields[1]), kind: fields[2], options: fields[3],
				evidence: secFaultEvidence(filename, lineNumber, line),
			})
		}
	}
	return mounts
}

type secFaultMountTable struct {
	path      string
	rows      []secFaultMount
	truncated bool
	err       error
}

func secFaultMounts(env *secEnv) secFaultMountTable {
	return secCached(env, "fault.mounts", func() secFaultMountTable {
		var table secFaultMountTable
		for _, filename := range []string{"/proc/1/mounts", "/proc/self/mounts"} {
			data, truncated, err := secFaultRead(env, filename, 2<<20)
			if err == nil {
				return secFaultMountTable{filename, secFaultMountRows(data, filename, truncated), truncated, nil}
			}
			if table.err == nil || errors.Is(table.err, fs.ErrNotExist) {
				table.path, table.err = filename, err
			}
		}
		return table
	})
}

const secFaultFstabPath = "/etc/fstab"

func secFaultFstab(env *secEnv) secFaultMountTable {
	return secCached(env, "fault.fstab", func() secFaultMountTable {
		data, truncated, err := secFaultRead(env, secFaultFstabPath, 1<<20)
		return secFaultMountTable{secFaultFstabPath, secFaultMountRows(data, secFaultFstabPath, truncated), truncated, err}
	})
}

func secFilesystemReadOnly(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	mounts := secFaultMounts(env)
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: mounts.path}
	if mounts.err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(mounts.err, mounts.path)
		return out
	}
	fstab := secFaultFstab(env)
	if fstab.err != nil {
		secFaultIssue(&out, secFaultError(fstab.err, fstab.path), false)
		return out
	}
	if mounts.truncated {
		secFaultIssue(&out, secDetail("truncated", mounts.path), true)
	}
	if fstab.truncated {
		secFaultIssue(&out, secDetail("truncated", fstab.path), true)
	}
	configured := make(map[string]secFaultMount, len(fstab.rows))
	for _, row := range fstab.rows {
		configured[row.target] = row
	}
	for _, row := range mounts.rows {
		if ctx.Err() != nil {
			break
		}
		switch row.kind {
		case "ext2", "ext3", "ext4", "xfs", "btrfs", "jfs", "reiserfs":
		default:
			continue
		}
		config, found := configured[row.target]
		if !found || !slices.Contains(strings.Split(row.options, ","), "ro") ||
			slices.Contains(strings.Split(config.options, ","), "ro") {
			continue
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: row.target, Summary: row.target + " (" + row.kind + ", ro)", Evidence: []string{row.evidence, config.evidence},
		})
	}
	return out
}

func secFstabNotMounted(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	fstab := secFaultFstab(env)
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: fstab.path}
	switch {
	case errors.Is(fstab.err, fs.ErrNotExist):
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
		return out
	case fstab.err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(fstab.err, fstab.path)
		return out
	case fstab.truncated:
		secFaultIssue(&out, secDetail("truncated", fstab.path), true)
	}
	mounts := secFaultMounts(env)
	switch {
	case mounts.err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(mounts.err, mounts.path)
		return out
	case mounts.truncated:
		// Absence cannot be established from a prefix of the mount table.
		secFaultIssue(&out, secDetail("truncated", mounts.path), true)
		return out
	}
	mounted := make(map[string]bool, len(mounts.rows))
	for _, row := range mounts.rows {
		mounted[row.target] = true
	}
	for _, row := range fstab.rows {
		if ctx.Err() != nil {
			break
		}
		if row.kind == "swap" || slices.Contains(strings.Split(row.options, ","), "noauto") || mounted[row.target] {
			continue
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{Key: row.target, Summary: row.target, Evidence: []string{row.evidence}})
	}
	return out
}

func secFaultFollow(env *secEnv, filename string) (string, error) {
	// Resolve absolute links inside the host view, including links in parent directories.
	resolved := "/"
	pending := strings.Split(strings.TrimPrefix(filename, "/"), "/")
	for links := 0; len(pending) > 0; {
		component := pending[0]
		pending = pending[1:]
		next := path.Join(resolved, component)
		info, err := os.Lstat(env.path(next))
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			resolved = next
			continue
		}
		links++
		if links > 16 {
			return "", fs.ErrInvalid
		}
		target, err := os.Readlink(env.path(next))
		if err != nil {
			return "", err
		}
		if path.IsAbs(target) {
			resolved = "/"
			target = strings.TrimPrefix(target, "/")
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	return resolved, nil
}

func secDNSResolverMissing(_ context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const filename = "/etc/resolv.conf"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: filename}
	actual, err := secFaultFollow(env, filename)
	var data []byte
	var truncated bool
	if err == nil {
		data, truncated, err = secFaultRead(env, actual, 64<<10)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, filename)
		return out
	}
	if truncated {
		secFaultIssue(&out, secDetail("truncated", filename), true)
		return out
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		config, _, _ := strings.Cut(line, "#")
		fields := strings.Fields(config)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			return out
		}
	}
	out.Items = append(out.Items, edgeproto.SecurityItem{Key: "resolv.conf", Summary: filename + ": no nameserver"})
	return out
}

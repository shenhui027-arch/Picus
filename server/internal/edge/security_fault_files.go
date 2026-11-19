package edge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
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

func secFaultLines(input io.Reader, limit int64, visit func(int, string) bool) (bool, error) {
	bounded := &io.LimitedReader{R: input, N: limit + 1}
	reader := bufio.NewReaderSize(bounded, 4<<10)
	remaining := limit
	for number := 1; ; number++ {
		raw, err := reader.ReadSlice('\n')
		line := strings.TrimSuffix(string(raw), "\n")
		remaining -= int64(len(raw))
		// Keep the prefix of a long line and consume the rest as one record.
		for errors.Is(err, bufio.ErrBufferFull) {
			raw, err = reader.ReadSlice('\n')
			remaining -= int64(len(raw))
		}
		if remaining < 0 {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			if line != "" {
				visit(number, line)
			}
			return false, nil
		}
		if err != nil || !visit(number, line) {
			return false, err
		}
	}
}

func secFaultReadLines(filename string, limit int64, visit func(int, string) bool) (bool, error) {
	f, _, err := secOpenRegular(filename)
	if err != nil {
		return false, err
	}
	defer f.Close()
	return secFaultLines(f, limit, visit)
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

func secFaultEvidence(filename string, line int, raw string) string {
	return secText(fmt.Sprintf("%s:%d: %s", filename, line, secRedact(raw)), edgeproto.MaxSecurityText)
}

type secFaultMount struct {
	target, kind, evidence string
	ro, noauto             bool
}

func secFaultMountRows(env *secEnv, filename string, limit int64) secFaultMountTable {
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	table := secFaultMountTable{path: filename}
	table.truncated, table.err = secFaultReadLines(env.path(filename), limit, func(number int, line string) bool {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			return true
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			return true
		}
		var options []string
		var ro, noauto bool
		for option := range strings.SplitSeq(fields[3], ",") {
			switch option {
			case "ro", "rw", "noauto":
				if !slices.Contains(options, option) {
					options = append(options, option)
				}
				ro = ro || option == "ro"
				noauto = noauto || option == "noauto"
			}
		}
		fact := fields[1] + " " + fields[2]
		if len(options) != 0 {
			fact += " " + strings.Join(options, ",")
		}
		table.rows = append(table.rows, secFaultMount{
			target: unescape.Replace(fields[1]), kind: fields[2], ro: ro, noauto: noauto,
			evidence: secFaultEvidence(filename, number, fact),
		})
		return true
	})
	return table
}

type secFaultMountTable struct {
	path      string
	rows      []secFaultMount
	truncated bool
	err       error
}

func secFaultMounts(env *secEnv) secFaultMountTable {
	return secCached(env, "fault.mounts", func() secFaultMountTable {
		return secFaultMountRows(env, "/proc/1/mounts", 2<<20)
	})
}

const secFaultFstabPath = "/etc/fstab"

func secFaultFstab(env *secEnv) secFaultMountTable {
	return secCached(env, "fault.fstab", func() secFaultMountTable {
		return secFaultMountRows(env, secFaultFstabPath, 1<<20)
	})
}

func secFilesystemReadOnly(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	mounts := secFaultMounts(env)
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: mounts.path}
	if mounts.err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secDetail("permission_denied", mounts.path)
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
		if !found || !row.ro || config.ro {
			continue
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: row.target, Summary: secText(secRedact(row.target+" ("+row.kind+", ro)"), edgeproto.MaxSecurityText), Evidence: []string{row.evidence, config.evidence},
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
		out.State, out.Detail = edgeproto.SecurityFailed, secDetail("permission_denied", mounts.path)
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
		if row.kind == "swap" || row.noauto || mounted[row.target] {
			continue
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{Key: row.target, Summary: secText(secRedact(row.target), edgeproto.MaxSecurityText), Evidence: []string{row.evidence}})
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
	var truncated, found bool
	if err == nil {
		truncated, err = secFaultReadLines(env.path(actual), 64<<10, func(_ int, line string) bool {
			config, _, _ := strings.Cut(line, "#")
			fields := strings.Fields(config)
			found = len(fields) >= 2 && fields[0] == "nameserver"
			return !found
		})
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		out.State, out.Detail = edgeproto.SecurityFailed, secFaultError(err, filename)
		return out
	}
	if truncated {
		secFaultIssue(&out, secDetail("truncated", filename), true)
		return out
	}
	if found {
		return out
	}
	out.Items = append(out.Items, edgeproto.SecurityItem{Key: "resolv.conf", Summary: filename + ": no nameserver"})
	return out
}

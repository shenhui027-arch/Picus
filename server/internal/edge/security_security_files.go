package edge

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"picus/internal/edgeproto"
)

func secSecurityReadFile(ctx context.Context, env *secEnv, pathname string, limit int64) ([]byte, bool, error) {
	f, err := secSecurityOpenFile(ctx, env, pathname)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return secSecurityReadBounded(f, limit)
}

func secSecurityOpenFile(ctx context.Context, env *secEnv, pathname string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, info, err := secSecurityResolve(ctx, env, pathname)
	if err != nil {
		return nil, err
	}
	uid, _, _, _, _ := secSecurityStat(info)
	f, _, err := secOpenKeyFile(env.root, resolved, uid)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		f.Close()
		return nil, fs.ErrPermission
	}
	return f, nil
}

func secSecurityReadBounded(f *os.File, limit int64) ([]byte, bool, error) {
	// Proc and sysfs entries can have a reported size of zero.
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return data[:limit], true, err
	}
	return data, false, err
}

const secSecurityMaxLine = 4 << 10

// Keep only the first buffer of a long line, even while consuming the remainder.
func secSecurityReadLines(ctx context.Context, source io.Reader, limit int64, visit func(int, string, bool)) (int64, bool, error) {
	reader := bufio.NewReaderSize(io.LimitReader(source, limit+1), secSecurityMaxLine)
	var size int64
	for number := 1; ; number++ {
		if err := ctx.Err(); err != nil {
			return size, false, err
		}
		part, err := reader.ReadSlice('\n')
		size += int64(len(part))
		line := strings.TrimSuffix(string(part), "\n")
		long := false
		for errors.Is(err, bufio.ErrBufferFull) {
			if err := ctx.Err(); err != nil {
				return size, false, err
			}
			part, err = reader.ReadSlice('\n')
			size += int64(len(part))
			long = long || len(part) > 1 || (len(part) == 1 && part[0] != '\n')
		}
		if size > limit {
			return limit, true, nil
		}
		if err == nil || (errors.Is(err, io.EOF) && line != "") {
			visit(number, line, long)
		}
		if errors.Is(err, io.EOF) {
			return size, false, nil
		}
		if err != nil {
			return size, false, err
		}
	}
}

func secSecurityEvidence(pathname string, number int, line string) string {
	return secSecurityText(fmt.Sprintf("%s:%d: %s", pathname, number, line))
}

func secSecurityText(s string) string {
	text := secText(s, edgeproto.MaxSecurityText)
	if len(s) > edgeproto.MaxSecurityText {
		// A short prefix must not keep a larger source string alive.
		return strings.Clone(text)
	}
	return text
}

func secSecurityReadDir(ctx context.Context, env *secEnv, dirname string, limit int) ([]os.DirEntry, bool, error) {
	f, err := secSecurityOpenDir(ctx, env, dirname)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	entries, err := f.ReadDir(limit + 1)
	truncated := len(entries) > limit
	entries = entries[:min(len(entries), limit)]
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return entries, truncated, err
}

func secSecurityOpenDir(ctx context.Context, env *secEnv, dirname string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := env.path(dirname)
	before, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fs.ErrNotExist
	}
	f, err := os.OpenFile(name, os.O_RDONLY|secOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !after.IsDir() || !os.SameFile(before, after) {
		f.Close()
		return nil, fs.ErrPermission
	}
	return f, nil
}

func secSecurityError(err error, pathname string) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return secDetail("permission_denied", pathname)
}

func secSecurityProblem(out *edgeproto.SecurityCheck, detail string, truncated bool) {
	out.State = edgeproto.SecurityDegraded
	if out.Detail == "" || (truncated && !out.Truncated) || detail == "timeout" {
		out.Detail = detail
	}
	out.Truncated = out.Truncated || truncated
}

func secSecurityHash(s string) string {
	hash := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", hash[:8])
}

// Resolve aliases inside the scanned host, including absolute usrmerge links.
func secSecurityResolve(ctx context.Context, env *secEnv, pathname string) (string, os.FileInfo, error) {
	for range 40 {
		resolved := "/"
		pending := strings.Split(strings.TrimPrefix(path.Clean(pathname), "/"), "/")
		for i, component := range pending {
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			name := path.Join(resolved, component)
			info, err := os.Lstat(env.path(name))
			if err != nil {
				return "", nil, err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(env.path(name))
				if err != nil {
					return "", nil, err
				}
				if !path.IsAbs(target) {
					target = path.Join(resolved, target)
				}
				pathname = path.Join(target, strings.Join(pending[i+1:], "/"))
				break
			}
			if i == len(pending)-1 {
				return name, info, nil
			}
			resolved = name
		}
	}
	return "", nil, fs.ErrPermission
}

func secSensitiveFilePermissions(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "/etc"}
	checked := false
	for _, file := range []struct {
		name string
		mask fs.FileMode
	}{
		{"/etc/passwd", 0002}, {"/etc/group", 0002}, {"/etc/shadow", 0006},
		{"/etc/gshadow", 0006}, {"/etc/sudoers", 0002}, {"/etc/ssh/sshd_config", 0002},
	} {
		_, info, err := secSecurityResolve(ctx, env, file.name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, file.name), false)
			continue
		}
		uid, gid, mode, _, supported := secSecurityStat(info)
		if !supported {
			return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "unsupported_os", Source: out.Source}
		}
		checked = true
		if uid != 0 || info.Mode()&file.mask != 0 {
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key: file.name, Summary: fmt.Sprintf("%s %04o %d:%d", file.name, mode, uid, gid),
			})
		}
	}
	if !checked && out.State == edgeproto.SecurityDegraded {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secWorldWritableSystemFiles(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	dirs := []string{"/etc", "/usr/bin", "/usr/sbin", "/bin", "/sbin", "/usr/lib/systemd/system", "/etc/systemd/system"}
	return secSecurityWalkPermissions(ctx, env, dirs, 6, 100000, false)
}

func secSUIDFilesNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	dirs := []string{"/usr/bin", "/usr/sbin", "/bin", "/sbin", "/usr/local/bin", "/usr/local/sbin", "/usr/lib", "/usr/lib64", "/usr/libexec", "/tmp", "/var/tmp", "/dev/shm"}
	return secSecurityWalkPermissions(ctx, env, dirs, 32, 300000, true)
}

func secSecurityWalkPermissions(ctx context.Context, env *secEnv, dirs []string, maxDepth, remaining int, suid bool) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: strings.Join(dirs, ", ")}
	roots := make(map[string]bool, len(dirs))
	for _, dirname := range dirs {
		if suid {
			resolved, info, err := secSecurityResolve(ctx, env, dirname)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				secSecurityProblem(&out, secSecurityError(err, dirname), false)
				continue
			}
			if !info.IsDir() {
				continue
			}
			// Keep the temporary origin even when it aliases another root.
			roots[resolved] = roots[resolved] || dirname == "/tmp" || dirname == "/var/tmp" || dirname == "/dev/shm"
		} else {
			roots[dirname] = false
		}
	}

	checked := false
	var walk func(string, fs.FileInfo, int, uint64, bool)
	walk = func(name string, info fs.FileInfo, depth int, device uint64, temporary bool) {
		if ctx.Err() != nil {
			return
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 {
			return
		}
		if suid {
			uid, gid, perms, dev, supported := secSecurityStat(info)
			if !supported || dev != device {
				return
			}
			if mode.IsRegular() && mode&(fs.ModeSetuid|fs.ModeSetgid) != 0 {
				item := edgeproto.SecurityItem{
					Key: name, Summary: fmt.Sprintf("%s %04o %d:%d", name, perms, uid, gid),
					Fingerprint: fmt.Sprintf("%d:%d:%04o", uid, gid, perms),
				}
				if temporary {
					item.Attrs = map[string]string{"temp": "true"}
				}
				out.Items = append(out.Items, item)
			}
		} else if mode.Perm()&0002 != 0 && (mode.IsRegular() || (mode.IsDir() && mode&fs.ModeSticky == 0)) {
			out.Items = append(out.Items, edgeproto.SecurityItem{Key: name, Summary: fmt.Sprintf("%s %04o", name, mode.Perm())})
		}
		if !mode.IsDir() || depth >= maxDepth {
			return
		}
		f, err := secSecurityOpenDir(ctx, env, name)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				secSecurityProblem(&out, secSecurityError(err, name), false)
			}
			return
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) {
			secSecurityProblem(&out, secDetail("permission_denied", name), false)
			return
		}
		checked = true
		for ctx.Err() == nil {
			entries, readErr := f.ReadDir(min(128, remaining+1))
			for _, entry := range entries {
				if ctx.Err() != nil {
					return
				}
				child := path.Join(name, entry.Name())
				if remaining == 0 {
					secSecurityProblem(&out, secDetail("truncated", name), true)
					return
				}
				remaining--
				if _, separateRoot := roots[child]; separateRoot || entry.Type()&fs.ModeSymlink != 0 {
					continue
				}
				childInfo, err := entry.Info()
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						secSecurityProblem(&out, secSecurityError(err, child), false)
					}
					continue
				}
				walk(child, childInfo, depth+1, device, temporary)
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					secSecurityProblem(&out, secSecurityError(readErr, name), false)
				}
				break
			}
		}
	}

	ordered := make([]string, 0, len(roots))
	for dirname := range roots {
		ordered = append(ordered, dirname)
	}
	slices.Sort(ordered)
	for _, dirname := range ordered {
		if ctx.Err() != nil {
			break
		}
		if remaining == 0 {
			secSecurityProblem(&out, secDetail("truncated", dirname), true)
			break
		}
		info, err := os.Lstat(env.path(dirname))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, dirname), false)
			continue
		}
		if !info.IsDir() {
			continue
		}
		_, _, _, device, supported := secSecurityStat(info)
		if suid && !supported {
			return edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "unsupported_os", Source: out.Source}
		}
		remaining--
		walk(dirname, info, 0, device, roots[dirname])
	}
	if !checked && len(out.Items) == 0 && !out.Truncated && out.State == edgeproto.SecurityDegraded {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

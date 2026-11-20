//go:build linux

package edge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

func openDirNoSymlinks(dir string) (int, error) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{
		Flags:   flags,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
	})
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.E2BIG) {
		fd, err = unix.Open("/", flags, 0)
		for _, component := range strings.Split(strings.TrimPrefix(dir, "/"), "/") {
			if err != nil || component == "" {
				break
			}
			next, openErr := unix.Openat(fd, component, flags|unix.O_NOFOLLOW, 0)
			unix.Close(fd)
			fd, err = next, openErr
		}
	}
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		return -1, fmt.Errorf("%w: %s: %v", errUnsafePath, dir, err)
	}
	return fd, err
}

func replaceManaged(file, content string) (replaced, error) {
	var r replaced
	dir, base := path.Dir(file), path.Base(file)
	dfd, err := openDirNoSymlinks(dir)
	if err != nil {
		return r, err
	}
	defer unix.Close(dfd)

	var st unix.Stat_t
	switch err := unix.Fstatat(dfd, base, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if st.Mode&unix.S_IFMT != unix.S_IFREG {
			return r, fmt.Errorf("%w: %s 不是普通文件", errUnsafePath, file)
		}
		r.existed = true
	case errors.Is(err, unix.ENOENT):
	default:
		return r, err
	}
	if r.existed {
		fd, err := unix.Openat(dfd, base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
		switch {
		case errors.Is(err, unix.ELOOP):
			return r, fmt.Errorf("%w: %s: %v", errUnsafePath, file, err)
		case errors.Is(err, unix.EACCES):
			// Directory write permission suffices for replacing the file.
		case err != nil:
			return r, err
		default:
			f := os.NewFile(uintptr(fd), file)
			err := unix.Fstat(fd, &st)
			if err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
				f.Close()
				if err != nil {
					return r, err
				}
				return r, fmt.Errorf("%w: %s 不是普通文件", errUnsafePath, file)
			}
			old, err := io.ReadAll(io.LimitReader(f, edgeproto.ManagedMaxContent+1))
			f.Close()
			if err != nil && !errors.Is(err, unix.EACCES) {
				return r, err
			}
			if err == nil && len(old) <= edgeproto.ManagedMaxContent {
				if string(old) == content {
					r.unchanged = true
					return r, nil
				}
				sum := sha256.Sum256(old)
				r.previousSHA256 = hex.EncodeToString(sum[:])
			}
		}
	}

	tmp := tempName(base)
	fd, err := unix.Openat(dfd, tmp, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err != nil {
		return r, err
	}
	f := os.NewFile(uintptr(fd), tmp)
	removeTemp := true
	defer func() {
		if f != nil {
			f.Close()
		}
		if removeTemp {
			_ = unix.Unlinkat(dfd, tmp, 0)
		}
	}()
	if r.existed {
		_ = unix.Fchown(fd, -1, int(st.Gid))
		if err := unix.Fchmod(fd, st.Mode&0o7777); err != nil {
			return r, err
		}
	}
	if _, err := f.WriteString(content); err != nil {
		return r, err
	}
	if err := f.Sync(); err != nil {
		return r, err
	}
	err = f.Close()
	f = nil
	if err != nil {
		return r, err
	}

	previous := base + edgeproto.ManagedPreviousSuffix
	if !r.existed {
		if err := unix.Renameat(dfd, tmp, dfd, base); err != nil {
			return r, err
		}
		removeTemp = false
	} else {
		err = unix.Renameat2(dfd, tmp, dfd, base, unix.RENAME_EXCHANGE)
		switch {
		case err == nil:
			// tmp now holds the old inode. Keep it if putting it back also fails.
			removeTemp = false
			if err := unix.Renameat(dfd, tmp, dfd, previous); err != nil {
				if undoErr := unix.Renameat(dfd, tmp, dfd, base); undoErr != nil {
					return r, errors.Join(err, fmt.Errorf("恢复原文件失败，原文件留在 %s：%w", path.Join(dir, tmp), undoErr))
				}
				return r, errors.Join(err, unix.Fsync(dfd))
			}
		case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP):
			// The file is absent between these renames. Prometheus and Alertmanager read it on reload.
			if err := unix.Renameat(dfd, base, dfd, previous); err != nil {
				return r, err
			}
			err = unix.Renameat(dfd, tmp, dfd, base)
			removeTemp = err != nil
		default:
			return r, err
		}
	}
	if err == nil {
		err = unix.Fsync(dfd)
	}
	if err != nil {
		var undoErr error
		if r.existed {
			undoErr = unix.Renameat(dfd, previous, dfd, base)
		} else {
			undoErr = unix.Unlinkat(dfd, base, 0)
		}
		if undoErr != nil {
			return r, errors.Join(err, fmt.Errorf("恢复写入前的文件状态失败：%w", undoErr))
		}
		return r, errors.Join(err, unix.Fsync(dfd))
	}
	return r, nil
}

func restoreManaged(file string, r replaced) error {
	if r.unchanged {
		return nil
	}
	dfd, err := openDirNoSymlinks(path.Dir(file))
	if err != nil {
		return err
	}
	defer unix.Close(dfd)

	base := path.Base(file)
	if r.existed {
		err = unix.Renameat(dfd, base+edgeproto.ManagedPreviousSuffix, dfd, base)
	} else {
		err = unix.Unlinkat(dfd, base, 0)
	}
	if err != nil {
		return err
	}
	return unix.Fsync(dfd)
}

func managedState(file string) (reason, detail string) {
	dir := path.Dir(file)
	dfd, err := openDirNoSymlinks(dir)
	if err != nil {
		switch {
		case errReason(err) == edgeproto.FileReasonNotFound:
			return edgeproto.ReasonMissingDependency, "目录不存在：" + dir
		case errors.Is(err, errUnsafePath):
			return edgeproto.ReasonPermissionDenied, "路径含符号链接或非目录项：" + dir
		default:
			return edgeproto.ReasonPermissionDenied, err.Error()
		}
	}
	defer unix.Close(dfd)
	if err := unix.Faccessat(dfd, ".", unix.W_OK|unix.X_OK, 0); err != nil {
		return edgeproto.ReasonPermissionDenied, "picus-edge 不能写 " + dir
	}
	base := path.Base(file)
	var st unix.Stat_t
	switch err := unix.Fstatat(dfd, base, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, unix.ENOENT):
		detail := "文件不存在：" + file
		if base == edgeproto.ManagedRulesFile {
			// Rules may create this file. The caller can still require it for Alertmanager.
			return "", detail
		}
		return edgeproto.ReasonMissingDependency, detail
	case err != nil:
		return edgeproto.ReasonPermissionDenied, err.Error()
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return edgeproto.ReasonPermissionDenied, "文件不是普通文件或是符号链接：" + file
	}
	return "", ""
}

package edge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func syncChangeDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func openChangeDir(path string, trusted bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("invalid directory")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if name == "" {
			continue
		}
		next, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
		if trusted {
			var stat unix.Stat_t
			if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != 0 || stat.Mode&0022 != 0 {
				unix.Close(fd)
				return nil, errors.New("untrusted package directory")
			}
		}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openChangeFile(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name))
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("not a regular file")
	}
	return f, nil
}

func changeFileOwner(f *os.File) (uid, gid int, err error) {
	var stat unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &stat); err != nil {
		return 0, 0, err
	}
	return int(stat.Uid), int(stat.Gid), nil
}

func changeDiskFree(dir string) int64 {
	var info unix.Statfs_t
	if dir == "" || unix.Statfs(dir, &info) != nil {
		return 0
	}
	return int64(info.Bavail) * int64(info.Bsize)
}

func lockChangeDir(dir *os.File) error {
	return unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func isChangeLockBusy(err error) bool { return errors.Is(err, unix.EWOULDBLOCK) }

func packageManagerBusy(manager string) bool {
	var locks []string
	if manager == "apt" {
		locks = []string{"/var/lib/dpkg/lock-frontend", "/var/lib/dpkg/lock"}
	} else {
		locks = []string{"/var/lib/rpm/.rpm.lock", "/usr/lib/sysimage/rpm/.rpm.lock"}
	}
	for _, path := range locks {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return true
		}
		l := unix.Flock_t{Type: unix.F_RDLCK, Whence: io.SeekStart}
		err = unix.FcntlFlock(f.Fd(), unix.F_GETLK, &l)
		f.Close()
		if err != nil || l.Type != unix.F_UNLCK {
			return true
		}
	}
	return false
}

// replaceChangeFile keeps the parent descriptor open throughout the update. Rechecking the
// opened inode before rename also detects a replacement made while the temporary was written.
func replaceChangeFile(dir, original *os.File, content []byte, expected string, mode uint32, uid, gid int) error {
	dirFD := int(dir.Fd())
	random, err := changeRandomID(".picus-")
	if err != nil {
		return err
	}
	fd, err := unix.Openat(dirFD, random, unix.O_WRONLY|unix.O_CLOEXEC|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dirFD, random, 0)
	temp := os.NewFile(uintptr(fd), random)
	defer temp.Close()
	if _, err := temp.Write(content); err != nil {
		return err
	}
	if err := unix.Fchown(fd, uid, gid); err != nil {
		return err
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		return err
	}
	if err := preserveChangeLabel(int(original.Fd()), fd); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	currentContent, err := readChangeConfig(original)
	if err != nil || digestChangeBytes(currentContent) != expected {
		return errors.New("configuration changed before rename")
	}
	base := filepath.Base(original.Name())
	var before, current unix.Stat_t
	if err := unix.Fstat(int(original.Fd()), &before); err != nil {
		return err
	}
	if err := unix.Fstatat(dirFD, base, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if current.Dev != before.Dev || current.Ino != before.Ino {
		return errors.New("configuration changed before rename")
	}
	if err := unix.Renameat(dirFD, random, dirFD, base); err != nil {
		return err
	}
	return dir.Sync()
}

const selinuxLabel = "security.selinux"

// The xattr calls, replaced in tests: no test host has a mount that labels every file alike.
var (
	changeGetxattr = unix.Fgetxattr
	changeSetxattr = unix.Fsetxattr
)

// readChangeLabel returns a file's SELinux label, nil when its file system keeps none.
func readChangeLabel(fd int) ([]byte, error) {
	n, err := changeGetxattr(fd, selinuxLabel, nil)
	switch {
	case errors.Is(err, unix.ENODATA), errors.Is(err, unix.ENOTSUP):
		return nil, nil
	case err != nil:
		return nil, err
	case n > 64<<10:
		return nil, fmt.Errorf("SELinux label is too large: %d", n)
	}
	label := make([]byte, n)
	n, err = changeGetxattr(fd, selinuxLabel, label)
	if err != nil {
		return nil, err
	}
	return label[:n], nil
}

func preserveChangeLabel(original, target int) error {
	label, err := readChangeLabel(original)
	if err != nil || label == nil {
		return err
	}
	err = changeSetxattr(target, selinuxLabel, label, 0)
	if errors.Is(err, unix.ENOTSUP) {
		// A mount with one SELinux context for all its files (context= on NFS or tmpfs, a container's
		// overlay) reports that label but refuses to set any: the new file carries it already.
		if current, readErr := readChangeLabel(target); readErr == nil &&
			bytes.Equal(bytes.TrimRight(current, "\x00"), bytes.TrimRight(label, "\x00")) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("set SELinux label: %w", err)
	}
	return nil
}

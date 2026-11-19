//go:build linux

package edge

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// A user can replace a checked file with a pipe between stat and open.
const secOpenFlags = unix.O_NONBLOCK | unix.O_NOCTTY

func secOpenKeyFile(root, filename string, uid uint32) (*os.File, int64, error) {
	const dirFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	if root == "" {
		root = "/"
	}
	dir, err := unix.Open(root, dirFlags, 0)
	if err != nil {
		return nil, 0, err
	}
	if parent := strings.Trim(path.Dir(filename), "/"); parent != "" {
		// Pin each parent so a rename cannot redirect the privileged open through a symlink.
		for component := range strings.SplitSeq(parent, "/") {
			next, err := unix.Openat(dir, component, dirFlags|unix.O_NOFOLLOW, 0)
			unix.Close(dir)
			if err != nil {
				if err == unix.ENOTDIR || err == unix.ELOOP {
					err = fs.ErrNotExist
				}
				return nil, 0, err
			}
			dir = next
		}
	}
	defer unix.Close(dir)

	name := path.Base(filename)
	valid := func(st *unix.Stat_t) bool {
		return st.Mode&unix.S_IFMT == unix.S_IFREG && (st.Uid == uid || (st.Uid == 0 && st.Nlink == 1))
	}
	var before unix.Stat_t
	// lstat relative to the pinned directory, then verify the file actually opened.
	if err := unix.Fstatat(dir, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, 0, err
	}
	if !valid(&before) {
		return nil, 0, fs.ErrPermission
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|secOpenFlags|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, 0, err
	}
	var opened unix.Stat_t
	if err := unix.Fstat(fd, &opened); err != nil {
		unix.Close(fd)
		return nil, 0, err
	}
	if before.Dev != opened.Dev || before.Ino != opened.Ino || !valid(&opened) {
		unix.Close(fd)
		return nil, 0, fs.ErrPermission
	}
	return os.NewFile(uintptr(fd), filename), opened.Size, nil
}

type secCommandOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (w *secCommandOutput) Write(p []byte) (int, error) {
	const limit = 16 << 20
	n := min(len(p), limit-w.buf.Len())
	w.buf.Write(p[:n])
	w.truncated = w.truncated || n < len(p)
	return len(p), nil
}

func machineSecEnv() *secEnv {
	var root string
	_, err := os.Stat("/proc/1/root/etc")
	if err == nil {
		root = "/proc/1/root"
	}
	return &secEnv{
		root:         root,
		proc:         "/proc",
		rootFallback: errors.Is(err, os.ErrPermission),
		now:          time.Now,
		run: func(ctx context.Context, argv []string) ([]byte, error) {
			const searchPath = "/usr/sbin:/usr/bin:/sbin:/bin"
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			// CommandContext resolves bare names before cmd.Env is applied.
			var lookupErr error
			for dir := range strings.SplitSeq(searchPath, ":") {
				program, err := exec.LookPath(dir + "/" + argv[0])
				if err != nil {
					if lookupErr == nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, exec.ErrNotFound) {
						lookupErr = err
					}
					continue
				}
				cmd := exec.CommandContext(ctx, program, argv[1:]...)
				cmd.Env = []string{"PATH=" + searchPath, "LANG=C"}
				cmd.WaitDelay = time.Second
				var output secCommandOutput
				cmd.Stdout, cmd.Stderr = &output, &output
				err = cmd.Run()
				if err == nil && output.truncated {
					err = errSecOutputLimit
				}
				return output.buf.Bytes(), err
			}
			if lookupErr != nil {
				return nil, lookupErr
			}
			return nil, exec.ErrNotFound
		},
	}
}

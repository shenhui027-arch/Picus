//go:build linux

package edge

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockConnections takes an exclusive flock on the directory of file, waiting for another
// connections command that holds it, and returns the function that releases it.
func lockConnections(file string, stderr io.Writer) (unlock func(), err error) {
	// Check the existing ancestors before root creates directories for a new file.
	if err := protectedSkillDirs(file, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	operation := unix.LOCK_EX | unix.LOCK_NB
	for {
		err := unix.Flock(fd, operation)
		switch {
		case err == nil:
			return func() { unix.Close(fd) }, nil
		case err == unix.EINTR:
			continue
		case err == unix.EWOULDBLOCK && operation&unix.LOCK_NB != 0:
			fmt.Fprintln(stderr, "另一个 picus-edge connections 命令正在修改连接文件，等它结束…")
			operation = unix.LOCK_EX
		default:
			unix.Close(fd)
			return nil, err
		}
	}
}

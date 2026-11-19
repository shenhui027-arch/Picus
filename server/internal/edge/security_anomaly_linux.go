//go:build linux

package edge

import (
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func secAnomalyDeletedStat(filename string) (fs.FileInfo, uint64, error) {
	// O_PATH pins the inode without opening the target for I/O.
	fd, err := unix.Open(filename, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, 0, err
	}
	f := os.NewFile(uintptr(fd), filename)
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, err
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Nlink != 0 || st.Blocks < 0 {
		return nil, 0, nil
	}
	var backing unix.Statfs_t
	if err := unix.Fstatfs(fd, &backing); err != nil {
		return nil, 0, err
	}
	switch uint32(backing.Type) {
	case unix.TMPFS_MAGIC, unix.RAMFS_MAGIC, unix.HUGETLBFS_MAGIC:
		return nil, 0, nil
	}
	return info, uint64(st.Blocks) * 512, nil
}

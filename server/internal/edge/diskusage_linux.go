package edge

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/common"
	"github.com/shirou/gopsutil/v4/disk"
	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

const (
	diskUsageRows    = 10
	diskUsageDepth   = 8
	diskUsageEntries = 50000
	diskDirFlags     = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
)

func readDiskUsage(ctx context.Context, mountpoint string) (edgeproto.DiskUsageSnapshot, error) {
	var out edgeproto.DiskUsageSnapshot
	if !filepath.IsAbs(mountpoint) || filepath.Clean(mountpoint) != mountpoint || len(mountpoint) > 4096 {
		return out, errors.New("请指定 Edge 可见的绝对挂载点")
	}
	// Read this process's mount table because its namespace can differ from PID 1's.
	mountCtx := context.WithValue(ctx, common.EnvKey, common.EnvMap{common.HostProcMountinfo: "/proc/self/mountinfo"})
	parts, err := disk.PartitionsWithContext(mountCtx, true)
	if err != nil {
		return out, err
	}
	filesystems, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return out, err
	}
	local := map[string]bool{"overlay": true, "zfs": true}
	for _, line := range strings.Split(string(filesystems), "\n") {
		if fields := strings.Fields(line); len(fields) == 1 {
			local[fields[0]] = true
		}
	}
	mounts := make(map[string]string, len(parts))
	for _, p := range parts {
		mounts[p.Mountpoint] = p.Fstype
	}
	if !local[mounts[mountpoint]] {
		return out, errors.New("挂载点在 Edge 上不可见，或不是本地数据文件系统")
	}
	fd, err := unix.Open(mountpoint, diskDirFlags, 0)
	if err != nil {
		return out, err
	}
	dir := os.NewFile(uintptr(fd), mountpoint)
	defer dir.Close()
	out, err = scanDiskUsage(ctx, dir, mounts)
	out.Filesystem = mounts[mountpoint]
	return out, err
}

func scanDiskUsage(ctx context.Context, root *os.File, mounts map[string]string) (edgeproto.DiskUsageSnapshot, error) {
	var rootStat unix.Stat_t
	if err := unix.Fstat(int(root.Fd()), &rootStat); err != nil {
		return edgeproto.DiskUsageSnapshot{}, err
	}
	out := edgeproto.DiskUsageSnapshot{
		Mountpoint: root.Name(), ObservedAt: time.Now().UTC(), MaxDepth: diskUsageDepth,
		Directories: []edgeproto.DiskUsageEntry{}, Files: []edgeproto.DiskUsageEntry{},
	}
	seen := map[uint64]bool{} // hard links share allocated blocks on this filesystem
	var walk func(*os.File, int) int64
	walk = func(dir *os.File, depth int) int64 {
		var total int64
		for {
			if ctx.Err() != nil || out.Scanned >= diskUsageEntries {
				out.ScanLimited = true
				return total
			}
			names, err := dir.Readdirnames(min(128, diskUsageEntries-out.Scanned))
			for _, name := range names {
				if ctx.Err() != nil || out.Scanned >= diskUsageEntries {
					out.ScanLimited = true
					return total
				}
				out.Scanned++
				path := filepath.Join(dir.Name(), name)
				if _, mounted := mounts[path]; mounted {
					continue
				}
				var stat unix.Stat_t
				if unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW) != nil {
					out.Unreadable++
					continue
				}
				if stat.Dev != rootStat.Dev {
					continue
				}
				allocated := int64(stat.Blocks) * 512
				switch stat.Mode & unix.S_IFMT {
				case unix.S_IFREG:
					if stat.Nlink > 1 {
						if seen[stat.Ino] {
							continue
						}
						seen[stat.Ino] = true
					}
					keepLargest(&out.Files, path, allocated)
				case unix.S_IFDIR:
					if depth == diskUsageDepth {
						out.ScanLimited = true
					} else if fd, err := unix.Openat(int(dir.Fd()), name, diskDirFlags, 0); err != nil {
						out.Unreadable++
					} else {
						child := os.NewFile(uintptr(fd), path)
						var opened unix.Stat_t
						if unix.Fstat(fd, &opened) == nil && opened.Dev == stat.Dev && opened.Ino == stat.Ino {
							allocated += walk(child, depth+1)
						} else {
							out.Unreadable++
						}
						child.Close()
					}
					keepLargest(&out.Directories, path, allocated)
				default:
					continue
				}
				total += allocated
			}
			if err != nil {
				if err != io.EOF {
					out.Unreadable++
				}
				return total
			}
		}
	}
	walk(root, 1)
	return out, nil
}

func keepLargest(rows *[]edgeproto.DiskUsageEntry, path string, bytes int64) {
	if bytes <= 0 {
		return
	}
	entry := edgeproto.DiskUsageEntry{Path: path, Bytes: bytes}
	compare := func(a, b edgeproto.DiskUsageEntry) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Path, b.Path))
	}
	i, _ := slices.BinarySearchFunc(*rows, entry, compare)
	if i < diskUsageRows {
		*rows = slices.Insert(*rows, i, entry)
		*rows = (*rows)[:min(len(*rows), diskUsageRows)]
	}
}

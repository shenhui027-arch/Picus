//go:build linux

package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const cleanupSupported = true

const cleanupOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// cleanupFiles walks from the permitted root through directory descriptors, never following links.
func cleanupFiles(ctx context.Context, root, dir string, olderThan time.Duration, now time.Time, out io.Writer) int {
	if root == "" || (dir != root && !strings.HasPrefix(dir, root+"/")) {
		fmt.Fprintf(out, "refused: %s is outside the cleanup root\n", dir)
		return 1
	}
	openError := func(name string, err error) {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			fmt.Fprintf(out, "refused: %s is a symbolic link or not a directory\n", name)
		} else {
			fmt.Fprintf(out, "cannot open %s: %v\n", name, err)
		}
	}
	fd, err := unix.Open(root, cleanupOpenFlags, 0)
	if err != nil {
		openError(root, err)
		return 1
	}
	if dir != root {
		current := root
		for _, component := range strings.Split(strings.TrimPrefix(dir, root+"/"), "/") {
			if component == "" || component == "." || component == ".." {
				unix.Close(fd)
				fmt.Fprintf(out, "refused: %s is not a clean directory path\n", dir)
				return 1
			}
			current = path.Join(current, component)
			next, err := unix.Openat(fd, component, cleanupOpenFlags, 0)
			unix.Close(fd)
			if err != nil {
				openError(current, err)
				return 1
			}
			fd = next
		}
	}
	var start unix.Stat_t
	if err := unix.Fstat(fd, &start); err != nil {
		unix.Close(fd)
		fmt.Fprintf(out, "cannot stat %s: %v\n", dir, err)
		return 1
	}
	dev := uint64(start.Dev)
	cutoff := now.Add(-olderThan)
	var removed, bytes, skipped int64
	deleteFailed := false
	var walk func(int, string, int)
	walk = func(fd int, directory string, depth int) {
		file := os.NewFile(uintptr(fd), directory)
		defer file.Close()
		if ctx.Err() != nil {
			return
		}
		names, err := file.Readdirnames(-1)
		if err != nil {
			skipped++
			fmt.Fprintf(out, "cannot read %s: %v\n", directory, err)
		}
		for _, name := range names {
			if ctx.Err() != nil {
				return
			}
			fullPath := path.Join(directory, name)
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				skipped++
				fmt.Fprintf(out, "cannot stat %s: %v\n", fullPath, err)
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFDIR:
				if uint64(st.Dev) != dev {
					continue
				}
				if depth >= 64 {
					skipped++
					fmt.Fprintf(out, "skipped %s: maximum directory depth exceeded\n", fullPath)
					continue
				}
				next, err := unix.Openat(fd, name, cleanupOpenFlags, 0)
				if err != nil {
					skipped++
					openError(fullPath, err)
					continue
				}
				var opened unix.Stat_t
				if err := unix.Fstat(next, &opened); err != nil {
					unix.Close(next)
					skipped++
					fmt.Fprintf(out, "cannot stat %s: %v\n", fullPath, err)
					continue
				}
				if opened.Mode&unix.S_IFMT != unix.S_IFDIR || uint64(opened.Dev) != dev {
					unix.Close(next)
					if opened.Mode&unix.S_IFMT != unix.S_IFDIR {
						skipped++
						fmt.Fprintf(out, "refused: %s is not a directory\n", fullPath)
					}
					continue
				}
				walk(next, fullPath, depth+1)
			case unix.S_IFREG:
				modified := time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec))
				if !modified.Before(cutoff) {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				if err := unix.Unlinkat(fd, name, 0); err != nil {
					deleteFailed = true
					skipped++
					fmt.Fprintf(out, "cannot remove %s: %v\n", fullPath, err)
					continue
				}
				removed++
				bytes += st.Size
				fmt.Fprintln(out, fullPath)
			}
		}
	}
	walk(fd, dir, 0)
	fmt.Fprintf(out, "removed %d files, %d bytes; %d errors skipped\n", removed, bytes, skipped)
	if ctx.Err() != nil {
		return -1
	}
	if deleteFailed {
		return 1
	}
	return 0
}

func inPrivateTmp(dir string) bool {
	if dir != "/tmp" && !strings.HasPrefix(dir, "/tmp/") && dir != "/var/tmp" && !strings.HasPrefix(dir, "/var/tmp/") {
		return false
	}
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	return err == nil && privateTmpIn(mountinfo, dir)
}

// privateTmpIn chooses the most specific mount containing dir, including nested mounts.
func privateTmpIn(mountinfo []byte, dir string) bool {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	mountpoint, root := "", ""
	for _, line := range strings.Split(string(mountinfo), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		candidate := unescape.Replace(fields[4])
		if dir != candidate && !strings.HasPrefix(dir, strings.TrimSuffix(candidate, "/")+"/") {
			continue
		}
		if len(candidate) >= len(mountpoint) {
			mountpoint, root = candidate, unescape.Replace(fields[3])
		}
	}
	return (mountpoint == "/tmp" || mountpoint == "/var/tmp") && strings.Contains(root, "systemd-private-")
}

//go:build linux

package edge

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// RunAs switches the Edge, started as root, to the account name for good, keeping the capabilities
// it was started with. It keeps CAP_SETUID and CAP_SETGID only when keepSetID is true, for terminals
// or script tools that start processes as another user. The supplementary groups stay as they were,
// without root's group. The unit's CapabilityBoundingSet decides what there is to keep.
//
// It is for systemd before 229, which cannot hand capabilities to a non-root service (no
// AmbientCapabilities=): the unit starts the Edge as root inside a narrow bounding set and the Edge
// switches before it reads its state or starts anything. It needs the whole-process syscalls Go only
// offers without cgo, as ClearInheritableCaps does.
func RunAs(name string, keepSetID bool) error {
	if os.Geteuid() != 0 {
		return errors.New("--run-as 需要以 root 启动")
	}
	u, err := user.Lookup(name)
	if err != nil {
		return fmt.Errorf("--run-as：找不到用户 %s：%w", name, err)
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil || uid == 0 || gid == 0 {
		return fmt.Errorf("--run-as：用户 %s 不能是 root，也不能属于 root 组", name)
	}
	groups, err := syscall.Getgroups()
	if err != nil {
		return fmt.Errorf("read groups: %w", err)
	}
	kept := []int{}
	for _, g := range groups {
		if g != 0 && g != gid {
			kept = append(kept, g)
		}
	}

	// Every thread changes together; the capget below reads the thread it runs on.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, unix.PR_SET_KEEPCAPS, 1, 0); errno != 0 {
		return fmt.Errorf("keep capabilities: %w", errno)
	}
	if err := syscall.Setgroups(kept); err != nil {
		return fmt.Errorf("set groups: %w", err)
	}
	if err := syscall.Setresgid(gid, gid, gid); err != nil {
		return fmt.Errorf("set gid: %w", err)
	}
	if err := syscall.Setresuid(uid, uid, uid); err != nil {
		return fmt.Errorf("set uid: %w", err)
	}
	if _, _, errno := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, unix.PR_SET_KEEPCAPS, 0, 0); errno != 0 {
		return fmt.Errorf("stop keeping capabilities: %w", errno)
	}
	// After the switch the permitted set is what the bounding set allowed and the effective set is
	// empty: make the kept ones effective, and drop the rest.
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return fmt.Errorf("read capabilities: %w", err)
	}
	if !keepSetID {
		data[0].Permitted &^= 1<<capSetuid | 1<<capSetgid
	}
	for i := range data {
		data[i].Effective, data[i].Inheritable = data[i].Permitted, 0
	}
	_, _, errno := syscall.AllThreadsSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0)
	runtime.KeepAlive(&hdr)
	runtime.KeepAlive(&data)
	if errno != 0 {
		return fmt.Errorf("set capabilities: %w", errno)
	}
	return nil
}

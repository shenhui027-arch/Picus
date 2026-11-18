//go:build linux

package edge

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// capSets are the capability sets of the calling thread, one bit per capability.
type capSets struct {
	Effective, Permitted, Inheritable, Ambient uint64
}

// threadCaps reads the calling thread's capabilities. The effective, permitted and inheritable sets
// come from capget, which every kernel the Edge supports has. The ambient set (Linux 4.3 and later)
// has no such call, so it is read from the thread's status file; a kernel whose status has no CapAmb
// line has no ambient set, and nothing can be in it. Callers lock the goroutine to its thread.
func threadCaps() (capSets, error) {
	caps, _, err := readThreadCaps()
	return caps, err
}

func hostThreadCaps() (CapInfo, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	caps, status, err := readThreadCaps()
	if err != nil {
		return CapInfo{}, err
	}
	bounding, _, _ := statusCapLine(status, "CapBnd")
	return CapInfo{Effective: caps.Effective, Permitted: caps.Permitted, Bounding: bounding, Ambient: caps.Ambient}, nil
}

func readThreadCaps() (capSets, string, error) {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3} // Pid 0: the calling thread
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return capSets{}, "", fmt.Errorf("capget: %w", err)
	}
	join := func(lo, hi uint32) uint64 { return uint64(hi)<<32 | uint64(lo) }
	c := capSets{
		Effective:   join(data[0].Effective, data[1].Effective),
		Permitted:   join(data[0].Permitted, data[1].Permitted),
		Inheritable: join(data[0].Inheritable, data[1].Inheritable),
	}
	status, _, err := readThreadStatus("/proc", unix.Gettid())
	if err != nil {
		return capSets{}, "", err
	}
	amb, _, err := statusCapLine(status, "CapAmb")
	if err != nil {
		return capSets{}, "", err
	}
	c.Ambient = amb
	return c, status, nil
}

// threadStatusPaths lists, in the order tried, the files that hold the status of thread tid of the
// calling process. /proc/thread-self appeared in Linux 3.17; /proc/self/task/<tid> is as old as
// threads in /proc; /proc/self/status is the thread group leader's, which still serves for what is
// set for every thread at once (the Edge only ever changes capabilities process-wide).
func threadStatusPaths(procRoot string, tid int) []string {
	return []string{
		procRoot + "/thread-self/status",
		procRoot + "/self/task/" + strconv.Itoa(tid) + "/status",
		procRoot + "/self/status",
	}
}

// readThreadStatus reads the first status file of threadStatusPaths that exists and returns its text
// and its path. Only a missing file moves on to the next one: any other error is the answer.
func readThreadStatus(procRoot string, tid int) (string, string, error) {
	var err error
	for _, p := range threadStatusPaths(procRoot, tid) {
		var data []byte
		data, err = os.ReadFile(p)
		if err == nil {
			return string(data), p, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", p, fmt.Errorf("读取 %s 失败：%w", p, err)
		}
	}
	return "", "", fmt.Errorf("读取线程状态失败：%w", err)
}

// statusCapLine parses the hexadecimal "<name>:" line of a status text; found is false when there
// is no such line.
func statusCapLine(status, name string) (v uint64, found bool, err error) {
	for _, line := range strings.Split(status, "\n") {
		hex, ok := strings.CutPrefix(line, name+":")
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(strings.TrimSpace(hex), 16, 64)
		if err != nil {
			return 0, true, fmt.Errorf("无法解析 %s：%w", name, err)
		}
		return v, true, nil
	}
	return 0, false, nil
}

package knowledge

import (
	"fmt"
	"os"
	"runtime/debug"
	"syscall"
)

// limitWorker caps allocations with RLIMIT_DATA, which covers mmap (including the Go heap)
// on Linux 4.7 and later. The parent's RSS monitor also covers older kernels. Leave room for
// memory outside the Go runtime's soft limit, and cap the stack separately for deep recursion.
func limitWorker() {
	limit := &syscall.Rlimit{Cur: workerMemoryLimit, Max: workerMemoryLimit}
	if err := syscall.Setrlimit(syscall.RLIMIT_DATA, limit); err != nil {
		fmt.Fprintln(os.Stderr, "parse worker: set memory limit:", err)
	}
	debug.SetMemoryLimit(workerMemoryLimit * 7 / 8)
	debug.SetMaxStack(256 << 20)
}

// peakMemory is a finished worker's peak resident memory in bytes.
func peakMemory(state *os.ProcessState) int64 {
	if usage, ok := state.SysUsage().(*syscall.Rusage); ok {
		return usage.Maxrss << 10 // Linux reports kilobytes
	}
	return 0
}

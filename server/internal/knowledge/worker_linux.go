package knowledge

import (
	"fmt"
	"os"
	"runtime/debug"
	"syscall"
)

// limitWorker caps the worker's memory. RLIMIT_DATA bounds the private writable memory the
// process maps, which is where the Go heap and goroutine stacks live, so an allocation past it
// fails and the runtime exits with "out of memory" instead of the host's OOM killer picking a
// process. RLIMIT_AS does not fit Go: the runtime reserves a large range of address space up
// front, and with a 1 GiB RLIMIT_AS the first 64 MiB allocation already fails. The soft limit
// makes the garbage collector work hard before the hard one; a deep recursion hits the smaller
// stack limit first.
func limitWorker() {
	limit := &syscall.Rlimit{Cur: workerMemoryLimit, Max: workerMemoryLimit}
	if err := syscall.Setrlimit(syscall.RLIMIT_DATA, limit); err != nil {
		fmt.Fprintln(os.Stderr, "parse worker: set memory limit:", err)
	}
	debug.SetMemoryLimit(workerMemoryLimit / 2)
	debug.SetMaxStack(256 << 20)
}

// peakMemory is a finished worker's peak resident memory in bytes.
func peakMemory(state *os.ProcessState) int64 {
	if usage, ok := state.SysUsage().(*syscall.Rusage); ok {
		return usage.Maxrss << 10 // Linux reports kilobytes
	}
	return 0
}

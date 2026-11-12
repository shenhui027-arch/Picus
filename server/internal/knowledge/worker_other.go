//go:build !linux

package knowledge

import (
	"os"
	"runtime/debug"
)

// limitWorker only bounds the stack where the address space cannot be limited; the parse timeout
// is the remaining guard.
func limitWorker() {
	debug.SetMaxStack(256 << 20)
}

func peakMemory(*os.ProcessState) int64 { return 0 }

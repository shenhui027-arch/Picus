//go:build !linux

package edge

import (
	"errors"
	"io"
	"os"
	"time"
)

// RunRootShell is for systemd on Linux only.
func RunRootShell(conn *os.File) int {
	_, _ = io.WriteString(conn, "error unsupported_platform\n")
	return 1
}

func startRootShell(int, int, time.Duration, string) (shellProcess, string, string, error) {
	return nil, "", "", errors.New("root shells need Linux")
}

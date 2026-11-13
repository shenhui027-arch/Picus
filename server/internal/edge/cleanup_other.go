//go:build !linux

package edge

import (
	"context"
	"fmt"
	"io"
	"time"
)

const cleanupSupported = false

func cleanupFiles(ctx context.Context, root, dir string, olderThan time.Duration, now time.Time, out io.Writer) int {
	fmt.Fprintln(out, "file cleanup is not supported on this platform")
	return exitCannotRun
}

func inPrivateTmp(dir string) bool { return false }

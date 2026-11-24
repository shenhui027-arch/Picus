//go:build !linux

package edge

import (
	"context"

	"picus/internal/edgeproto"
)

func readDiskUsage(context.Context, string) (edgeproto.DiskUsageSnapshot, error) {
	return edgeproto.DiskUsageSnapshot{}, reasonError{edgeproto.ReasonNotApplicable, "仅 Linux 支持文件占用诊断"}
}

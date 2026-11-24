package edgeproto

import "time"

const MethodDiskUsage = "disk.usage"

type DiskUsageParams struct {
	Mountpoint string `json:"mountpoint"`
}

type DiskUsageEntry struct {
	Path  string `json:"path"`
	Bytes int64  `json:"allocated_bytes"`
}

type DiskUsageSnapshot struct {
	Mountpoint  string           `json:"mountpoint"`
	Filesystem  string           `json:"filesystem_type"`
	ObservedAt  time.Time        `json:"observed_at"`
	MaxDepth    int              `json:"max_depth"`
	Scanned     int              `json:"scanned_entries"`
	ScanLimited bool             `json:"scan_limited"`
	Unreadable  int              `json:"unreadable_entries"`
	Directories []DiskUsageEntry `json:"directories"`
	Files       []DiskUsageEntry `json:"files"`
}

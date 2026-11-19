package hostrules

// Anomaly rule IDs.
const (
	CPUUsageHigh    = "cpu_usage_high"
	MemoryUsageHigh = "memory_usage_high"
	DiskFillIn24h   = "disk_fill_in_24h"
)

var anomalyRules = []Rule{
	{
		ID: CPUUsageHigh, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostHighCpuUsage",
		Title: "CPU 使用率持续偏高",
		Fix:   "找出占用 CPU 最多的进程，判断是业务增长、死循环还是异常程序。",
	},
	{
		ID: MemoryUsageHigh, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostHighMemoryUsage",
		Title: "内存使用率持续偏高",
		Fix:   "找出占用内存最多的进程，排查内存泄漏，必要时限制其内存或扩容。",
	},
	{
		ID: DiskFillIn24h, Category: Anomaly, Kind: Detect, Level: High, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostDiskWillFillIn24h",
		Title: "磁盘将在 24 小时内写满",
		Fix:   "找出增长最快的目录（通常是日志或数据文件），清理或调整日志轮转，并安排扩容。",
	},
}

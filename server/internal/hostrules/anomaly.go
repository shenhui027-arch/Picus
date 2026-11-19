package hostrules

import (
	"strconv"

	"picus/internal/edgeproto"
)

// Anomaly rule IDs.
const (
	CPUUsageHigh             = "cpu_usage_high"
	MemoryUsageHigh          = "memory_usage_high"
	DiskFillIn24h            = "disk_fill_in_24h"
	FileDescriptorsHigh      = "file_descriptors_high"
	ConntrackHigh            = "conntrack_high"
	LogDirLarge              = "log_dir_large"
	LargeFileGrowing         = "large_file_growing"
	DeletedFilesHoldingSpace = "deleted_files_holding_space"
	LoadExceedsCores         = "load_exceeds_cores"
	CPURunawayProcess        = "cpu_runaway_process"
	MemoryHogProcess         = "memory_hog_process"
	PIDUsageHigh             = "pid_usage_high"
	TimeWaitExhaustion       = "time_wait_exhaustion"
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
	{
		ID: FileDescriptorsHigh, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "系统文件句柄接近上限",
		Fix:      "排查打开句柄最多的进程并修复泄漏，确认正常峰值后再调整系统限额。",
	},
	{
		ID: ConntrackHigh, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "连接跟踪表接近上限",
		Fix:      "检查连接增长来源和超时设置，按正常流量和可用内存调整容量。",
	},
	{
		ID: LogDirLarge, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 900,
		Requires: []string{NeedsLinux},
		Title:    "日志目录占用过大",
		Fix:      "定位占用最多的日志，检查轮转和保留期限，再归档或清理已确认可移除的日志。",
	},
	{
		ID: LargeFileGrowing, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 900,
		Requires: []string{NeedsLinux},
		Title:    "近期修改的大文件",
		Fix:      "确认文件的写入进程和用途，检查是否需要限制输出、轮转或迁移文件。",
	},
	{
		ID: DeletedFilesHoldingSpace, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 1000,
		Requires: []string{NeedsLinux},
		Title:    "已删除文件仍占用空间",
		Fix:      "确认仍持有文件的进程，安排重新打开日志或受控重启，确认磁盘空间已释放。",
	},
	{
		ID: LoadExceedsCores, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 30,
		Requires: []string{NeedsLinux},
		Title:    "系统负载超过核数",
		Fix:      "检查可运行任务和不可中断睡眠任务，定位 CPU 或 I/O 瓶颈并降低负载。",
		Judge: func(_ string, item edgeproto.SecurityItem) (string, bool) {
			ratio, _ := strconv.ParseFloat(item.Attrs["ratio"], 64)
			if ratio >= 4 {
				return High, true
			}
			if ratio >= 2 {
				return Medium, true
			}
			return "", false
		},
	},
	{
		ID: CPURunawayProcess, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "进程长期占用 CPU",
		Fix:      "确认持续占用 CPU 的任务与业务预期是否一致，排查热点或死循环，必要时限制资源。",
	},
	{
		ID: MemoryHogProcess, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "单进程内存占用过高",
		Fix:      "核对进程的常驻内存和业务预期，排查泄漏或缓存膨胀，并评估限额和容量。",
	},
	{
		ID: PIDUsageHigh, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 200,
		Requires: []string{NeedsLinux},
		Title:    "进程和线程接近上限",
		Fix:      "找出线程数量异常的进程，检查线程池和泄漏，按容量需求评估限额。",
	},
	{
		ID: TimeWaitExhaustion, Category: Anomaly, Kind: Detect, Level: Medium, Source: SourceNetwork, CostMS: 150,
		Requires: []string{NeedsLinux},
		Title:    "TIME_WAIT 连接过多",
		Fix:      "检查短连接来源，优先复用连接，并在确认端口压力后评估临时端口范围。",
	},
}

package hostrules

// Fault rule IDs.
const (
	InodesLow     = "inodes_low"
	DiskSpaceLow  = "disk_space_low"
	NetworkErrors = "network_errors"
)

var faultRules = []Rule{
	{
		ID: InodesLow, Category: Fault, Kind: Detect, Level: Medium, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostInodesLow",
		Title: "inode 即将耗尽",
		Fix:   "找出小文件最多的目录（如缓存、会话、邮件队列）并清理，或迁移到 inode 更多的文件系统。",
	},
	{
		ID: DiskSpaceLow, Category: Fault, Kind: Detect, Level: High, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostDiskSpaceLow",
		Title: "磁盘空间不足",
		Fix:   "清理日志、缓存和已删除但仍被进程占用的文件，或扩容磁盘。",
	},
	{
		ID: NetworkErrors, Category: Fault, Kind: Detect, Level: Medium, Source: SourceAlert,
		Requires: []string{NeedsMetrics}, CoveredBy: "HostNetworkErrors",
		Title: "网卡持续出错",
		Fix:   "检查网线、光模块和交换机端口，查看网卡驱动与固件日志。",
	},
}

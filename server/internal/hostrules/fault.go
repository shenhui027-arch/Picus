package hostrules

import (
	"strconv"

	"picus/internal/edgeproto"
)

// Fault rule IDs.
const (
	InodesLow           = "inodes_low"
	DiskSpaceLow        = "disk_space_low"
	NetworkErrors       = "network_errors"
	OOMKill             = "oom_kill"
	FilesystemReadOnly  = "filesystem_read_only"
	ClockUnsynchronized = "clock_unsynchronized"
	SystemdUnitsFailed  = "systemd_units_failed"
	ZombieProcesses     = "zombie_processes"
	DiskSMARTFailing    = "disk_smart_failing"
	DiskIOErrors        = "disk_io_errors"
	HungTasks           = "hung_tasks"
	RecentCoreDumps     = "recent_core_dumps"
	LocalCertExpiring   = "local_cert_expiring"
	FstabNotMounted     = "fstab_not_mounted"
	RebootRequired      = "reboot_required"
	DNSResolverMissing  = "dns_resolver_missing"
	NICLinkDown         = "nic_link_down"
	BondDegraded        = "bond_degraded"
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
	{
		ID: OOMKill, Category: Fault, Kind: Detect, Level: High, Source: SourceLog, CostMS: 800,
		Requires: []string{NeedsLinux},
		Title:    "内存不足杀进程",
		Fix:      "核对被杀进程及其内存限额，排查内存泄漏，必要时调整限额或扩容。",
	},
	{
		ID: FilesystemReadOnly, Category: Fault, Kind: Detect, Level: Critical, Source: SourceFile, CostMS: 30,
		Requires: []string{NeedsLinux},
		Title:    "文件系统意外只读",
		Fix:      "查看内核和磁盘日志，修复底层故障并确认数据完整性后再恢复可写挂载。",
	},
	{
		ID: ClockUnsynchronized, Category: Fault, Kind: Detect, Level: Medium, Source: SourceCommand, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "系统时钟未同步",
		Fix:      "检查时间同步服务、上游时间源和网络连通性，恢复同步后复查状态。",
	},
	{
		ID: SystemdUnitsFailed, Category: Fault, Kind: Detect, Level: High, Source: SourceCommand, CostMS: 300,
		Requires: []string{NeedsLinux},
		Title:    "systemd 单元失败",
		Fix:      "查看失败单元的退出状态和日志，修正配置或依赖后重新启动单元。",
	},
	{
		ID: ZombieProcesses, Category: Fault, Kind: Detect, Level: Medium, Source: SourceProc, CostMS: 100,
		Requires: []string{NeedsLinux},
		Title:    "僵尸进程过多",
		Fix:      "确认哪些父进程未回收子进程，修复退出处理逻辑，必要时安排重启父服务。",
	},
	{
		ID: DiskSMARTFailing, Category: Fault, Kind: Detect, Level: High, Source: SourceCommand, CostMS: 1200,
		Requires: []string{NeedsLinux, NeedsSmart},
		Title:    "磁盘 SMART 健康异常",
		Fix:      "立即核对备份并查看设备的 SMART 详情，确认故障后安排更换磁盘。",
	},
	{
		ID: DiskIOErrors, Category: Fault, Kind: Detect, Level: High, Source: SourceLog, CostMS: 800,
		Requires: []string{NeedsLinux},
		Title:    "磁盘 I/O 错误",
		Fix:      "核对报错设备和最近的备份，检查磁盘健康、连接和文件系统，必要时迁移数据。",
	},
	{
		ID: HungTasks, Category: Fault, Kind: Detect, Level: Medium, Source: SourceLog, CostMS: 800,
		Requires: []string{NeedsLinux},
		Title:    "内核任务长时间阻塞",
		Fix:      "查看阻塞任务的内核调用栈和同时段的 I/O 日志，排查存储、驱动或锁等待。",
	},
	{
		ID: RecentCoreDumps, Category: Fault, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 150,
		Requires: []string{NeedsLinux},
		Title:    "近期有核心转储",
		Fix:      "根据转储对应的程序和时间查阅崩溃日志，在受控环境分析转储并修复故障。",
	},
	{
		ID: LocalCertExpiring, Category: Fault, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 250,
		Requires: []string{NeedsLinux},
		Title:    "本地证书即将到期",
		Fix:      "更新对应证书并重新加载服务，确认服务已经使用新证书。",
		Judge: func(_ string, item edgeproto.SecurityItem) (string, bool) {
			if days, err := strconv.ParseFloat(item.Attrs["days"], 64); err == nil && days <= 7 {
				return High, true
			}
			return Medium, true
		},
	},
	{
		ID: FstabNotMounted, Category: Fault, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 30,
		Requires: []string{NeedsLinux},
		Title:    "配置的挂载点未挂载",
		Fix:      "核对 fstab、设备和启动日志，修复挂载失败原因并确认应用使用正确的文件系统。",
	},
	{
		ID: RebootRequired, Category: Fault, Kind: Detect, Level: Low, Source: SourceFile, CostMS: 50,
		Requires: []string{NeedsLinux},
		Title:    "主机需要重启",
		Fix:      "核对待生效的更新与启动配置，安排维护窗口重启并确认运行的内核版本。",
	},
	{
		ID: DNSResolverMissing, Category: Fault, Kind: Detect, Level: Low, Source: SourceFile, CostMS: 20,
		Requires: []string{NeedsLinux},
		Title:    "DNS 解析器未配置",
		Fix:      "检查系统的 DNS 管理方式，在对应网络配置中设置可用的解析器并验证域名解析。",
	},
	{
		ID: NICLinkDown, Category: Fault, Kind: Detect, Level: Medium, Source: SourceFile, CostMS: 50,
		Requires: []string{NeedsLinux},
		Title:    "物理网卡链路断开",
		Fix:      "检查网线、光模块和对端交换机端口，修复后确认链路恢复。",
	},
	{
		ID: BondDegraded, Category: Fault, Kind: Detect, Level: High, Source: SourceFile, CostMS: 50,
		Requires: []string{NeedsLinux},
		Title:    "网卡绑定链路异常",
		Fix:      "检查 bond 模式、成员接口和交换机端口配置，修复后确认各成员链路恢复。",
	},
}

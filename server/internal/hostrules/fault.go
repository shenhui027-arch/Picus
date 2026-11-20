package hostrules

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

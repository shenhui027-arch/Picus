package edge

import "picus/internal/hostrules"

var secFaultChecks = map[string]secCheckFunc{
	hostrules.OOMKill:             secOOMKill,
	hostrules.FilesystemReadOnly:  secFilesystemReadOnly,
	hostrules.ClockUnsynchronized: secClockUnsynchronized,
	hostrules.SystemdUnitsFailed:  secSystemdUnitsFailed,
	hostrules.ZombieProcesses:     secZombieProcesses,
	hostrules.DiskSMARTFailing:    secDiskSMARTFailing,
	hostrules.DiskIOErrors:        secDiskIOErrors,
	hostrules.HungTasks:           secHungTasks,
	hostrules.RecentCoreDumps:     secRecentCoreDumps,
	hostrules.LocalCertExpiring:   secLocalCertExpiring,
	hostrules.FstabNotMounted:     secFstabNotMounted,
	hostrules.RebootRequired:      secRebootRequired,
	hostrules.DNSResolverMissing:  secDNSResolverMissing,
	hostrules.NICLinkDown:         secNICLinkDown,
	hostrules.BondDegraded:        secBondDegraded,
}

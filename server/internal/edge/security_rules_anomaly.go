package edge

import "picus/internal/hostrules"

var secAnomalyChecks = map[string]secCheckFunc{
	hostrules.FileDescriptorsHigh:      secFileDescriptorsHigh,
	hostrules.ConntrackHigh:            secConntrackHigh,
	hostrules.LogDirLarge:              secLogDirLarge,
	hostrules.LargeFileGrowing:         secLargeFileGrowing,
	hostrules.DeletedFilesHoldingSpace: secDeletedFilesHoldingSpace,
	hostrules.LoadExceedsCores:         secLoadExceedsCores,
	hostrules.CPURunawayProcess:        secCPURunawayProcess,
	hostrules.MemoryHogProcess:         secMemoryHogProcess,
	hostrules.PIDUsageHigh:             secPIDUsageHigh,
	hostrules.TimeWaitExhaustion:       secTimeWaitExhaustion,
}

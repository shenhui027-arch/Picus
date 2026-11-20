package hostrules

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

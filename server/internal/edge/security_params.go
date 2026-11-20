package edge

import (
	"math"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

type secParamSpec struct{ def, lo, hi float64 }

var secParamSpecs = map[string]map[string]secParamSpec{
	hostrules.FileDescriptorsHigh: {"percent_min": {80, 1, 100}},
	hostrules.ConntrackHigh:       {"percent_min": {80, 1, 100}},
	hostrules.LoadExceedsCores:    {"ratio_min": {2, 0.5, 100}},
	hostrules.PIDUsageHigh:        {"percent_min": {80, 1, 100}},
	hostrules.CPURunawayProcess: {
		"runtime_minutes_min": {30, 1, 10080},
		"cpu_percent_min":     {90, 1, 6400},
	},
	hostrules.MemoryHogProcess: {"rss_percent_min": {60, 1, 100}},
	hostrules.LogDirLarge: {
		"file_gib_min":  {2, 0.001, 10240},
		"total_gib_min": {10, 0.001, 102400},
	},
	hostrules.LargeFileGrowing: {
		"size_gib_min":         {1, 0.001, 10240},
		"modified_minutes_max": {60, 1, 10080},
	},
	hostrules.DeletedFilesHoldingSpace: {"size_gib_min": {1, 0.001, 10240}},
	hostrules.TimeWaitExhaustion:       {"port_percent_min": {60, 1, 100}},
	hostrules.ZombieProcesses: {
		"per_parent_min": {10, 1, 100000},
		"total_min":      {50, 1, 1000000},
	},
	hostrules.LocalCertExpiring:     {"days_max": {30, 1, 365}},
	hostrules.SSHBruteForce:         {"failed_min": {20, 1, 10000}},
	hostrules.SSHLoginAfterFailures: {"failed_min": {10, 1, 10000}},
	hostrules.MinerProcess: {
		"cpu_seconds_min": {480, 60, 86400},
		"age_seconds_min": {600, 60, 86400},
		"cpu_share_min":   {0.8, 0.1, 1},
	},
}

func secParam(p edgeproto.SecurityScanParams, id, name string) float64 {
	spec, ok := secParamSpecs[id][name]
	if !ok {
		panic("unknown security check parameter: " + id + "." + name)
	}
	value, ok := p.CheckParams[id][name]
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return spec.def
	}
	return min(max(value, spec.lo), spec.hi)
}

package investigate

import (
	"testing"

	"picus/internal/agent"
)

// A trace that stopped at a batch's end leaves a gap in the report, whatever the model wrote; one
// that paused, ended, or another tool's step leaves none.
func TestTraceGaps(t *testing.T) {
	steps := []agent.Step{
		{Name: "trace_versions", Summary: "pool 从在用版本 1.0.4 向 back 追溯 5 个区间，累计 5/7：本轮区间已看完，可用游标继续（批末，待确认）"},
		{Name: "trace_versions", Summary: "pool 从在用版本 1.0.4 向 back 追溯 1 个区间，累计 6/7：这次调用的时间快用完，这一批还没看完"},
		{Name: "trace_versions", Summary: "pool 从在用版本 1.0.4 向 back 追溯 2 个区间，累计 7/7：追溯计划已走完"},
		{Name: "search_knowledge", Summary: "累计 5/7：本轮区间已看完（批末，待确认）"},
	}
	gaps := traceGaps(steps)
	if len(gaps) != 1 || gaps[0] != "版本追溯：已追溯 5 个版本区间，未继续（自动调查里没有人确认）；可在控制台对话里接着追溯" {
		t.Fatalf("gaps: %q", gaps)
	}
}

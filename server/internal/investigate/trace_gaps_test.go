package investigate

import (
	"fmt"
	"strings"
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
	if len(gaps) != 1 || GapText(gaps[0]) != "版本追溯：已追溯 5 个版本区间，未继续（自动调查里没有人确认）；可在控制台对话里接着追溯" {
		t.Fatalf("gaps: %q", gaps)
	}
}

func TestReportKeepsTraceResumeWithoutPuttingCursorInGaps(t *testing.T) {
	trace := func(repo, direction, cursor string, looked int) agent.Step {
		return agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "trace_versions",
			Summary: fmt.Sprintf("累计 %d/12：本轮区间已看完（批末，待确认）", looked),
			Result:  fmt.Sprintf(`{"repo":%q,"direction":%q,"stop":"batch","cursor":%q,"looked":%d,"planned":12,"intervals":[`, repo, direction, cursor, looked)}
	}
	steps := []agent.Step{trace("pool", "back", "old-cursor", 5), trace("pool", "forward", "forward-cursor", 5), trace("pool", "back", "latest-cursor", 10)}
	for _, res := range []agent.Result{
		{Status: agent.StatusCompleted, Final: args(map[string]any{"conclusion": "inconclusive"})},
		{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration},
		{Status: agent.StatusFailed, Error: "中断"},
	} {
		out := settle(res, steps)
		if len(out.traceResume) != 2 || out.traceResume[0].Cursor != "forward-cursor" || out.traceResume[1] != (TraceResume{Repo: "pool", Direction: "back", Cursor: "latest-cursor", Looked: 10, Planned: 12}) {
			t.Fatalf("resume = %+v", out.traceResume)
		}
		if gaps := gapLines(out.gaps, out.systemGaps); len(gaps) == 0 || strings.Contains(strings.Join(gaps, " "), "cursor") {
			t.Fatalf("gaps = %q", gaps)
		}
	}
	ended := trace("pool", "back", "", 12)
	ended.Result = strings.Replace(ended.Result, `"stop":"batch"`, `"stop":"end"`, 1)
	steps = append(steps, ended)
	if got := traceResumes(steps); len(got) != 1 || got[0].Direction != "forward" {
		t.Fatalf("completed trace retained a stale cursor: %+v", got)
	}
}

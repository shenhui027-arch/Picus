package workflows

import (
	"testing"
	"time"
)

func TestWorkflowsStatsHelpers(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)

	type row = struct {
		workflowID int64
		run        recentRunBrief
	}
	rows := []row{
		{workflowID: 1, run: recentRunBrief{ID: 13, Status: "succeeded", CreatedAt: now}},
		{workflowID: 1, run: recentRunBrief{ID: 12, Status: "failed", CreatedAt: now.Add(-time.Minute)}},
		{workflowID: 1, run: recentRunBrief{ID: 11, Status: "skipped", CreatedAt: now.Add(-2 * time.Minute)}},
		{workflowID: 2, run: recentRunBrief{ID: 20, Status: "running", CreatedAt: now}},
	}
	grouped := groupRecentWorkflowRuns(rows, 2)
	if len(grouped) != 2 {
		t.Fatalf("len(grouped) = %d, want 2", len(grouped))
	}
	if len(grouped[0].RecentRuns) != 2 || grouped[0].RecentRuns[0].ID != 12 || grouped[0].RecentRuns[1].ID != 13 {
		t.Fatalf("workflow 1 recent = %+v, want [12, 13]", grouped[0].RecentRuns)
	}
	if len(grouped[1].RecentRuns) != 1 || grouped[1].RecentRuns[0].ID != 20 {
		t.Fatalf("workflow 2 recent = %+v, want [20]", grouped[1].RecentRuns)
	}
}

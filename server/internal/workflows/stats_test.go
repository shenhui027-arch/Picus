package workflows

import (
	"testing"
	"time"
)

func TestWorkflowsStatsHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"14", 14, true},
		{"30", 30, true},
		{"7", 0, false},
		{"bad", 0, false},
	} {
		days, ok := parseStatsDays(tc.raw)
		if days != tc.days || ok != tc.ok {
			t.Errorf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	idx, starts, ends, labels := buildDayBuckets(now, loc, 30)
	if len(idx) != 30 || labels[0] != "2026-11-20" || labels[29] != "2026-12-19" {
		t.Fatalf("unexpected buckets: len=%d %s..%s", len(idx), labels[0], labels[len(labels)-1])
	}
	for i := 1; i < len(idx); i++ {
		if !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d and %d", i-1, i)
		}
	}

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

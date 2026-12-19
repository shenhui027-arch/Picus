package inspections

import (
	"testing"
	"time"
)

func TestInspectionsStatsHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"14", 14, true},
		{"30", 30, true},
		{"1", 0, false},
		{"x", 0, false},
	} {
		days, ok := parseStatsDays(tc.raw)
		if days != tc.days || ok != tc.ok {
			t.Errorf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	_, starts, ends, labels := buildDayBuckets(now, loc, 14)
	if labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("labels = %s..%s", labels[0], labels[len(labels)-1])
	}
	for i := 1; i < len(starts); i++ {
		if !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d and %d", i-1, i)
		}
	}

	if got := computePassRate(0, 0, 0); got != nil {
		t.Fatalf("computePassRate(0,0,0) = %v, want nil", *got)
	}
	s1, f1 := now.Add(-2*time.Second), now
	tasks := buildTaskStats([]taskRunRow{
		{taskID: 7, id: 3, status: "done", pass: 3, warn: 1, fail: 0, nodata: 2, startedAt: &s1, finishedAt: &f1, createdAt: s1},
		{taskID: 7, id: 2, status: "failed", pass: 9, warn: 0, fail: 0, nodata: 0, createdAt: s1.Add(-time.Hour)},
		{taskID: 7, id: 1, status: "done", pass: 1, warn: 0, fail: 1, nodata: 0, createdAt: s1.Add(-2 * time.Hour)},
	}, 12)
	if len(tasks) != 1 {
		t.Fatalf("len(tasks) = %d, want 1", len(tasks))
	}
	got := tasks[0]
	if got.Pass != 4 || got.Warn != 1 || got.Fail != 1 || got.NoData != 2 {
		t.Fatalf("unexpected task totals: %+v", got)
	}
	if got.PassRate == nil || *got.PassRate < 0.66 || *got.PassRate > 0.67 {
		t.Fatalf("unexpected pass rate: %v", got.PassRate)
	}
	if len(got.RecentRuns) != 3 || got.RecentRuns[0].ID != 1 || got.RecentRuns[2].ID != 3 {
		t.Fatalf("unexpected order: %+v", got.RecentRuns)
	}
	if got.RecentRuns[2].DurationMS == nil || *got.RecentRuns[2].DurationMS != 2000 {
		t.Fatalf("unexpected duration: %v", got.RecentRuns[2].DurationMS)
	}
}

package hostsec

import (
	"testing"
	"time"

	"picus/internal/hostrules"
)

func TestHostsecStatsHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"14", 14, true},
		{"30", 30, true},
		{"7", 0, false},
		{"90", 0, false},
		{"abc", 0, false},
	} {
		days, ok := parseStatsDays(tc.raw)
		if days != tc.days || ok != tc.ok {
			t.Errorf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	idx, starts, ends, labels := buildDayBuckets(now, loc, 14)
	if len(idx) != 14 || labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("unexpected buckets: len=%d %s..%s", len(idx), labels[0], labels[len(labels)-1])
	}
	for i := range idx {
		if int(idx[i]) != i {
			t.Errorf("idx[%d] = %d", i, idx[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d and %d", i-1, i)
		}
	}

	rules := hostrules.All()
	if len(rules) == 0 {
		t.Fatal("expected built-in hostrules")
	}
	sample := rules[0]
	cats := aggregateCategoryCounts([]ruleLevelCount{
		{ruleID: sample.ID, level: hostrules.Critical, count: 2},
		{ruleID: sample.ID, level: hostrules.High, count: 3},
		{ruleID: "nonexistent.rule", level: hostrules.Critical, count: 99},
	})
	if len(cats) != len(hostrules.Categories) {
		t.Fatalf("len(cats) = %d, want %d", len(cats), len(hostrules.Categories))
	}
	found := false
	for _, c := range cats {
		if c.Category == sample.Category {
			found = true
			if c.Critical != 2 || c.High != 3 || c.Medium != 0 || c.Low != 0 {
				t.Fatalf("category %s counts = %+v, want critical=2 high=3", c.Category, c.levelCounts)
			}
		} else if c.Critical+c.High+c.Medium+c.Low != 0 {
			t.Fatalf("unexpected counts in %s: %+v", c.Category, c.levelCounts)
		}
	}
	if !found {
		t.Fatalf("category %s missing from result", sample.Category)
	}
}

func TestHostCategoryMatrixAndCompliance(t *testing.T) {
	rules := hostrules.All()
	if len(rules) == 0 {
		t.Fatal("expected built-in hostrules")
	}
	var first, second hostrules.Rule
	first = rules[0]
	for _, r := range rules[1:] {
		if r.Category != first.Category {
			second = r
			break
		}
	}
	names := map[int64]string{
		1: "web-01",
		2: "db-01",
	}
	rows := []deviceRuleLevelCount{
		{deviceID: 1, ruleID: first.ID, level: hostrules.Medium, count: 2},
		{deviceID: 1, ruleID: first.ID, level: hostrules.Critical, count: 1},
		{deviceID: 2, ruleID: second.ID, level: hostrules.High, count: 3},
		{deviceID: 2, ruleID: "nonexistent.rule", level: hostrules.Critical, count: 10},
		{deviceID: 1, ruleID: first.ID, level: hostrules.Low, count: 0},
	}
	matrix := aggregateHostCategoryMatrix(rows, names)
	if len(matrix) != 2 {
		t.Fatalf("len(matrix) = %d, want 2: %+v", len(matrix), matrix)
	}
	if matrix[0].DeviceName != "db-01" || matrix[0].Category != second.Category || matrix[0].OpenCount != 3 || matrix[0].MaxLevel != hostrules.High {
		t.Fatalf("matrix[0] = %+v", matrix[0])
	}
	if matrix[1].DeviceName != "web-01" || matrix[1].Category != first.Category || matrix[1].OpenCount != 3 || matrix[1].MaxLevel != hostrules.Critical {
		t.Fatalf("matrix[1] = %+v", matrix[1])
	}

	if score := computeComplianceScore(complianceSummary{ScannedHosts: 0, TotalHosts: 2, CriticalOpen: 1}); score != nil {
		t.Fatalf("expected nil score with 0 scanned hosts, got %v", *score)
	}
	if score := computeComplianceScore(complianceSummary{ScannedHosts: 2, TotalHosts: 2}); score == nil || *score != 100 {
		t.Fatalf("expected 100 with no open findings, got %v", score)
	}
	s := computeComplianceScore(complianceSummary{
		ScannedHosts: 2, TotalHosts: 3, CriticalOpen: 1, HighOpen: 2, MediumOpen: 1, LowOpen: 2,
	})
	if s == nil || *s != 77 {
		t.Fatalf("expected score 77, got %v", s)
	}
	if clamped := computeComplianceScore(complianceSummary{ScannedHosts: 1, CriticalOpen: 10}); clamped == nil || *clamped != 0 {
		t.Fatalf("expected clamped score 0, got %v", clamped)
	}
}

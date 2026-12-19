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

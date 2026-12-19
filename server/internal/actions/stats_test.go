package actions

import (
	"testing"
	"time"
)

func TestActionsStatsHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"14", 14, true},
		{"30", 30, true},
		{"15", 0, false},
		{"invalid", 0, false},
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

	viewerSources := initialSourceMap(false)
	if _, leaked := viewerSources["managed"]; leaked {
		t.Fatal("non-admin source map must not include managed")
	}
	if allowManagedSource("managed", false) {
		t.Fatal("non-admin must not allow managed source")
	}
	adminSources := initialSourceMap(true)
	if _, ok := adminSources["managed"]; !ok {
		t.Fatal("admin source map must include managed")
	}
	if !allowManagedSource("managed", true) {
		t.Fatal("admin must allow managed source")
	}

	cell := buildRiskSourceCell("high", "ai", 10, 2, 1)
	if cell.FrictionRate != 0.3 {
		t.Fatalf("friction rate = %v, want 0.3", cell.FrictionRate)
	}
	emptyCell := buildRiskSourceCell("low", "manual", 0, 0, 0)
	if emptyCell.FrictionRate != 0 {
		t.Fatalf("empty friction rate = %v, want 0", emptyCell.FrictionRate)
	}
}

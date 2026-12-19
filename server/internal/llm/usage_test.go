package llm

import (
	"testing"
	"time"
)

func TestParseUsageDays(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{"", 14, true},
		{"7", 7, true},
		{"14", 14, true},
		{"30", 30, true},
		{"0", 0, false},
		{"1", 0, false},
		{"90", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseUsageDays(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("parseUsageDays(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildDayBucketsAndUsageHelpers(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	idx, starts, ends, labels := buildDayBuckets(now, loc, 7)
	if len(idx) != 7 || len(starts) != 7 || len(ends) != 7 || len(labels) != 7 {
		t.Fatalf("unexpected bucket lengths: %d %d %d %d", len(idx), len(starts), len(ends), len(labels))
	}
	if labels[0] != "2026-12-13" || labels[6] != "2026-12-19" {
		t.Fatalf("unexpected labels: %v", labels)
	}
	for i := range 7 {
		if idx[i] != int32(i) {
			t.Fatalf("idx[%d] = %d", i, idx[i])
		}
		if !ends[i].Equal(starts[i].AddDate(0, 0, 1)) {
			t.Fatalf("bucket %d span invalid: %s..%s", i, starts[i], ends[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Fatalf("bucket %d gap: prev end %s vs start %s", i, ends[i-1], starts[i])
		}
	}

	uncached, nonThink := splitUsageTokens(100, 60, 20, 40, 15)
	if uncached != 20 || nonThink != 25 {
		t.Fatalf("splitUsageTokens = (%d, %d), want (20, 25)", uncached, nonThink)
	}
	uncachedClamp, nonThinkClamp := splitUsageTokens(50, 40, 20, 10, 20)
	if uncachedClamp != 0 || nonThinkClamp != 0 {
		t.Fatalf("expected clamp to 0, got (%d, %d)", uncachedClamp, nonThinkClamp)
	}

	if got := cacheHitRatio(0, 0); got != nil {
		t.Fatalf("expected nil ratio when no reported input, got %v", *got)
	}
	ratio := cacheHitRatio(75, 100)
	if ratio == nil || *ratio != 0.75 {
		t.Fatalf("expected 0.75, got %v", ratio)
	}
}

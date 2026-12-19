package notify

import (
	"testing"
	"time"
)

func TestDeliverySummaryHelpers(t *testing.T) {
	cases := []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"7", 7, true},
		{"30", 30, true},
		{"365", 365, true},
		{"0", 0, false},
		{"-1", 0, false},
		{"366", 0, false},
		{"nope", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseDeliverySummaryDays(tc.raw)
		if got != tc.days || ok != tc.ok {
			t.Errorf("parseDeliverySummaryDays(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.days, tc.ok)
		}
	}

	if loc, name := deliverySummaryLocation(nil); loc != time.UTC || name != "UTC" {
		t.Fatalf("deliverySummaryLocation(nil) = (%v, %q), want UTC", loc, name)
	}
	if got := channelSuccessRate(0, 0); got != nil {
		t.Fatalf("channelSuccessRate(0, 0) = %v, want nil", *got)
	}
	if got := channelSuccessRate(3, 1); got == nil || *got != 0.75 {
		t.Fatalf("channelSuccessRate(3, 1) = %v, want 0.75", got)
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, cst)
	idx, starts, ends, labels := buildDayBuckets(now, cst, 14)
	if len(idx) != 14 || labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("unexpected buckets: len=%d labels=%v", len(idx), labels)
	}
	for i := range idx {
		if int(idx[i]) != i || !ends[i].After(starts[i]) {
			t.Errorf("invalid bucket %d: %v..%v", i, starts[i], ends[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d and %d", i-1, i)
		}
	}
}

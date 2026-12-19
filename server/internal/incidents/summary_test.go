package incidents

import (
	"testing"
	"time"
)

func TestSummaryDaysAndBuckets(t *testing.T) {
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
		{"abc", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseSummaryDays(tc.raw)
		if got != tc.days || ok != tc.ok {
			t.Errorf("parseSummaryDays(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.days, tc.ok)
		}
	}

	loc, name := summaryLocation("Local")
	if loc != time.UTC || name != "UTC" {
		t.Fatalf("summaryLocation(Local) = (%v, %q), want UTC", loc, name)
	}
	if loc, name = summaryLocation("Invalid/Zone"); loc != time.UTC || name != "UTC" {
		t.Fatalf("summaryLocation(Invalid/Zone) = (%v, %q), want UTC", loc, name)
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, cst)
	idx, starts, ends, labels := buildDayBuckets(now, cst, 14)
	if len(idx) != 14 || len(starts) != 14 || len(ends) != 14 || len(labels) != 14 {
		t.Fatalf("unexpected bucket lengths: %d %d %d %d", len(idx), len(starts), len(ends), len(labels))
	}
	if labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("labels bounds = %s..%s, want 2026-12-06..2026-12-19", labels[0], labels[13])
	}
	for i := range idx {
		if int(idx[i]) != i {
			t.Errorf("idx[%d] = %d", i, idx[i])
		}
		if !ends[i].After(starts[i]) {
			t.Errorf("bucket %d end %v not after start %v", i, ends[i], starts[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d end %v and bucket %d start %v", i-1, ends[i-1], i, starts[i])
		}
	}
}

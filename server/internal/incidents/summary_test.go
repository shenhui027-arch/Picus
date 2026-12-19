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

	dows, hours, slotStarts, slotEnds := buildWeekHourSlots(starts, ends, cst)
	if len(dows) != 14*24 || len(hours) != 14*24 || len(slotStarts) != 14*24 || len(slotEnds) != 14*24 {
		t.Fatalf("unexpected slot lengths: %d %d %d %d", len(dows), len(hours), len(slotStarts), len(slotEnds))
	}
	// 2026-12-06 is Sunday -> dow 6 under Mon=0..Sun=6
	if dows[0] != 6 || hours[0] != 0 {
		t.Fatalf("first slot (dow, hour) = (%d, %d), want (6, 0)", dows[0], hours[0])
	}
	// 2026-12-19 is Saturday -> dow 5
	if dows[len(dows)-1] != 5 || hours[len(hours)-1] != 23 {
		t.Fatalf("last slot (dow, hour) = (%d, %d), want (5, 23)", dows[len(dows)-1], hours[len(hours)-1])
	}
	for i := 1; i < len(slotStarts); i++ {
		if !slotStarts[i].Equal(slotEnds[i-1]) {
			t.Fatalf("gap between slot %d and %d", i-1, i)
		}
	}

	grid := fillStormHeatmap([]StormHeatmapCell{{DOW: 2, Hour: 14, Count: 7}})
	if len(grid) != 168 {
		t.Fatalf("grid length = %d, want 168", len(grid))
	}
	if grid[2*24+14].Count != 7 || grid[0].Count != 0 {
		t.Fatalf("unexpected grid counts: target=%+v zero=%+v", grid[2*24+14], grid[0])
	}
}

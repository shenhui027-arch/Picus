package timeutil

import (
	"testing"
	"time"
)

func TestDayBuckets(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 19, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		now         time.Time
		loc         *time.Location
		days        int
		first, last string
		middleHours int
	}{
		{"week", now, shanghai, 7, "2026-12-13", "2026-12-19", 24},
		{"fortnight", now, shanghai, 14, "2026-12-06", "2026-12-19", 24},
		{"month", now, shanghai, 30, "2026-11-20", "2026-12-19", 24},
		{"nil means UTC", now.In(shanghai), nil, 1, "2026-12-18", "2026-12-18", 24},
		{"spring", time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC), newYork, 3, "2026-03-07", "2026-03-09", 23},
		{"fall", time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), newYork, 3, "2026-10-31", "2026-11-02", 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx, starts, ends, labels := DayBuckets(tc.now, tc.loc, tc.days)
			if len(idx) != tc.days || len(starts) != tc.days || len(ends) != tc.days || len(labels) != tc.days {
				t.Fatalf("unexpected lengths: %d %d %d %d", len(idx), len(starts), len(ends), len(labels))
			}
			if labels[0] != tc.first || labels[tc.days-1] != tc.last {
				t.Fatalf("unexpected labels: %v", labels)
			}
			loc := tc.loc
			if loc == nil {
				loc = time.UTC
			}
			for i, start := range starts {
				midnight, err := time.ParseInLocation(time.DateOnly, labels[i], loc)
				if err != nil || idx[i] != int32(i) || start != midnight || ends[i] != midnight.AddDate(0, 0, 1) {
					t.Fatalf("bad bucket %d: %d %q %v..%v", i, idx[i], labels[i], start, ends[i])
				}
				if i > 0 && start != ends[i-1] {
					t.Fatalf("gap at %v", start)
				}
			}
			mid := tc.days / 2
			if got := ends[mid].Sub(starts[mid]); got != time.Duration(tc.middleHours)*time.Hour {
				t.Fatalf("day %s lasts %v, want %dh", labels[mid], got, tc.middleHours)
			}
		})
	}
}

func TestParseStatsDays(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true}, {"14", 14, true}, {"30", 30, true},
		{"1", 0, false}, {"7", 0, false}, {"15", 0, false}, {"90", 0, false},
		{"014", 0, false}, {" 14", 0, false}, {"abc", 0, false},
	} {
		if days, ok := ParseStatsDays(tc.raw); days != tc.days || ok != tc.ok {
			t.Errorf("ParseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}
}

package mcp

import (
	"testing"
	"time"
)

func TestParseStatsDays(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{"", 14, true},
		{"7", 7, true},
		{"14", 14, true},
		{"30", 30, true},
		{"3", 0, false},
		{"90", 0, false},
		{"bad", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseStatsDays(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildDayBuckets(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	idx, starts, ends, labels := buildDayBuckets(now, loc, 14)
	if len(idx) != 14 || len(starts) != 14 || len(ends) != 14 || len(labels) != 14 {
		t.Fatalf("unexpected lengths: %d %d %d %d", len(idx), len(starts), len(ends), len(labels))
	}
	if labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("unexpected labels: %s..%s", labels[0], labels[13])
	}
	for i := range 14 {
		if idx[i] != int32(i) {
			t.Fatalf("idx[%d] = %d", i, idx[i])
		}
		if !ends[i].Equal(starts[i].AddDate(0, 0, 1)) {
			t.Fatalf("bucket %d invalid span: %s..%s", i, starts[i], ends[i])
		}
		if i > 0 && !starts[i].Equal(ends[i-1]) {
			t.Fatalf("bucket %d gap: %s vs %s", i, ends[i-1], starts[i])
		}
	}
}

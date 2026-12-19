package home

import (
	"slices"
	"testing"
	"time"

	"picus/internal/auth"
)

func TestChangesSummaryHelpers(t *testing.T) {
	cases := []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 7, true},
		{"7", 7, true},
		{"30", 30, true},
		{"365", 365, true},
		{"0", 0, false},
		{"-3", 0, false},
		{"366", 0, false},
		{"bad", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseChangesSummaryDays(tc.raw)
		if got != tc.days || ok != tc.ok {
			t.Errorf("parseChangesSummaryDays(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.days, tc.ok)
		}
	}

	if _, _, ok := parseChangesSummaryLocation("Local"); ok {
		t.Fatal("Local timezone must be rejected")
	}
	if _, _, ok := parseChangesSummaryLocation("Mars/Base"); ok {
		t.Fatal("invalid timezone must be rejected")
	}
	if loc, name, ok := parseChangesSummaryLocation(""); !ok || loc != time.UTC || name != "UTC" {
		t.Fatalf("empty tz = (%v, %q, %v), want UTC", loc, name, ok)
	}

	viewerActions := allowedConfigActions(auth.User{Role: "viewer"})
	adminActions := allowedConfigActions(auth.User{Role: "admin"})
	if slices.Contains(viewerActions, "datasource.update") {
		t.Fatal("viewer must not count admin-only config actions")
	}
	if !slices.Contains(viewerActions, "workflow.enable") || !slices.Contains(adminActions, "datasource.update") {
		t.Fatal("expected viewer and admin config action lists to include authorized actions")
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, cst)
	idx, starts, ends, labels := buildDayBuckets(now, cst, 7)
	if len(idx) != 7 || labels[0] != "2026-12-13" || labels[6] != "2026-12-19" {
		t.Fatalf("unexpected 7d buckets: len=%d labels=%v", len(idx), labels)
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

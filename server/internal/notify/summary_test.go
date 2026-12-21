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
}

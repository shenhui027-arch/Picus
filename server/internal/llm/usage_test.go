package llm

import "testing"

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

func TestUsageHelpers(t *testing.T) {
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

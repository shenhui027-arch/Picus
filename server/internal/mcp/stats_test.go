package mcp

import "testing"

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

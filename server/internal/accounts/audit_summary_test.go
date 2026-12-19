package accounts

import (
	"testing"
	"time"

	"picus/internal/auth"
)

func TestParseAuditSummaryRange(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "7d", true},
		{"1h", "1h", true},
		{"24h", "24h", true},
		{"7d", "7d", true},
		{"30d", "30d", true},
		{"all", "", false},
		{"90d", "", false},
	}
	for _, tc := range cases {
		got, ok := parseAuditSummaryRange(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("parseAuditSummaryRange(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildAndSummarizeAuditBuckets(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	now := time.Date(2026, 12, 19, 13, 37, 0, 0, loc)

	for _, tc := range []struct {
		rng      string
		wantUnit string
		wantLen  int
	}{
		{"1h", "5m", 12},
		{"24h", "1h", 24},
		{"7d", "day", 7},
		{"30d", "day", 30},
	} {
		unit, defs := buildAuditBuckets(now, loc, tc.rng)
		if unit != tc.wantUnit || len(defs) != tc.wantLen {
			t.Fatalf("range %s: got (%s, %d), want (%s, %d)", tc.rng, unit, len(defs), tc.wantUnit, tc.wantLen)
		}
		for i := 1; i < len(defs); i++ {
			if !defs[i].start.Equal(defs[i-1].end) {
				t.Fatalf("range %s bucket %d discontinuity: %s vs %s", tc.rng, i, defs[i-1].end, defs[i].start)
			}
		}
	}

	unit, defs := buildAuditBuckets(now, loc, "7d")
	entries := []auth.AuditEntry{
		{ID: 1, At: defs[0].start.Add(time.Hour), Actor: "admin", Action: "llm.model.update", Source: "10.0.0.1"},
		{ID: 2, At: defs[0].start.Add(2 * time.Hour), Actor: "admin", Action: "llm.provider.test", Source: "10.0.0.1"},
		{ID: 3, At: defs[6].start.Add(3 * time.Hour), Actor: "alice", Action: "login", Source: "10.0.0.2"},
		{ID: 4, At: defs[0].start.Add(-time.Minute), Actor: "old", Action: "user.create", Source: "10.0.0.9"},
	}
	res := summarizeAuditEntries("7d", unit, defs, entries)
	if res.Buckets[0].Total != 2 || res.Buckets[0].ByModule["llm"] != 2 {
		t.Fatalf("bucket 0 mismatch: %+v", res.Buckets[0])
	}
	if res.Buckets[6].Total != 1 || res.Buckets[6].ByModule["login"] != 1 {
		t.Fatalf("bucket 6 mismatch: %+v", res.Buckets[6])
	}
	if len(res.Modules) != 2 || res.Modules[0] != "llm" || res.Modules[1] != "login" {
		t.Fatalf("unexpected modules: %v", res.Modules)
	}
	if len(res.Actors) != 2 || res.Actors[0].Key != "admin" || res.Actors[0].Count != 2 {
		t.Fatalf("unexpected actors: %+v", res.Actors)
	}
	if len(res.Actions) != 3 {
		t.Fatalf("unexpected actions: %+v", res.Actions)
	}
	if len(res.Sources) != 2 || res.Sources[0].Key != "10.0.0.1" || res.Sources[0].Count != 2 {
		t.Fatalf("unexpected sources: %+v", res.Sources)
	}
	if got := actionModulePrefix(".leading"); got != "other" {
		t.Fatalf("actionModulePrefix(.leading) = %q, want other", got)
	}
	if got := actionModulePrefix("mcp.server.create"); got != "mcp" {
		t.Fatalf("actionModulePrefix(mcp.server.create) = %q, want mcp", got)
	}
}

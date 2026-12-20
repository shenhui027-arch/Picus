package actions

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestActionsStatsHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		days int
		ok   bool
	}{
		{"", 14, true},
		{"14", 14, true},
		{"30", 30, true},
		{"15", 0, false},
		{"invalid", 0, false},
	} {
		days, ok := parseStatsDays(tc.raw)
		if days != tc.days || ok != tc.ok {
			t.Errorf("parseStatsDays(%q) = (%d, %v), want (%d, %v)", tc.raw, days, ok, tc.days, tc.ok)
		}
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 19, 13, 30, 0, 0, loc)
	_, starts, ends, labels := buildDayBuckets(now, loc, 14)
	if labels[0] != "2026-12-06" || labels[13] != "2026-12-19" {
		t.Fatalf("labels = %s..%s", labels[0], labels[len(labels)-1])
	}
	for i := 1; i < len(starts); i++ {
		if !starts[i].Equal(ends[i-1]) {
			t.Errorf("gap between bucket %d and %d", i-1, i)
		}
	}

	viewerSources := initialSourceMap(false)
	if _, leaked := viewerSources["managed"]; leaked {
		t.Fatal("non-admin source map must not include managed")
	}
	if allowManagedSource("managed", false) {
		t.Fatal("non-admin must not allow managed source")
	}
	adminSources := initialSourceMap(true)
	if _, ok := adminSources["managed"]; !ok {
		t.Fatal("admin source map must include managed")
	}
	if !allowManagedSource("managed", true) {
		t.Fatal("admin must allow managed source")
	}

	cell := buildRiskSourceCell("high", "ai", 10, 2, 1)
	if cell.FrictionRate != 0.3 {
		t.Fatalf("friction rate = %v, want 0.3", cell.FrictionRate)
	}
	emptyCell := buildRiskSourceCell("low", "manual", 0, 0, 0)
	if emptyCell.FrictionRate != 0 {
		t.Fatalf("empty friction rate = %v, want 0", emptyCell.FrictionRate)
	}
}

// Commit a decision from a second connection after the first result was read.
type afterFirstStatsRead struct {
	update func()
}

func (tr *afterFirstStatsRead) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (tr *afterFirstStatsRead) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if tr.update != nil && data.CommandTag.Select() {
		tr.update()
		tr.update = nil
	}
}

func TestStatsKeepsSiteDayAndSnapshotAcrossDecision(t *testing.T) {
	e := newEnv(t)
	headers := e.login("stats-alice", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", `{"action":"diag.collect","device_id":3,"reason":"check"}`, headers)
	// Make the site's date differ from the process date on any test host.
	now := time.Now()
	zone := time.FixedZone("east", 14*3600)
	if now.In(zone).Day() == now.Day() {
		zone = time.FixedZone("west", -12*3600)
	}
	e.module.SetStatsLocation(zone)
	cfg := testPool.Config()
	cfg.ConnConfig.Tracer = &afterFirstStatsRead{update: func() {
		if _, err := testPool.Exec(t.Context(), "UPDATE action_requests SET status='approved' WHERE status='pending'"); err != nil {
			t.Error(err)
		}
	}}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	e.module.pool = pool

	for _, want := range []float64{1, 0} {
		stats := e.expect(http.StatusOK, "GET", "/api/v1/approvals/stats", "", headers)
		daily := stats["daily"].([]any)
		last := daily[len(daily)-1].(map[string]any)
		funnel := stats["funnel"].(map[string]any)
		if last["date"] != now.In(zone).Format(time.DateOnly) || last["pending"] != want || funnel["pending"] != want || funnel["approved"] != 1-want {
			t.Fatalf("want %v pending: last day=%v, funnel=%v", want, last, funnel)
		}
	}
}

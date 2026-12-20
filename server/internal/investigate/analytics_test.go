package investigate

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestAnalyticsLinksExactReportAndCountsOnlyInWindowInvestigations(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	now := time.Date(2098, 1, 14, 12, 0, 0, 0, time.UTC)
	for i, delay := range []time.Duration{time.Minute, 2 * time.Minute, 60 * time.Minute, 5 * time.Minute} {
		var incident int64
		end := now.Add(delay)
		if err := testPool.QueryRow(ctx, `INSERT INTO incidents
			(group_key,title,severity,status,started_at,last_seen_at,resolved_at)
			VALUES ($1, 'test', 'P3', 'resolved', $2, $3, $3) RETURNING id`,
			fmt.Sprintf("analytics-%d", i), now, end).Scan(&incident); err != nil {
			t.Fatal(err)
		}
		// All incidents have a later follow-up. Only the first three had an
		// investigation before recovery, even if the fourth was queued early.
		for _, start := range []time.Time{now, end.Add(time.Minute)} {
			if i == 3 && start == now {
				start = end
			}
			if _, err := testPool.Exec(ctx, `WITH run AS (
				INSERT INTO agent_runs (kind,status,steps,started_at)
				VALUES ('investigation','completed',1,$2) RETURNING id
			) INSERT INTO investigation_reports
				(incident_id,trigger,status,run_id,created_at,started_at)
				SELECT $1,'auto','inconclusive',id,$3,$2 FROM run`, incident, start, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := testModule.analytics(ctx, now.Add(2*time.Hour), time.UTC, "UTC", 7)
	if err != nil {
		t.Fatal(err)
	}
	c := got.MTTRComparison
	if c.WithAICount != 3 || c.WithoutAICount != 1 || c.WithAIAvgMS == nil || *c.WithAIAvgMS != 21*60000 ||
		c.WithAIP50MS == nil || *c.WithAIP50MS != 2*60000 || len(got.ScatterRuns) != 8 {
		t.Fatalf("MTTR %+v, scatter count %d", c, len(got.ScatterRuns))
	}
	for _, point := range got.ScatterRuns {
		if point.DrillURL != fmt.Sprintf("/incidents/%d?report=%d", point.IncidentID, point.ReportID) {
			t.Fatalf("wrong report link %q", point.DrillURL)
		}
	}
}

func TestParseAnalyticsParams(t *testing.T) {
	if d, ok := parseAnalyticsDays(""); !ok || d != defaultAnalyticsDays {
		t.Fatalf("default days = (%d, %v)", d, ok)
	}
	for _, raw := range []string{"7", "14", "30"} {
		if _, ok := parseAnalyticsDays(raw); !ok {
			t.Fatalf("expected %s to be accepted", raw)
		}
	}
	if _, ok := parseAnalyticsDays("90"); ok {
		t.Fatal("expected 90 to be rejected")
	}
	if _, _, ok := parseAnalyticsLocation("Local", nil); ok {
		t.Fatal("expected Local to be rejected")
	}
	if loc, tz, ok := parseAnalyticsLocation("", time.Local); !ok || loc != time.UTC || tz != "UTC" {
		t.Fatalf("expected UTC fallback when default is Local, got %v %q %v", loc, tz, ok)
	}
	if r := ratioOpt(0, 0); r != nil {
		t.Fatalf("expected nil ratio for zero denominator, got %v", *r)
	}
	if r := ratioOpt(3, 4); r == nil || *r != 0.75 {
		t.Fatalf("expected 0.75, got %v", r)
	}
}

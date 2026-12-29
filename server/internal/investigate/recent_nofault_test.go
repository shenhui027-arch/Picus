package investigate

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// An alert an investigation just found reflects no fault, back on its own, is not investigated
// automatically again; a finding that was rejected, or is long enough ago, does not hold it back.
func TestRecentNoFaultSkipsTheSameAlert(t *testing.T) {
	ctx := context.Background()
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("flagd") }))
	service := unique("flagd")
	start := time.Now().Add(-14 * time.Minute)
	id := alert(t, "ServiceHighErrorRate", start, false, "service", service, "severity", "critical")
	settled(t, id)
	// The alerts below are dated back; so is what was written before them.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET created_at = now() - interval '20 minutes',
		finished_at = now() - interval '18 minutes' WHERE incident_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	var reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, no_fault, evidence, created_at, finished_at)
		VALUES ($1, 'auto', 'awaiting_review', '低流量下的比值放大', '[{"finding":"请求量低"}]',
			now() - interval '13 minutes', now() - interval '10 minutes') RETURNING id`, id).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	round := 0
	reports := func() int {
		var n int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM investigation_reports WHERE incident_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	again := func() Report {
		t.Helper()
		before := reports()
		alert(t, "ServiceHighErrorRate", start.Add(time.Duration(round)*2*time.Minute), true, "service", service, "severity", "critical")
		round++
		if got := alert(t, "ServiceHighErrorRate", start.Add(time.Duration(round)*2*time.Minute), false, "service", service, "severity", "critical"); got != id {
			t.Fatalf("the alert opened incident %d, want reopening of %d", got, id)
		}
		waitUntil(t, "a report for the new round", func() bool { return reports() > before })
		r := latest(t, id).Report
		if r == nil {
			t.Fatal("no report")
		}
		return *r
	}
	if r := again(); r.Status != StatusSkipped || r.ReasonCode != "recent_no_fault" ||
		r.ReasonParams["report"] != float64(reportID) || r.ReasonParams["minutes"] != float64(10) {
		t.Fatalf("back soon after a no-fault finding: %+v", r)
	}

	found := func() bool {
		t.Helper()
		var r *noFaultReport
		if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
			var err error
			r, err = recentNoFault(ctx, tx, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return r != nil
	}
	// An older finding must not take over when the latest report is rejected.
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, no_fault, created_at, finished_at)
		VALUES ($1, 'manual', 'confirmed', '旧判断', now() - interval '17 minutes', now() - interval '15 minutes')`, id); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		action, status string
		effective      bool
	}{
		{"confirm", StatusConfirmed, true},
		{"unreview", StatusAwaitingReview, true},
		{"reject", StatusRejected, false},
		{"unreview", StatusAwaitingReview, true},
	} {
		path := fmt.Sprintf("/api/v1/investigations/%d/%s", reportID, tc.action)
		status, raw := api(t, "operator", "POST", path, map[string]string{})
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.action, status, raw)
		}
		report := decode[Report](t, raw)
		if report.Status != tc.status || report.NoFault != "低流量下的比值放大" ||
			len(report.Evidence) != 1 || report.Evidence[0].Finding != "请求量低" || found() != tc.effective {
			t.Fatalf("%s: wrong verdict or lost evidence: %+v", tc.action, report)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET finished_at = now() - $2::interval WHERE incident_id = $1`,
		id, fmt.Sprintf("%d seconds", int((noFaultQuiet+time.Minute).Seconds()))); err != nil {
		t.Fatal(err)
	}
	if found() {
		t.Fatal("a no-fault finding long ago still holds the alert back")
	}
}

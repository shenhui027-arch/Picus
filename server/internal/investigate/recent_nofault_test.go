package investigate

import (
	"context"
	"fmt"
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
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET created_at = now() - interval '20 minutes' WHERE incident_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	var reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, no_fault, created_at, finished_at)
		VALUES ($1, 'auto', 'awaiting_review', '低流量下的比值放大', now() - interval '13 minutes', now() - interval '10 minutes') RETURNING id`, id).Scan(&reportID); err != nil {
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
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'rejected' WHERE id = $1`, reportID); err != nil {
		t.Fatal(err)
	}
	if found() {
		t.Fatal("a rejected no-fault finding still holds the alert back")
	}
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'confirmed', finished_at = now() - $2::interval WHERE id = $1`,
		reportID, fmt.Sprintf("%d seconds", int((noFaultQuiet+time.Minute).Seconds()))); err != nil {
		t.Fatal(err)
	}
	if found() {
		t.Fatal("a no-fault finding long ago still holds the alert back")
	}
}

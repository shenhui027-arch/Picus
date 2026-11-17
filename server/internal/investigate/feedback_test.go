package investigate

import (
	"context"
	"strings"
	"testing"
)

// A correction of a report is written as the experience a rejection with that note would leave; a
// report without a root cause, or none at all, makes none.
func TestCorrectionCase(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	incidentID := fire(t, "P3")
	var report, inconclusive int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, object)
		VALUES ($1, 'manual', 'confirmed', 'db-main 连接耗尽', 'db-main') RETURNING id`, incidentID).Scan(&report); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'inconclusive') RETURNING id`,
		incidentID).Scan(&inconclusive); err != nil {
		t.Fatal(err)
	}
	if ok, err := testModule.HasReport(ctx, report); err != nil || !ok {
		t.Fatalf("has report: %v %v", ok, err)
	}
	if ok, err := testModule.HasReport(ctx, report+100); err != nil || ok {
		t.Fatalf("has missing report: %v %v", ok, err)
	}

	c, ok, err := testModule.CorrectionCase(ctx, report, "连接数正常，是\n慢查询", "王工")
	if err != nil || !ok {
		t.Fatalf("case: %v %v", ok, err)
	}
	if !c.Rejected || c.ReportID != report || c.IncidentID != incidentID || !strings.HasPrefix(c.Title, "被驳回的调查结论") ||
		!strings.Contains(c.Markdown, "- 当时的结论（已被人否定）：db-main 连接耗尽\n") || !strings.Contains(c.Markdown, "- 否定的原因与更正：连接数正常，是 慢查询\n") ||
		!strings.Contains(c.Markdown, "否定人 王工") || !strings.Contains(c.Markdown, "- 服务：api") {
		t.Fatalf("case: %+v", c)
	}
	for _, id := range []int64{inconclusive, report + 100} {
		if _, ok, err := testModule.CorrectionCase(ctx, id, "更正", "王工"); err != nil || ok {
			t.Fatalf("report %d: %v %v", id, ok, err)
		}
	}
}

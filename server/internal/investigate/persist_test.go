package investigate

import (
	"context"
	"testing"
	"time"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestP4PersistenceFollowsAutoSettings(t *testing.T) {
	if !persistable("P4", []string{"P1", "P2"}) || persistable("P4", []string{"P4"}) || persistable("P4", nil) {
		t.Fatal("P4 should use persistence only when it is below the enabled levels")
	}
}

// persistNow runs one look for low-severity incidents that stayed unresolved, as the periodic job does.
func persistNow(t *testing.T) {
	t.Helper()
	if err := testModule.persisted(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func timelineCount(t *testing.T, incidentID int64, code string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM incident_timeline WHERE incident_id = $1 AND code = $2`,
		incidentID, code).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A P3 that stays unresolved investigation.persist_after gets its group investigated automatically, once,
// under the hourly budget, saying why on the report and on the incident's timeline. So does a P4.
func TestUnresolvedLowSeverityIsInvestigated(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("orders") }))
	testModule.SetPersistAfter(15 * time.Minute)
	start := time.Now().Add(-16 * time.Minute)
	lag := alert(t, "ConsumerLagHigh", start, false, "service", unique("orders"), "severity", "warning")
	info := alert(t, "ConsumerLagGrowing", start, false, "service", unique("payments"), "severity", "info")
	infoSkip := settled(t, info)
	if infoSkip.Status != StatusSkipped || infoSkip.ReasonCode != "severity_off" {
		t.Fatalf("P4 investigated before the persistence check: %+v", infoSkip)
	}
	skip := settled(t, lag)
	if skip.Status != StatusSkipped || skip.ReasonCode != "severity_off" || skip.ReasonParams["variant"] != "impact_persist" || skip.ReasonParams["persist_minutes"] != float64(15) {
		t.Fatalf("before: %+v", skip)
	}
	used := usedThisHour(t)

	persistNow(t)
	report := settled(t, lag)
	if report.Trigger != "auto" || report.Status == StatusSkipped || report.ID == skip.ID {
		t.Fatalf("not investigated: %+v", report)
	}
	if report.ReasonParams[paramPersisted] != float64(lag) || report.ReasonParams[paramAdmitted] != admittedPersist {
		t.Fatalf("report does not say why: %+v", report.ReasonParams)
	}
	if minutes, _ := report.ReasonParams[paramPersistMinutes].(float64); minutes < 15 {
		t.Fatalf("persisted for %v minutes", report.ReasonParams[paramPersistMinutes])
	}
	if got := timelineCount(t, lag, TimelineInvestigationPersisted); got != 1 {
		t.Fatalf("timeline lines: %d", got)
	}
	if r := settled(t, info); r.Status == StatusSkipped || r.ID == infoSkip.ID || r.ReasonParams[paramPersisted] != float64(info) {
		t.Fatalf("P4 persistence did not trigger investigation: %+v", r)
	}
	if got := usedThisHour(t); got != used+2 {
		t.Fatalf("hourly budget: %d, was %d", got, used)
	}

	persistNow(t)
	if got := len(groupReportsOf(t, lag)); got != 2 {
		t.Fatalf("investigated again: %d reports", got)
	}
	if got := len(groupReportsOf(t, info)); got != 2 {
		t.Fatalf("P4 has %d reports after retry, want 2", got)
	}
}

// Only an episode unresolved all along counts: one that recovered within persist_after, and one that
// fired again since, are not investigated, however long ago the first began.
func TestFlappingLowSeverityIsNotInvestigated(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("orders") }))
	testModule.SetPersistAfter(15 * time.Minute)
	service := unique("orders")
	start := time.Now().Add(-30 * time.Minute)
	lag := alert(t, "ConsumerLagHigh", start, false, "service", service, "severity", "warning")
	alertUntil(t, "ConsumerLagHigh", start, start.Add(10*time.Minute), "service", service, "severity", "warning")
	persistNow(t)
	if got := len(groupReportsOf(t, lag)); got != 1 {
		t.Fatalf("recovered after 10 minutes: %d reports", got)
	}
	alert(t, "ConsumerLagHigh", time.Now().Add(-5*time.Minute), false, "service", service, "severity", "warning")
	persistNow(t)
	reports := groupReportsOf(t, lag)
	for _, r := range reports {
		if r.Status != StatusSkipped {
			t.Fatalf("fired again 5 minutes ago: %+v", reports)
		}
	}
	if got := timelineCount(t, lag, TimelineInvestigationPersisted); got != 0 {
		t.Fatalf("timeline lines: %d", got)
	}
}

// A group investigated after its P3 was skipped is not investigated again when the P3 stays unresolved.
func TestInvestigatedGroupIsNotInvestigatedAgain(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("node") }))
	testModule.SetPersistAfter(15 * time.Minute)
	host := unique("node")
	start := time.Now().Add(-20 * time.Minute)
	low := alert(t, "HighLoad", start, false, "host", host, "severity", "warning")
	if r := settled(t, low); r.Status != StatusSkipped || r.ReasonCode != "severity_off" {
		t.Fatalf("low: %+v", r)
	}
	high := alert(t, "HostDown", start.Add(time.Minute), false, "host", host, "severity", "critical")
	if r := settled(t, high); r.Trigger != "auto" || r.Status == StatusSkipped {
		t.Fatalf("high: %+v", r)
	}
	used := usedThisHour(t)
	persistNow(t)
	if got := len(groupReportsOf(t, low, high)); got != 2 {
		t.Fatalf("investigated again: %d reports", got)
	}
	if got := usedThisHour(t); got != used {
		t.Fatalf("hourly budget: %d, was %d", got, used)
	}
	if got := timelineCount(t, low, TimelineInvestigationPersisted); got != 0 {
		t.Fatalf("timeline lines: %d", got)
	}
}

func TestLargeGroupPersistenceFindsMembersPastDetailLimit(t *testing.T) {
	setup(t, nil)
	_, primary, last := largeGroup(t)
	putSettings(t, map[string]any{"enabled": false})
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, finished_at)
		VALUES ($1, 'manual', 'inconclusive', now())`, last); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{primary, last} {
		skip := persistSkip{IncidentID: id}
		if err := testPool.QueryRow(ctx, `UPDATE incidents SET severity = 'P3', status = 'firing', resolved_at = NULL
			WHERE id = $1 RETURNING started_at`, id).Scan(&skip.Episode); err != nil {
			t.Fatal(err)
		}
		if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, created_at)
			VALUES ($1, 'auto', 'skipped', 'severity_off', now() - interval '1 minute') RETURNING id, created_at`,
			id).Scan(&skip.ReportID, &skip.CreatedAt); err != nil {
			t.Fatal(err)
		}
		if err := testModule.persistOne(ctx, skip); err != nil {
			t.Fatal(err)
		}
		report, err := getReport(ctx, testPool, skip.ReportID)
		if err != nil || report.ReasonParams["persist_checked"] != "covered" {
			t.Fatalf("skip for member %d: %+v, err=%v", id, report, err)
		}
	}
}

// persist_after 0 turns the rule off, and the skip does not promise it.
func TestPersistAfterZeroIsOff(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("orders") }))
	lag := alert(t, "ConsumerLagHigh", time.Now().Add(-time.Hour), false, "service", unique("orders"), "severity", "warning")
	if r := settled(t, lag); r.Status != StatusSkipped || r.ReasonParams["variant"] != "impact" {
		t.Fatalf("skip: %+v", r)
	}
	persistNow(t)
	if got := len(groupReportsOf(t, lag)); got != 1 {
		t.Fatalf("investigated with persist_after 0: %d reports", got)
	}
}

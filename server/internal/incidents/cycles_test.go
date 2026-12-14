package incidents

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// cycles lists the incident's alert cycles, oldest first.
func (e *testEnv) cycles(incidentID int64) []AlertCycle {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT id, status, trigger_count FROM incident_alert_cycles
		WHERE incident_id = $1 ORDER BY id`, incidentID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []AlertCycle
	for rows.Next() {
		var c AlertCycle
		if err := rows.Scan(&c.ID, &c.Status, &c.TriggerCount); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// passStabilityWindow moves every resolving cycle past its stability window and settles it.
func (e *testEnv) passStabilityWindow() {
	e.t.Helper()
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE incident_alert_cycles SET resolve_after = now() - interval '1 second'
		WHERE status = 'resolving'`); err != nil {
		e.t.Fatal(err)
	}
	if err := e.service.SettleCycles(ctx); err != nil {
		e.t.Fatal(err)
	}
}

// One alert is one card: a retrigger inside the stability window counts on the same cycle, the
// cycle settles once the window passes quietly. A later firing starts a new cycle on the
// reopened incident within the fusion window, or on a new incident beyond it.
func TestAlertCycleCountsRetriggersAndSettlesAfterTheWindow(t *testing.T) {
	e := newEnv(t, testToken)
	first := firing("Disk", "fp1", t0, "severity", "warning", "instance", "node-1")
	e.mustSend(first)
	e.mustSend(resolved(first))
	again := firing("Disk", "fp1", t0.Add(5*time.Minute), "severity", "warning", "instance", "node-1")
	e.mustSend(again)
	inc := e.only()
	if got := e.cycles(inc.ID); len(got) != 1 || got[0].Status != "firing" || got[0].TriggerCount != 2 {
		t.Fatalf("cycles after a retrigger inside the window: %+v", got)
	}
	if n := len(e.changes.of(ChangeCycleOpened)); n != 1 {
		t.Fatalf("retrigger opened %d cycles, want 1", n)
	}

	e.mustSend(resolved(again))
	if got := e.cycles(inc.ID); len(got) != 1 || got[0].Status != "resolving" {
		t.Fatalf("cycles after recovery: %+v", got)
	}
	e.passStabilityWindow()
	// The first periodic sweep after startup must not queue a second notification.
	e.passStabilityWindow()
	settled := e.changes.of(ChangeCycleSettled)
	if got := e.cycles(inc.ID); len(got) != 1 || got[0].Status != "resolved" {
		t.Fatalf("cycles after the window: %+v", got)
	}
	if len(settled) != 1 || settled[0].Cycle.Status != "resolved" || settled[0].Cycle.TriggerCount != 2 ||
		settled[0].Cycle.ResolvedAt == nil || settled[0].Incident.ID != inc.ID {
		t.Fatalf("settled changes: %+v", settled)
	}

	within := firing("Disk", "fp1", t0.Add(8*time.Minute), "severity", "warning", "instance", "node-1")
	e.mustSend(within)
	if reopened := e.only(); reopened.ID != inc.ID || reopened.Status != StatusFiring {
		t.Fatalf("reopened incident: %+v", reopened)
	}
	opened := e.changes.of(ChangeCycleOpened)
	if got := e.cycles(inc.ID); len(opened) != 2 || len(got) != 2 || got[0].Status != "resolved" ||
		got[1].Status != "firing" || got[1].TriggerCount != 1 || got[1].ID != opened[1].Cycle.ID {
		t.Fatalf("cycles after reopening: %+v, opening changes: %+v", got, opened)
	}

	e.mustSend(resolved(within))
	e.passStabilityWindow()
	e.mustSend(firing("Disk", "fp1", t0.Add(30*time.Minute), "severity", "warning", "instance", "node-1"))
	if got := e.cycles(inc.ID); len(got) != 2 || got[0].Status != "resolved" || got[0].TriggerCount != 2 ||
		got[1].Status != "resolved" || got[1].TriggerCount != 1 {
		t.Fatalf("old cycles after a trigger past the fusion window: %+v", got)
	}
	opened = e.changes.of(ChangeCycleOpened)
	if len(opened) != 3 || opened[2].Incident.ID == inc.ID {
		t.Fatalf("cycle opened changes: %+v", opened)
	}
	if got := e.cycles(opened[2].Incident.ID); len(got) != 1 || got[0].ID != opened[2].Cycle.ID ||
		got[0].Status != "firing" || got[0].TriggerCount != 1 {
		t.Fatalf("new incident cycles: %+v", got)
	}
}

// The active alert list has an incident while its cycle fires or waits out the window, with the
// trigger count, and drops it once the cycle is settled.
func TestActiveAlertListFollowsTheCycle(t *testing.T) {
	e := newEnv(t, testToken)
	viewer := e.login("viewer", "viewer")
	active := func() []Incident {
		t.Helper()
		rec := e.do("GET", "/api/v1/incidents?activity=active", "", viewer)
		if rec.Code != http.StatusOK {
			t.Fatalf("active list: %d %s", rec.Code, rec.Body)
		}
		var body struct {
			Items []Incident `json:"items"`
			Total int        `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Total != len(body.Items) {
			t.Fatalf("total %d, %d items", body.Total, len(body.Items))
		}
		return body.Items
	}

	first := firing("Load", "fp1", t0, "severity", "critical", "instance", "node-1")
	again := firing("Load", "fp1", t0.Add(time.Minute), "severity", "critical", "instance", "node-1")
	e.mustSend(first)
	e.mustSend(resolved(first))
	e.mustSend(again)
	items := active()
	if len(items) != 1 || items[0].Activity == nil || items[0].Activity.Status != "firing" || items[0].Activity.TriggerCount != 2 {
		t.Fatalf("firing: %+v", items)
	}

	e.mustSend(resolved(again))
	items = active()
	if len(items) != 1 || items[0].Activity == nil || items[0].Activity.Status != "resolving" || items[0].Activity.TriggerCount != 2 {
		t.Fatalf("resolving: %+v", items)
	}

	e.passStabilityWindow()
	if items = active(); len(items) != 0 {
		t.Fatalf("settled alert still listed: %+v", items)
	}
}

func TestOverviewCountsFiringCycles(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	for _, key := range []string{"local:one", "local:two", "local:recovering"} {
		if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			inc, err := e.service.Open(ctx, tx, NewIncident{GroupKey: key, Title: key, Severity: "P2"})
			if err == nil && key == "local:recovering" {
				err = e.service.ResolveSystem(ctx, tx, inc.ID, TimelineCreated, nil, true)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 平台事件无需写入告警指纹也能打开告警周期。
	var fingerprints int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM incident_alerts`).Scan(&fingerprints); err != nil || fingerprints != 0 {
		t.Fatalf("fingerprints = %d, err = %v", fingerprints, err)
	}
	full, err := e.service.Overview(ctx, 2, 2)
	if err != nil || full.Total != 2 || full.AlertTotal != 2 || len(full.Items) != 2 || len(full.Alerts) != 2 || len(full.Unmerged) != 0 {
		t.Fatalf("overview = %+v, err = %v", full, err)
	}
	shown := map[int64]int{}
	for _, alert := range full.Alerts {
		if alert.Activity == nil || alert.Activity.Status != "firing" || alert.FiringCount != 1 {
			t.Fatalf("alert = %+v", alert)
		}
		shown[alert.ID]++
	}
	for _, item := range full.Items {
		if item.FiringCount != 1 || item.FiringCount != shown[item.ID] {
			t.Fatalf("incident = %+v, firing alerts = %v", item, shown)
		}
	}
	page, err := e.service.Overview(ctx, 1, 1)
	if err != nil || page.Total != 2 || page.AlertTotal != 2 || len(page.Items) != 1 || len(page.Alerts) != 1 {
		t.Fatalf("truncated overview = %+v, err = %v", page, err)
	}
}

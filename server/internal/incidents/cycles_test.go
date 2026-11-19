package incidents

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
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
// cycle settles once the window passes quietly, and a trigger after that opens a new cycle.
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
	settled := e.changes.of(ChangeCycleSettled)
	if got := e.cycles(inc.ID); len(got) != 1 || got[0].Status != "resolved" {
		t.Fatalf("cycles after the window: %+v", got)
	}
	if len(settled) != 1 || settled[0].Cycle.Status != "resolved" || settled[0].Cycle.TriggerCount != 2 ||
		settled[0].Cycle.ResolvedAt == nil || settled[0].Incident.ID != inc.ID {
		t.Fatalf("settled changes: %+v", settled)
	}

	e.mustSend(firing("Disk", "fp1", t0.Add(30*time.Minute), "severity", "warning", "instance", "node-1"))
	got := e.cycles(inc.ID)
	if len(got) != 2 || got[0].Status != "resolved" || got[1].Status != "firing" || got[1].TriggerCount != 1 {
		t.Fatalf("cycles after a trigger past the window: %+v", got)
	}
	if opened := e.changes.of(ChangeCycleOpened); len(opened) != 2 || opened[1].Cycle.ID != got[1].ID {
		t.Fatalf("cycle opened changes: %+v", opened)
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

package incidents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// The notification for a new incident describes the whole group, not only its first alert.
func TestCreatedChangeDescribesTheWholeGroup(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("CPU", "fp1", t0, "severity", "warning"), firing("CPU", "fp2", t0, "severity", "critical"))
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated) {
		t.Fatalf("changes: %v", got)
	}
	if inc := e.changes.last().Incident; inc.Severity != "P1" || inc.AlertCount != 2 {
		t.Fatalf("created snapshot: %+v", inc)
	}
}

// An alert whose incident people closed keeps firing; it must not be counted into the incident a
// newer alert of the same group opens.
func TestAlertOfAClosedIncidentStaysOutOfTheNextOne(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	old := firing("Net", "fp1", t0, "severity", "critical")
	e.mustSend(old)
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/close", e.only().ID), `{}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("close: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(firing("Net", "fp2", t0.Add(time.Minute), "severity", "warning"), old)
	items := e.all() // newest first
	if len(items) != 2 || items[0].AlertCount != 1 || items[0].FiringCount != 1 || items[0].Severity != "P3" {
		t.Fatalf("incidents: %+v", items)
	}
}

// Label sets that the old "name=value,..." key could not tell apart open separate incidents, and an
// incident opened under an old key still receives its group's alerts.
func TestGroupKeysAreUnambiguous(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	var legacy int64
	if err := e.pool.QueryRow(ctx,
		`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		 VALUES ('alertname=Legacy', 'Legacy', 'P3', 'firing', $1, now()) RETURNING id`, t0).Scan(&legacy); err != nil {
		t.Fatal(err)
	}

	a, b := firing("", "fp1", t0), firing("", "fp2", t0)
	a.Labels = map[string]string{"a": "x,b=y"}
	b.Labels = map[string]string{"a": "x", "b": "y"}
	// Without groupLabels each alert's own labels are its group.
	body, err := json.Marshal(webhookPayload{Alerts: []webhookAlert{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.do("POST", "/api/v1/incidents/alertmanager", string(body), map[string]string{"Authorization": "Bearer " + testToken}); rec.Code != http.StatusOK {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(firing("Legacy", "fp3", t0))

	items := e.all()
	if len(items) != 3 {
		t.Fatalf("want the legacy incident and one per label set, got %+v", items)
	}
	for _, inc := range items {
		want := 1
		if inc.ID == legacy {
			want = 2 // the row inserted above and the alert just merged into it
		}
		if inc.AlertCount != want {
			t.Errorf("incident %d (%s) counts %d alerts", inc.ID, inc.GroupKey, inc.AlertCount)
		}
	}
}

// An alert whose startsAt lies in the future opens an incident started when it was received; the
// reported startsAt stays on the alert.
func TestFutureStartsAtStartsTheIncidentOnReceipt(t *testing.T) {
	e := newEnv(t, testToken)
	future := time.Now().Add(time.Hour).Truncate(time.Microsecond)
	before := time.Now()
	e.mustSend(firing("Clock", "fp1", future))
	inc := e.only()
	if inc.StartedAt.Before(before.Add(-time.Second)) || inc.StartedAt.After(time.Now()) {
		t.Fatalf("started at %v, want the time of receipt", inc.StartedAt)
	}
	var reported time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT starts_at FROM incident_alerts WHERE incident_id = $1`, inc.ID).Scan(&reported); err != nil {
		t.Fatal(err)
	}
	if !reported.Equal(future) {
		t.Fatalf("alert starts_at %v, want %v", reported, future)
	}
}

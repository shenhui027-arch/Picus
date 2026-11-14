package incidents

import (
	"context"
	"fmt"
	"testing"
)

// The overview asks for "unclaimed and severe" and "mine" by filter, so that neither depends on
// where an incident falls in a list sorted by severity; the total counts every match, not the page.
func TestSearchFiltersByStatusSeverityAndAssignee(t *testing.T) {
	e := newEnv(t, testToken)
	alice := e.login("alice", "operator")
	e.mustSend(firing("Critical1", "fp1", t0, "severity", "critical"))
	e.mustSend(firing("Critical2", "fp2", t0, "severity", "critical"))
	e.mustSend(firing("Minor", "fp3", t0, "severity", "info"))
	var minor Incident
	for _, inc := range e.all() {
		if inc.Severity == "P4" {
			minor = inc
		}
	}
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/acknowledge", minor.ID), `{}`, alice); rec.Code != 200 {
		t.Fatalf("acknowledge: %d %s", rec.Code, rec.Body)
	}

	none, who := "", "alice"
	unclaimed, total, err := e.service.Search(context.Background(), Query{Statuses: []string{StatusFiring}, Severities: []string{"P1", "P2"}, Assignee: &none}, 1)
	if err != nil || total != 2 || len(unclaimed) != 1 || unclaimed[0].Severity != "P1" {
		t.Errorf("unclaimed = %+v total %d err %v, want one P1 of two", unclaimed, total, err)
	}
	mine, total, err := e.service.Search(context.Background(), Query{Statuses: []string{StatusAcknowledged}, Assignee: &who}, 5)
	if err != nil || total != 1 || len(mine) != 1 || mine[0].ID != minor.ID {
		t.Errorf("mine = %+v total %d err %v, want the acknowledged minor incident", mine, total, err)
	}
}

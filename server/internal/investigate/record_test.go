package investigate

import (
	"testing"
	"time"

	"picus/internal/incidents"
)

// The incident an exported investigation replays is the one it read: nothing written after it
// started, and the state of that moment.
func TestAsOf(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, loc) }
	ptr := func(v time.Time) *time.Time { return &v }
	// Newest first, as the incidents API lists it.
	timeline := []incidents.TimelineEntry{
		{ID: 7, At: at(10, 30), Kind: "human", Actor: "ops", Code: incidents.TimelineClosed, Text: "根因是 db-main 连接池耗尽"},
		{ID: 6, At: at(10, 5), Kind: "system", Code: incidents.TimelineReopened},
		{ID: 5, At: at(10, 5), Kind: "alert", Code: incidents.TimelineAlertFired, Params: map[string]any{"alert": "ServiceErrorRateHigh"}},
		{ID: 4, At: at(9, 40), Kind: "system", Code: incidents.TimelineAutoResolved},
		{ID: 3, At: at(9, 40), Kind: "alert", Code: incidents.TimelineAlertRecovered, Params: map[string]any{"alert": "ServiceErrorRateHigh"}},
		{ID: 2, At: at(9, 20), Kind: "human", Actor: "ops", Code: incidents.TimelineAcknowledged},
		{ID: 1, At: at(9, 0), Kind: "alert", Code: incidents.TimelineAlertCreated, Params: map[string]any{"alert": "ServiceErrorRateHigh"}},
	}
	// As it is now: closed after a reopening, two alerts, an owner.
	now := incidents.Incident{ID: 1, Status: incidents.StatusClosed, StartedAt: at(9, 0), LastSeenAt: at(10, 25),
		ResolvedAt: ptr(at(10, 28)), ClosedAt: ptr(at(10, 30)), AlertCount: 2, FiringCount: 1, Assignee: "ops"}

	for _, tc := range []struct {
		name    string
		started time.Time
		lines   int
		status  string
		resolve *time.Time
		alerts  int
		firing  int
	}{
		{"acknowledged, firing", at(9, 25), 2, incidents.StatusAcknowledged, nil, 1, 1},
		{"resolved before the reopening", at(9, 50), 4, incidents.StatusResolved, ptr(at(9, 40)), 1, 0},
		{"reopened", at(10, 10), 6, incidents.StatusFiring, nil, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc, kept := AsOf(now, timeline, tc.started)
			if len(kept) != tc.lines || kept[0].At.After(tc.started) {
				t.Fatalf("kept %d lines: %+v", len(kept), kept)
			}
			if inc.Status != tc.status || inc.ClosedAt != nil || inc.AlertCount != tc.alerts || inc.FiringCount != tc.firing {
				t.Fatalf("incident: %+v", inc)
			}
			if (inc.ResolvedAt == nil) != (tc.resolve == nil) || tc.resolve != nil && !inc.ResolvedAt.Equal(*tc.resolve) {
				t.Fatalf("resolved at %v, want %v", inc.ResolvedAt, tc.resolve)
			}
			if inc.LastSeenAt.After(tc.started) {
				t.Fatalf("last seen %v after the start", inc.LastSeenAt)
			}
			// The window of the investigation is that of its own time.
			if began := anchor(inc, kept); tc.started.Before(at(10, 5)) && !began.Equal(at(9, 0)) {
				t.Fatalf("anchored at %v", began)
			}
			again, keptAgain := AsOf(inc, kept, tc.started)
			if len(keptAgain) != len(kept) || again.Status != inc.Status || again.AlertCount != inc.AlertCount || again.FiringCount != inc.FiringCount ||
				(again.ResolvedAt == nil) != (inc.ResolvedAt == nil) {
				t.Fatalf("not stable: %+v then %+v", inc, again)
			}
		})
	}
}

func TestAlertsAsOf(t *testing.T) {
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	alerts := []incidents.Alert{
		{Name: "before", StartsAt: at.Add(-time.Second)},
		{Name: "after", StartsAt: at.Add(time.Second)},
		{Name: "at", StartsAt: at},
	}

	kept := AlertsAsOf(alerts, at)
	if len(kept) != 2 || kept[0].Name != "before" || kept[1].Name != "at" {
		t.Fatalf("kept alerts: %+v", kept)
	}
	kept[0].Name = "changed"
	if alerts[0].Name != "before" || alerts[1].Name != "after" || alerts[2].Name != "at" {
		t.Fatalf("alerts changed: %+v", alerts)
	}
}

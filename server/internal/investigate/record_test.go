package investigate

import (
	"slices"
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

func TestAsOfReconciled(t *testing.T) {
	start := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	lastAlert := start.Add(15 * time.Minute)
	end := start.Add(20 * time.Minute)
	timeline := []incidents.TimelineEntry{
		{At: end.Add(time.Minute), Kind: "alert", Code: incidents.TimelineAlertFired},
		{At: end, Kind: "system", Code: incidents.TimelineAutoReconciled},
		{At: lastAlert, Kind: "alert", Code: incidents.TimelineAlertReconciled},
		{At: start.Add(time.Minute), Kind: "alert", Code: incidents.TimelineAlertFired},
		{At: start, Kind: "alert", Code: incidents.TimelineAlertCreated},
	}
	current := incidents.Incident{Status: incidents.StatusFiring, AlertCount: 3, FiringCount: 1}
	inc, _ := AsOf(current, timeline, lastAlert)
	if inc.Status != incidents.StatusFiring || inc.AlertCount != 2 || inc.FiringCount != 1 || inc.ResolvedAt != nil {
		t.Fatalf("after alert reconciliation: %+v", inc)
	}
	inc, _ = AsOf(current, timeline, end)
	if inc.Status != incidents.StatusResolved || inc.AlertCount != 2 || inc.FiringCount != 0 ||
		inc.ResolvedAt == nil || !inc.ResolvedAt.Equal(end) {
		t.Fatalf("after episode reconciliation: %+v", inc)
	}
}

func TestAlertsAsOf(t *testing.T) {
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	past, future := at.Add(-time.Second), at.Add(time.Second)
	alerts := []incidents.Alert{
		{Name: "before", StartsAt: past, EndsAt: &future, ReconciledAt: &past},
		{Name: "after", StartsAt: future},
		{Name: "at", StartsAt: at, EndsAt: &at, ReconciledAt: &future},
	}

	kept := AlertsAsOf(alerts, at)
	if len(kept) != 2 || kept[0].Name != "before" || kept[1].Name != "at" {
		t.Fatalf("kept alerts: %+v", kept)
	}
	if kept[0].EndsAt != nil || kept[0].ReconciledAt == nil || !kept[0].ReconciledAt.Equal(past) ||
		kept[1].EndsAt == nil || !kept[1].EndsAt.Equal(at) || kept[1].ReconciledAt != nil {
		t.Fatalf("alert times at replay cutoff: %+v", kept)
	}
	kept[0].Name = "changed"
	if alerts[0].Name != "before" || alerts[0].EndsAt != &future || alerts[2].ReconciledAt != &future {
		t.Fatalf("alerts changed: %+v", alerts)
	}

	t.Run("ordinary recovery received after the cutoff", func(t *testing.T) {
		alerts := []incidents.Alert{{Status: incidents.StatusResolved, StartsAt: past.Add(-time.Minute),
			EndsAt: &past, ResolvedReceivedAt: &future}}
		kept := AlertsAsOf(alerts, at)
		if len(kept) != 1 || kept[0].Status != incidents.StatusFiring || kept[0].EndsAt != nil ||
			kept[0].ResolvedReceivedAt != nil || kept[0].ReconciledAt != nil {
			t.Fatalf("ordinary recovery leaked into the cutoff: %+v", kept)
		}
	})
}

type recordedRecovery struct {
	incidentID                          int64
	start, actual, reconciled, received time.Time
}

// seedRecordedRecovery stores the incident and both versions of its recovery for the real readers.
func seedRecordedRecovery(t *testing.T) recordedRecovery {
	t.Helper()
	ctx := t.Context()
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	r := recordedRecovery{start: start, actual: start.Add(time.Minute), reconciled: start.Add(10 * time.Minute), received: start.Add(20 * time.Minute)}
	var episodeID int64
	if err := testPool.QueryRow(ctx, `WITH inserted AS (
		INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, resolved_at, alert_count)
		VALUES ($1, 'CPU', 'P2', 'resolved', $2, $2, $3, 1) RETURNING id, group_key
	) INSERT INTO incident_episodes (incident_id, group_key, started_at, ended_at, ended_by)
	  SELECT id, group_key, $2, $3, 'alert' FROM inserted RETURNING incident_id, id`, t.Name(), start, r.actual).
		Scan(&r.incidentID, &episodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_alerts (incident_id, fingerprint, status, starts_at, reconciled_at)
		VALUES ($1, 'fp1', 'resolved', $2, $3)`, r.incidentID, start, r.reconciled); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_alert_generations
		(incident_id, fingerprint, starts_at, ends_at, episode_id, received_at, reconciled_at, resolved_received_at)
		VALUES ($1, 'fp1', $2, $3, $4, $2, $5, $6)`, r.incidentID, start, r.actual, episodeID, r.reconciled, r.received); err != nil {
		t.Fatal(err)
	}
	previous := func(code string) []incidents.TimelineVersion {
		return []incidents.TimelineVersion{{At: r.reconciled, ObservedAt: r.reconciled, Code: code}}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_timeline
		(incident_id, at, observed_at, kind, code, text, params, previous_versions) VALUES
		($1, $2, $2, 'alert', $5, '', '{}'::jsonb, '[]'::jsonb),
		($1, $3, $4, 'alert', $6, '', '{}'::jsonb, $8),
		($1, $3, $4, 'system', $7, '', jsonb_build_object('episode_id', $10::bigint), $9)`,
		r.incidentID, start, r.actual, r.received, incidents.TimelineAlertCreated, incidents.TimelineAlertRecovered,
		incidents.TimelineAutoResolved, previous(incidents.TimelineAlertReconciled), previous(incidents.TimelineAutoReconciled), episodeID); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReadRecordUsesRecoveryKnownAtStart(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	r := seedRecordedRecovery(t)
	cutoff := r.start.Add(15 * time.Minute)
	var reportID int64
	if err := testPool.QueryRow(ctx, `WITH run AS (
		INSERT INTO agent_runs (kind, status) VALUES ('investigation', 'completed') RETURNING id
	) INSERT INTO investigation_reports (incident_id, run_id, trigger, status, started_at, finished_at)
	  SELECT $1, id, 'manual', 'awaiting_review', $2, $2 FROM run RETURNING id`, r.incidentID, cutoff).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	rec, err := ReadRecord(ctx, testPool, testModule.api, testRunner, reportID)
	if err != nil {
		t.Fatal(err)
	}
	inc := rec.Incident
	if inc.Status != incidents.StatusResolved || inc.AlertCount != 1 || inc.FiringCount != 0 ||
		inc.ResolvedAt == nil || !inc.ResolvedAt.Equal(r.reconciled) {
		t.Fatalf("incident at report start: %+v", inc)
	}
	var codes []string
	for _, line := range rec.Timeline {
		codes = append(codes, line.Code)
		if line.Code != incidents.TimelineAlertCreated && (!line.At.Equal(r.reconciled) || len(line.PreviousVersions) != 0) {
			t.Fatalf("timeline version at report start: %+v", line)
		}
	}
	if !slices.Equal(codes, []string{incidents.TimelineAutoReconciled, incidents.TimelineAlertReconciled, incidents.TimelineAlertCreated}) {
		t.Fatalf("timeline at report start: %v", codes)
	}
	if len(rec.Alerts) != 1 {
		t.Fatalf("alerts at report start: %+v", rec.Alerts)
	}
	a := rec.Alerts[0]
	if a.Status != incidents.StatusResolved || a.EndsAt == nil || !a.EndsAt.Equal(r.reconciled) ||
		a.ReconciledAt == nil || !a.ReconciledAt.Equal(r.reconciled) || a.ResolvedReceivedAt != nil {
		t.Fatalf("alert recovery at report start: %+v", a)
	}
}

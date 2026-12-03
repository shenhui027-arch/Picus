package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
)

func TestReconcile(t *testing.T) {
	ctx := context.Background()
	now := t0.Add(2 * reconcileGrace)
	empty := func(context.Context) (alertmanager.AlertRounds, error) { return nil, nil }
	check := func(e *testEnv, active ActiveFingerprints, at time.Time, previous map[string]struct{}) map[string]struct{} {
		e.t.Helper()
		missing, err := e.service.reconcileOnce(ctx, active, at, previous)
		if err != nil {
			e.t.Fatal(err)
		}
		return missing
	}

	t.Run("two misses recover the incident and its fault group", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0, "severity", "warning"), firing("CPU", "fp2", t0, "severity", "critical"))
		missing := check(e, empty, now, nil)
		if inc := e.only(); len(missing) != 2 || inc.Status != StatusFiring || inc.FiringCount != 2 {
			t.Fatalf("after first miss: missing=%v incident=%+v", missing, inc)
		}
		if err := e.service.refreshSuppression(ctx, empty); err != nil {
			t.Fatal(err)
		}
		if inc := e.only(); inc.Status != StatusFiring || inc.FiringCount != 2 {
			t.Fatalf("suppression refresh counted as a second miss: %+v", inc)
		}
		confirmed := now.Add(reconcileInterval).Truncate(time.Microsecond)
		check(e, empty, confirmed, missing)
		inc := e.only()
		if inc.Status != StatusResolved || inc.FiringCount != 0 {
			t.Fatalf("after second miss: incident=%+v", inc)
		}
		var count int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM incident_alerts a JOIN incident_alert_generations g
			USING (incident_id, fingerprint, starts_at) WHERE a.incident_id = $1 AND a.status = 'resolved'
			AND a.reconciled_at = $2 AND g.reconciled_at = $2 AND g.ends_at = $2`, inc.ID, confirmed).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 2 {
			t.Fatalf("alerts with only a reconciled end = %d, want 2", count)
		}
		if g := e.group(inc.ID); g.Status != StatusResolved || g.EndedAt == nil {
			t.Fatalf("after second miss: fault group=%+v", g)
		}
	})

	t.Run("a delayed notification corrects the reconciled recovery", func(t *testing.T) {
		e := newEnv(t, testToken)
		start := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
		recovered := start.Add(time.Minute)
		confirmed := start.Add(15 * time.Minute)
		alert := firing("CPU", "fp1", start)
		e.mustSend(alert)
		missing := check(e, empty, start.Add(10*time.Minute), nil)
		check(e, empty, confirmed, missing)
		inc := e.only()
		before := e.timeline(inc.ID)
		headers := e.login("viewer", "viewer")
		checkDetail := func(end time.Time) *time.Time {
			t.Helper()
			resp := e.do("GET", fmt.Sprintf("/api/v1/incidents/%d", inc.ID), "", headers)
			var detail struct{ Alerts []Alert }
			if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &detail) != nil {
				t.Fatalf("incident detail: %d %s", resp.Code, resp.Body)
			}
			if len(detail.Alerts) != 1 || detail.Alerts[0].EndsAt == nil || !detail.Alerts[0].EndsAt.Equal(end) ||
				detail.Alerts[0].ReconciledAt == nil || !detail.Alerts[0].ReconciledAt.Equal(confirmed) {
				t.Fatalf("detail alerts = %s, want end %v and reconciliation %v", resp.Body, end, confirmed)
			}
			return detail.Alerts[0].ResolvedReceivedAt
		}
		if observed := checkDetail(confirmed); observed != nil {
			t.Fatalf("reconciled alert has a reported recovery at %v", observed)
		}
		if g := e.group(inc.ID); g.Status != StatusResolved || g.EndedAt == nil || !g.EndedAt.Equal(confirmed) {
			t.Fatalf("reconciled fault group = %+v, want end %v", g, confirmed)
		}

		// Replay the delivery, then send a conflicting end for the same generation.
		e.mustSend(recoveredAt(alert, recovered))
		e.mustSend(recoveredAt(alert, recovered))
		e.mustSend(recoveredAt(alert, recovered.Add(time.Minute)))
		received := checkDetail(recovered)
		if received == nil {
			t.Fatal("corrected alert is missing the recovery notification's receipt time")
		}
		if got := e.only(); got.ID != inc.ID || got.Status != StatusResolved || got.AlertCount != 1 ||
			got.FiringCount != 0 || got.ResolvedAt == nil || !got.ResolvedAt.Equal(recovered) {
			t.Fatalf("corrected incident = %+v, want one trigger and recovery at %v", got, recovered)
		}
		if g := e.group(inc.ID); g.Status != StatusResolved || g.EndedAt == nil || !g.EndedAt.Equal(recovered) {
			t.Fatalf("corrected fault group = %+v, want end %v", g, recovered)
		}
		if cycles := e.cycles(inc.ID); len(cycles) != 1 || cycles[0].TriggerCount != 1 {
			t.Fatalf("alert cycles after correction = %+v", cycles)
		}
		var generations, episodes int
		var episodeID int64
		var end, reconciliation, episodeEnd *time.Time
		if err := e.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM incident_alert_generations WHERE incident_id = $1),
			(SELECT count(*) FROM incident_episodes WHERE incident_id = $1), g.ends_at, g.reconciled_at, e.ended_at, e.id
			FROM incident_alert_generations g JOIN incident_episodes e ON e.id = g.episode_id
			WHERE g.incident_id = $1 AND g.fingerprint = $2 AND g.starts_at = $3`, inc.ID, alert.Fingerprint, start).
			Scan(&generations, &episodes, &end, &reconciliation, &episodeEnd, &episodeID); err != nil {
			t.Fatal(err)
		}
		if generations != 1 || episodes != 1 || end == nil || !end.Equal(recovered) ||
			reconciliation == nil || !reconciliation.Equal(confirmed) || episodeEnd == nil || !episodeEnd.Equal(recovered) {
			t.Fatalf("generations=%d episodes=%d end=%v reconciliation=%v episodeEnd=%v", generations, episodes, end, reconciliation, episodeEnd)
		}
		timeline := e.timeline(inc.ID)
		if len(timeline) != len(before) || len(timeline) < 2 ||
			timeline[0].Code != TimelineAutoResolved || !timeline[0].At.Equal(recovered) ||
			timeline[1].Code != TimelineAlertRecovered || !timeline[1].At.Equal(recovered) {
			t.Fatalf("timeline after correction = %+v", timeline)
		}
		for i, line := range timeline[:2] {
			old := before[i]
			if line.ID != old.ID || line.ObservedAt == nil || !line.ObservedAt.Equal(*received) ||
				old.ObservedAt == nil || !old.ObservedAt.Before(*received) || len(line.PreviousVersions) != 1 {
				t.Fatalf("line %d after correction: %+v, before: %+v, received: %v", i, line, old, received)
			}
			v := line.PreviousVersions[0]
			if v.Code != old.Code || !v.At.Equal(confirmed) || !v.ObservedAt.Equal(*old.ObservedAt) {
				t.Fatalf("line %d previous version: %+v, want %+v", i, v, old)
			}
		}

		t.Run("refresh with the same end does not version the episode timeline", func(t *testing.T) {
			if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
				return refreshEpisodeEnd(ctx, tx, episodeID, received.Add(time.Minute))
			}); err != nil {
				t.Fatal(err)
			}
			got := e.timeline(inc.ID)
			if len(got) != len(timeline) || got[0].ID != timeline[0].ID || got[0].Code != TimelineAutoResolved ||
				!got[0].At.Equal(recovered) || got[0].ObservedAt == nil || !got[0].ObservedAt.Equal(*received) ||
				len(got[0].PreviousVersions) != 1 {
				t.Fatalf("unchanged episode end rewrote the timeline: %+v", got)
			}
		})
	})

	for _, tc := range []struct {
		name         string
		secondListed bool
	}{
		{"a later reported end closes the episode", true},
		{"a later reported end corrects the closed episode", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			start := t0.Truncate(time.Microsecond)
			confirmed := start.Add(15 * time.Minute)
			recovered := start.Add(17 * time.Minute)
			first, second := firing("CPU", "fp1", start), firing("CPU", "fp2", start)
			e.mustSend(first, second)
			active := empty
			if tc.secondListed {
				active = func(context.Context) (alertmanager.AlertRounds, error) {
					return alertmanager.AlertRounds{second.Fingerprint: {start.Truncate(time.Millisecond): {}}}, nil
				}
			}
			missing := check(e, active, start.Add(10*time.Minute), nil)
			check(e, active, confirmed, missing)
			if !tc.secondListed {
				tl := e.timeline(e.only().ID)
				if len(tl) == 0 || tl[0].Code != TimelineAutoReconciled {
					t.Fatalf("episode initially reconciled: %+v", tl)
				}
			}
			e.mustSend(recoveredAt(second, recovered))
			inc := e.only()
			if tl := e.timeline(inc.ID); len(tl) == 0 || tl[0].Code != TimelineAutoResolved || !tl[0].At.Equal(recovered) {
				t.Fatalf("episode ended at the later reported time %v: %+v", recovered, tl)
			}
		})
	}

	t.Run("a millisecond snapshot matches the stored microseconds and updates suppression", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		missing := check(e, empty, now, nil)
		active := func(context.Context) (alertmanager.AlertRounds, error) {
			return alertmanager.AlertRounds{"fp1": {
				t0.Truncate(time.Millisecond): {AlertState: alertmanager.AlertState{State: "suppressed", SilencedBy: []string{"s1"}}},
			}}, nil
		}
		missing = check(e, active, now.Add(reconcileInterval), missing)
		if inc := e.only(); len(missing) != 0 || inc.Status != StatusFiring || inc.FiringCount != 1 ||
			!inc.Suppressed || !slices.Equal(inc.SilencedBy, []string{"s1"}) {
			t.Fatalf("while still listed: missing=%v incident=%+v", missing, inc)
		}
	})

	t.Run("new round does not keep the old round active or suppress it", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		oldStart := t0.Truncate(time.Millisecond)
		newStart := oldStart.Add(30 * time.Minute)
		rounds := alertmanager.AlertRounds{"fp1": {
			newStart: {AlertState: alertmanager.AlertState{State: "suppressed", SilencedBy: []string{"new"}}},
		}}
		active := func(context.Context) (alertmanager.AlertRounds, error) { return rounds, nil }
		checkFiring := func(missing map[string]struct{}, wantMisses int) {
			t.Helper()
			if inc := e.only(); len(missing) != wantMisses || inc.Status != StatusFiring || inc.Suppressed || len(inc.SilencedBy) != 0 {
				t.Fatalf("missing = %v, incident = %+v, want %d misses and an unsuppressed firing alert", missing, inc, wantMisses)
			}
		}
		at := newStart.Add(reconcileInterval)
		// A lagging peer still lists the old round. That round's state is inconclusive.
		uncertain := alertmanager.AlertRound{
			AlertState: alertmanager.AlertState{State: "suppressed", InhibitedBy: []string{"lagging"}},
			Uncertain:  true,
		}
		rounds["fp1"][oldStart] = uncertain
		missing := check(e, active, at, nil)
		checkFiring(missing, 0)
		delete(rounds["fp1"], oldStart)

		missing = check(e, active, at.Add(reconcileInterval), missing)
		checkFiring(missing, 1)
		rounds["fp1"][oldStart] = uncertain
		previous := maps.Clone(missing)
		missing = check(e, active, at.Add(2*reconcileInterval), missing)
		checkFiring(missing, 1)
		if !maps.Equal(missing, previous) {
			t.Fatalf("uncertain round changed the previous misses: got %v, want %v", missing, previous)
		}
		delete(rounds["fp1"], oldStart)
		check(e, active, at.Add(3*reconcileInterval), missing)
		if inc := e.only(); inc.Status != StatusResolved || inc.FiringCount != 0 {
			t.Fatalf("old round was not recovered after two misses: %+v", inc)
		}
	})

	t.Run("a failed lookup preserves the previous miss", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		previous := check(e, empty, now, nil)
		want := maps.Clone(previous)
		unavailable := errors.New("alertmanager unavailable")
		active := func(context.Context) (alertmanager.AlertRounds, error) { return nil, unavailable }
		missing, err := e.service.reconcileOnce(ctx, active, now.Add(reconcileInterval), previous)
		if !errors.Is(err, unavailable) || len(want) != 1 || !maps.Equal(previous, want) || !maps.Equal(missing, want) {
			t.Fatalf("lookup failure: missing=%v previous=%v want=%v err=%v", missing, previous, want, err)
		}
		if inc := e.only(); inc.Status != StatusFiring || inc.FiringCount != 1 {
			t.Fatalf("after lookup failure: incident=%+v", inc)
		}
	})

	t.Run("an alert within the grace period is ignored", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		second := t0.Add(reconcileGrace - time.Minute)
		missing := check(e, empty, second.Add(-reconcileInterval), nil)
		if len(missing) != 0 {
			t.Fatalf("before the grace period elapsed: missing=%v", missing)
		}
		missing = check(e, empty, second, missing)
		if inc := e.only(); len(missing) != 0 || inc.Status != StatusFiring || inc.FiringCount != 1 {
			t.Fatalf("before the grace period elapsed: missing=%v incident=%+v", missing, inc)
		}
	})

	t.Run("local and shadow alerts are ignored", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "local", t0), firing("CPU", "shadow", t0))
		// Add the labels after ingestion so both alerts are held in incident_alerts.
		for fingerprint, labels := range map[string]map[string]string{
			"local":  {LabelPicusKey: ""},
			"shadow": {labelShadow: "true"},
		} {
			if _, err := e.pool.Exec(ctx, `UPDATE incident_alerts SET labels = labels || $2::jsonb WHERE fingerprint = $1`, fingerprint, labels); err != nil {
				t.Fatal(err)
			}
		}
		missing := check(e, empty, now, nil)
		if len(missing) != 0 {
			t.Fatalf("local or shadow alert was considered missing: %v", missing)
		}
		missing = check(e, empty, now.Add(reconcileInterval), missing)
		if inc := e.only(); len(missing) != 0 || inc.Status != StatusFiring || inc.FiringCount != 2 {
			t.Fatalf("after two checks: missing=%v incident=%+v", missing, inc)
		}
	})
}

func TestRefreshSuppression(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	e.mustSend(firing("CPU", "fp1", now, "host", "node-1"), firing("CPU", "fp2", now, "host", "node-1"))
	states := alertmanager.AlertRounds{
		"fp1": {now: {AlertState: alertmanager.AlertState{State: "suppressed", SilencedBy: []string{"s1"}}}},
		"fp2": {now: {AlertState: alertmanager.AlertState{State: "active"}}},
	}
	active := func(context.Context) (alertmanager.AlertRounds, error) { return states, nil }
	refresh := func() {
		t.Helper()
		if err := e.service.refreshSuppression(ctx, active); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if inc := e.only(); inc.Suppressed || inc.FiringCount != 2 {
		t.Fatalf("only one alert is suppressed: %+v", inc)
	}
	states["fp2"][now] = alertmanager.AlertRound{AlertState: alertmanager.AlertState{State: "suppressed", InhibitedBy: []string{"i1"}}}
	refresh()
	inc := e.only()
	if !inc.Suppressed || !slices.Equal(inc.SilencedBy, []string{"s1"}) || inc.Status != StatusFiring {
		t.Fatalf("all firing alerts are suppressed: %+v", inc)
	}
	e.mustSend(firing("DiskFull", "disk", now.Add(time.Second), "host", "node-1"))
	if disk := e.incidentOf("DiskFull", "node-1"); disk.GroupID == inc.GroupID {
		t.Fatalf("suppressed incident drew another member into group %d", inc.GroupID)
	}
	states["fp1"][now] = alertmanager.AlertRound{AlertState: alertmanager.AlertState{State: "active"}}
	refresh()
	cpu := e.incidentOf("CPU", "node-1")
	if cpu.Suppressed || len(cpu.SilencedBy) != 0 {
		t.Fatalf("suppression did not clear: %+v", cpu)
	}
}

func TestSuppressionRefreshRunsInReconciler(t *testing.T) {
	e := newEnv(t, testToken)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	deadline := make(chan bool, 1)
	go func() {
		defer close(done)
		e.service.Reconcile(ctx, func(ctx context.Context) (alertmanager.AlertRounds, error) {
			until, ok := ctx.Deadline()
			deadline <- ok && time.Until(until) <= suppressionRefreshTimeout
			<-ctx.Done()
			return nil, ctx.Err()
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	e.service.RequestSuppressionRefresh()
	select {
	case bounded := <-deadline:
		if !bounded {
			t.Fatal("suppression refresh has no deadline")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("suppression refresh did not wake the reconciler")
	}
}

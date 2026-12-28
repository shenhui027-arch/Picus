package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
	"picus/internal/config"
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

func TestRetractInferredRecovery(t *testing.T) {
	ctx := t.Context()
	start := t0.Truncate(time.Microsecond)
	inferred := start.Add(reconcileGrace + reconcileInterval)
	confirmed := inferred.Add(reconcileInterval)
	alert := firing("CPU", "fp1", start)
	snapshot := func(rounds alertmanager.AlertRounds) ActiveFingerprints {
		return func(context.Context) (alertmanager.AlertRounds, error) { return rounds, nil }
	}
	listed := func(fp string, at time.Time, state string) alertmanager.AlertRounds {
		return alertmanager.AlertRounds{fp: {at.Truncate(time.Millisecond): {
			AlertState: alertmanager.AlertState{State: state},
		}}}
	}
	active := snapshot(listed("fp1", start, "active"))
	empty := snapshot(nil)
	check := func(e *testEnv, source ActiveFingerprints, at time.Time, previous map[string]struct{}) map[string]struct{} {
		e.t.Helper()
		missing, err := e.service.reconcileOnce(ctx, source, at, previous)
		if err != nil {
			e.t.Fatal(err)
		}
		return missing
	}
	infer := func(e *testEnv, source ActiveFingerprints) {
		e.t.Helper()
		previous := check(e, source, inferred.Add(-reconcileInterval), nil)
		check(e, source, inferred, previous)
	}
	t.Run("only a fresh complete snapshot can restore the original settled card", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert)
		inc := e.only()
		cycle := e.cycles(inc.ID)[0]
		if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/acknowledge", inc.ID), "{}", e.login("ops", "operator")); rec.Code != http.StatusOK {
			t.Fatal(rec.Body)
		}
		infer(e, empty)
		e.passStabilityWindow()
		e.restart(e.changes)
		e.mustSend(alert)
		if err := e.service.refreshSuppression(ctx, active); err != nil {
			t.Fatal(err)
		}
		check(e, active, inferred, nil)
		check(e, snapshot(listed("fp1", start.Add(time.Second), "active")), confirmed, nil)
		uncertain := alertmanager.AlertRounds{"fp1": {start.Truncate(time.Millisecond): {
			AlertState: alertmanager.AlertState{State: "active"}, Uncertain: true,
		}}}
		check(e, snapshot(uncertain), confirmed, nil)
		failed := func(ctx context.Context) (alertmanager.AlertRounds, error) {
			rounds, _ := active(ctx)
			return rounds, errors.New("one member failed")
		}
		if _, err := e.service.reconcileOnce(ctx, failed, confirmed, nil); err == nil {
			t.Fatal("failed lookup was accepted")
		}
		if got := e.only(); got.Status != StatusResolved || got.FiringCount != 0 {
			t.Fatalf("replay or inconclusive evidence retracted the recovery: %+v", got)
		}
		suppressed := snapshot(alertmanager.AlertRounds{"fp1": {start.Truncate(time.Millisecond): {
			AlertState: alertmanager.AlertState{State: "suppressed", SilencedBy: []string{"s1"}},
		}}})
		check(e, suppressed, confirmed, nil)
		check(e, suppressed, confirmed.Add(reconcileInterval), nil)
		items, total, err := e.service.ActiveAlerts(ctx, nil, 10, 0)
		if err != nil || total != 1 || len(items) != 1 || items[0].Activity == nil {
			t.Fatalf("active alerts=%+v total=%d err=%v", items, total, err)
		}
		got, card := items[0], items[0].Activity
		if got.ID != inc.ID || got.GroupID != inc.GroupID || got.Status != StatusAcknowledged || got.Assignee != "ops" ||
			got.ResolvedAt != nil || got.FiringCount != 1 || got.AlertCount != 1 || !got.Suppressed || !slices.Equal(got.SilencedBy, []string{"s1"}) ||
			card.ID != cycle.ID || card.Status != "firing" || card.TriggerCount != 1 || card.ResolveAfter != nil || card.ResolvedAt != nil {
			t.Fatalf("restored incident=%+v card=%+v", got, card)
		}
		if group := e.group(inc.ID); group.Status != StatusAcknowledged || group.EndedAt != nil {
			t.Fatalf("restored group=%+v", group)
		}
		if len(e.changes.of(ChangeCycleOpened)) != 1 || len(e.changes.of(ChangeCycleTriggered)) != 0 || len(e.changes.of(ChangeReopened)) != 0 {
			t.Fatalf("correction emitted a new opening or trigger: %+v", e.changes.changes)
		}
		retractions := e.changes.of(ChangeCycleRecoveryRetracted)
		if len(retractions) != 1 || retractions[0].Cycle == nil || retractions[0].Cycle.ID != cycle.ID ||
			retractions[0].Cycle.Status != "firing" || retractions[0].Incident.ID != inc.ID {
			t.Fatalf("wrong cycle retracted: %+v", retractions)
		}
		alerts, err := listAlerts(ctx, e.pool, inc.ID)
		if err != nil || len(alerts) != 1 || alerts[0].Status != "firing" || alerts[0].EndsAt != nil || alerts[0].ReconciledAt != nil {
			t.Fatalf("restored alerts=%+v err=%v", alerts, err)
		}
		var episodes, generations, audits int
		if err := e.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM incident_episodes WHERE incident_id = $1),
			(SELECT count(*) FROM incident_alert_generations WHERE incident_id = $1),
			(SELECT count(*) FROM audit_log l JOIN incident_episodes e ON e.id = (l.detail->>'episode_id')::bigint
			 WHERE l.action = 'incident.reconciliation_retracted' AND e.incident_id = $1 AND e.ended_at IS NULL AND e.ended_by IS NULL
			   AND l.detail->>'fingerprint' = 'fp1' AND (l.detail->>'cycle_id')::bigint = $2
			   AND (l.detail->>'reconciled_at')::timestamptz = $3 AND (l.detail->>'confirmed_at')::timestamptz = $4)`,
			inc.ID, cycle.ID, inferred, confirmed).Scan(&episodes, &generations, &audits); err != nil || episodes != 1 || generations != 1 || audits != 1 {
			t.Fatalf("episodes=%d generations=%d audits=%d err=%v", episodes, generations, audits, err)
		}
		lines := e.timeline(inc.ID)
		if len(lines) != 4 || lines[0].Code != TimelineAutoReconciliationRetracted || lines[1].Code != TimelineAlertReconciliationRetracted {
			t.Fatalf("correction timeline=%+v", lines)
		}
		for i, code := range []string{TimelineAutoReconciled, TimelineAlertReconciled} {
			line := lines[i]
			if !line.At.Equal(confirmed) || len(line.PreviousVersions) != 1 || line.PreviousVersions[0].Code != code ||
				!line.PreviousVersions[0].At.Equal(inferred) {
				t.Fatalf("missing correction evidence: %+v", line)
			}
		}
		e.mustSend(recoveredAt(alert, confirmed.Add(time.Minute)))
		e.mustSend(alert)
		check(e, active, confirmed.Add(2*reconcileInterval), nil)
		if got := e.only(); got.Status != StatusResolved || got.FiringCount != 0 || got.AlertCount != 1 {
			t.Fatalf("a reported recovery was undone: %+v", got)
		}
	})
	t.Run("a reported end during the lookup wins even at the inferred time", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert)
		infer(e, empty)
		check(e, func(ctx context.Context) (alertmanager.AlertRounds, error) {
			e.mustSend(recoveredAt(alert, inferred))
			return active(ctx)
		}, confirmed, nil)
		e.mustSend(alert)
		if inc := e.only(); inc.Status != StatusResolved || inc.FiringCount != 0 {
			t.Fatalf("reported recovery was undone: %+v", inc)
		}
	})
	t.Run("manual resolution remains final when the alert later disappears", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert)
		id := e.only().ID
		if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/resolve", id), `{"confirm_firing":true}`, e.login("ops", "operator")); rec.Code != http.StatusOK {
			t.Fatal(rec.Body)
		}
		infer(e, empty)
		check(e, active, confirmed, nil)
		if inc := e.only(); inc.Status != StatusResolved || inc.FiringCount != 0 || len(e.changes.of(ChangeCycleRecoveryRetracted)) != 0 {
			t.Fatalf("a manually ended episode was restored: %+v", inc)
		}
	})
	t.Run("a failing hook rolls back the correction and permits a retry", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert)
		infer(e, empty)
		fail := errors.New("failed to cancel an obsolete recovery")
		e.service.OnChange(func(_ context.Context, _ pgx.Tx, change Change) error {
			if change.Kind == ChangeCycleRecoveryRetracted {
				return fail
			}
			return nil
		})
		if _, err := e.service.reconcileOnce(ctx, active, confirmed, nil); !errors.Is(err, fail) {
			t.Fatalf("hook failure lost: %v", err)
		}
		if inc := e.only(); inc.Status != StatusResolved || inc.FiringCount != 0 || e.cycles(inc.ID)[0].Status != "resolving" ||
			e.timeline(inc.ID)[0].Code != TimelineAutoReconciled {
			t.Fatalf("partial correction committed: %+v", inc)
		}
		e.restart(&recorder{})
		check(e, active, confirmed.Add(reconcileInterval), nil)
		if inc := e.only(); inc.Status != StatusFiring || inc.FiringCount != 1 || len(e.changes.of(ChangeCycleRecoveryRetracted)) != 1 {
			t.Fatalf("retry after rollback: %+v", inc)
		}
	})
	t.Run("restore one alert before another in the same episode is inferred recovered", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert, firing("CPU", "fp2", start))
		infer(e, snapshot(listed("fp2", start, "active")))
		missing := check(e, empty, confirmed, nil)
		check(e, active, confirmed.Add(reconcileInterval), missing)
		inc := e.only()
		alerts, err := listAlerts(ctx, e.pool, inc.ID)
		if err != nil || len(alerts) != 2 || alerts[0].Fingerprint != "fp1" || alerts[0].Status != "firing" || alerts[1].Status != "resolved" ||
			inc.FiringCount != 1 || inc.AlertCount != 2 || len(e.changes.of(ChangeResolved)) != 0 {
			t.Fatalf("incident=%+v alerts=%+v err=%v", inc, alerts, err)
		}
	})
	t.Run("a newer episode excludes an old generation even with a different fingerprint", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(alert)
		infer(e, empty)
		e.passStabilityWindow()
		e.mustSend(firing("CPU", "fp2", inferred.Add(time.Minute)))
		check(e, active, confirmed, nil)
		inc := e.only()
		cycles := e.cycles(inc.ID)
		if inc.FiringCount != 1 || len(cycles) != 2 || cycles[0].Status != "resolved" || cycles[1].Status != "firing" {
			t.Fatalf("historical recovery attached to new episode: incident=%+v cycles=%+v", inc, cycles)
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

type reconcileMember string

func (m reconcileMember) Source(string) config.Component { return config.Component{URL: string(m)} }

func TestReconcileResetsMissesWhenMembersChange(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("CPU", "fp1", t0))
	member := func() *alertmanager.Client {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[]"))
		}))
		t.Cleanup(server.Close)
		return alertmanager.New(reconcileMember(server.URL), nil)
	}
	first, next := member(), member()
	var history reconciliationHistory
	for i, client := range []*alertmanager.Client{first, next, next} {
		at := t0.Add(reconcileGrace + time.Duration(i)*reconcileInterval)
		if err := e.service.reconcileSource(t.Context(), client.ReconciliationSource(), at, &history); err != nil {
			t.Fatal(err)
		}
		if got := e.only(); (got.Status == StatusResolved) != (i == 2) {
			t.Fatalf("snapshot %d: %+v", i, got)
		}
	}
}

type refreshClient struct{ read ActiveFingerprints }

func (c refreshClient) ActiveFingerprints(ctx context.Context) (alertmanager.AlertRounds, error) {
	return c.read(ctx)
}

func (c refreshClient) ReconciliationSource() alertmanager.ReconciliationSource {
	return alertmanager.ReconciliationSource{Read: c.read}
}

func TestSuppressionRefreshRunsInReconciler(t *testing.T) {
	e := newEnv(t, testToken)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	deadline := make(chan bool, 1)
	go func() {
		defer close(done)
		e.service.Reconcile(ctx, refreshClient{read: func(ctx context.Context) (alertmanager.AlertRounds, error) {
			until, ok := ctx.Deadline()
			deadline <- ok && time.Until(until) <= suppressionRefreshTimeout
			<-ctx.Done()
			return nil, ctx.Err()
		}})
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

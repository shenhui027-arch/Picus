package incidents

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"picus/internal/alertmanager"
)

func TestReconcile(t *testing.T) {
	ctx := context.Background()
	now := t0.Add(2 * reconcileGrace)
	empty := func(context.Context) (map[string]alertmanager.AlertState, error) { return nil, nil }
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
		check(e, empty, now.Add(reconcileInterval), missing)
		inc := e.only()
		if inc.Status != StatusResolved || inc.FiringCount != 0 {
			t.Fatalf("after second miss: incident=%+v", inc)
		}
		var count int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM incident_alerts WHERE incident_id = $1 AND status = 'resolved'`, inc.ID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 2 {
			t.Fatalf("resolved alerts = %d, want 2", count)
		}
		if g := e.group(inc.ID); g.Status != StatusResolved || g.EndedAt == nil {
			t.Fatalf("after second miss: fault group=%+v", g)
		}
	})

	t.Run("a listed fingerprint clears its miss", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		missing := check(e, empty, now, nil)
		active := func(context.Context) (map[string]alertmanager.AlertState, error) {
			return map[string]alertmanager.AlertState{"fp1": {}}, nil
		}
		missing = check(e, active, now.Add(reconcileInterval), missing)
		if inc := e.only(); len(missing) != 0 || inc.Status != StatusFiring || inc.FiringCount != 1 {
			t.Fatalf("while still listed: missing=%v incident=%+v", missing, inc)
		}
	})

	t.Run("a failed lookup preserves the previous miss", func(t *testing.T) {
		e := newEnv(t, testToken)
		e.mustSend(firing("CPU", "fp1", t0))
		previous := check(e, empty, now, nil)
		want := maps.Clone(previous)
		unavailable := errors.New("alertmanager unavailable")
		active := func(context.Context) (map[string]alertmanager.AlertState, error) { return nil, unavailable }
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
	states := map[string]alertmanager.AlertState{
		"fp1": {State: "suppressed", SilencedBy: []string{"s1"}},
		"fp2": {State: "active"},
	}
	active := func(context.Context) (map[string]alertmanager.AlertState, error) { return states, nil }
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
	states["fp2"] = alertmanager.AlertState{State: "suppressed", InhibitedBy: []string{"i1"}}
	refresh()
	inc := e.only()
	if !inc.Suppressed || !slices.Equal(inc.SilencedBy, []string{"s1"}) || inc.Status != StatusFiring {
		t.Fatalf("all firing alerts are suppressed: %+v", inc)
	}
	e.mustSend(firing("DiskFull", "disk", now.Add(time.Second), "host", "node-1"))
	if disk := e.incidentOf("DiskFull", "node-1"); disk.GroupID == inc.GroupID {
		t.Fatalf("suppressed incident drew another member into group %d", inc.GroupID)
	}
	states["fp1"] = alertmanager.AlertState{State: "active"}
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
		e.service.Reconcile(ctx, func(ctx context.Context) (map[string]alertmanager.AlertState, error) {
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

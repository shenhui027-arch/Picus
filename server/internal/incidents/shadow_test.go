package incidents

import (
	"maps"
	"testing"
	"time"
)

func TestShadowAlertWebhookKeepsOnlyFiringHistory(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	const rule = "host_load_per_core"
	shadow := firing("AnomalyHostLoadPerCore", "shadow-generation", now.Add(-time.Hour), labelShadow, "true", "picus_anomaly", rule)
	earlier := shadow
	earlier.StartsAt = shadow.StartsAt.Add(-time.Hour)
	expired := now.Add(-shadowRetention - time.Hour)
	if _, err := e.pool.Exec(ctx, `INSERT INTO anomaly_shadow_firings (fingerprint, starts_at, rule)
		VALUES ('expired-shadow', $1, $2)`, expired, rule); err != nil {
		t.Fatal(err)
	}
	e.mustSend(shadow, resolved(earlier), firing("MissingShadowRule", "missing-shadow-rule", now, labelShadow, "true"))
	if items := e.all(); len(items) != 0 {
		t.Fatalf("shadow body created incidents: %+v", items)
	}
	read := func(start time.Time) (*time.Time, time.Time) {
		t.Helper()
		var end *time.Time
		var received time.Time
		var gotRule, marker string
		if err := e.pool.QueryRow(ctx, `SELECT ends_at, received_at, rule, labels->>'picus_shadow'
			FROM anomaly_shadow_firings WHERE fingerprint = $1 AND starts_at = $2`, shadow.Fingerprint, start).
			Scan(&end, &received, &gotRule, &marker); err != nil {
			t.Fatal(err)
		}
		if gotRule != rule || marker != "true" {
			t.Fatalf("stored rule=%q, shadow=%q", gotRule, marker)
		}
		return end, received
	}
	end, received := read(shadow.StartsAt)
	if end != nil {
		t.Fatalf("firing already ended at %v", end)
	}
	_, earlierReceived := read(earlier.StartsAt)
	ordinary := shadow
	ordinary.Fingerprint = "ordinary"
	ordinary.Labels = maps.Clone(shadow.Labels)
	delete(ordinary.Labels, labelShadow)
	ordinary.Labels["instance"] = "host-1"
	e.mustSend(shadow, ordinary, resolved(shadow), earlier)
	e.mustSend(shadow, resolved(shadow), resolved(earlier))
	if incident := e.only(); incident.Rule != ordinary.Labels["alertname"] || incident.Status != StatusFiring {
		t.Fatalf("mixed body created the wrong incident: %+v", incident)
	}
	var count, ordinaryCount int
	if err := e.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE fingerprint = $1 AND starts_at = $2)
		FROM incident_alert_generations`, ordinary.Fingerprint, ordinary.StartsAt).Scan(&count, &ordinaryCount); err != nil || count != 1 || ordinaryCount != 1 {
		t.Fatalf("incident generations = %d, ordinary = %d, want one ordinary generation (%v)", count, ordinaryCount, err)
	}
	for _, tc := range []struct {
		alert    webhookAlert
		received time.Time
	}{{shadow, received}, {earlier, earlierReceived}} {
		end, gotReceived := read(tc.alert.StartsAt)
		if end == nil || !end.Equal(resolved(tc.alert).EndsAt) || !gotReceived.Equal(tc.received) {
			t.Fatalf("generation %v: end=%v, received=%v (initially %v)", tc.alert.StartsAt, end, gotReceived, tc.received)
		}
	}
	next := shadow
	next.StartsAt = now.Add(-time.Minute)
	e.mustSend(next, next)
	if end, _ := read(next.StartsAt); end != nil {
		t.Fatalf("new shadow firing already ended at %v", end)
	}
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM anomaly_shadow_firings
		WHERE fingerprint IN ('shadow-generation', 'expired-shadow', 'missing-shadow-rule', 'ordinary')`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("shadow rows = %d, want 3 (%v)", count, err)
	}
}

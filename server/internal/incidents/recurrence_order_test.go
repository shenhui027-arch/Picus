package incidents

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
)

// The same physical gap must survive body order, a missed recovery followed by
// a restart, and a complete reversal in which only the newer alert was known.
func TestRecurrenceWindowDeliveryOrders(t *testing.T) {
	for _, fp := range []string{"A", "B"} {
		a := firing("Latency", "A", t0, "host", "db", "severity", "warning")
		a.Annotations["summary"] = "earlier"
		end := recoveredAt(a, t0.Add(5*time.Minute))
		b := firing("Latency", fp, t0.Add(20*time.Minute), "host", "db", "severity", "critical")
		b.Annotations["summary"] = "later"
		for _, tc := range []struct {
			name                  string
			batches               [][]webhookAlert
			corrected, historical bool
		}{
			{"ordered", [][]webhookAlert{{a}, {end}, {b}}, false, false},
			{"reversed body", [][]webhookAlert{{b, end, a}}, false, false},
			{"reversed after firing", [][]webhookAlert{{a}, {b, end}}, false, false},
			{"late end", [][]webhookAlert{{a}, {b}, {end}}, true, false},
			{"later first", [][]webhookAlert{{b}, {a}, {end}}, true, true},
			{"earlier full body", [][]webhookAlert{{b}, {a, end}}, true, true},
			{"history after restart", [][]webhookAlert{{b}, {end}, {a}}, true, true},
		} {
			t.Run(fmt.Sprintf("fp=%s/%s", fp, tc.name), func(t *testing.T) {
				e := newEnv(t, testToken)
				ctx := t.Context()
				for _, batch := range tc.batches {
					e.restart(e.changes)
					e.mustSend(batch...)
				}
				items := e.all()
				if len(items) != 2 {
					t.Fatalf("incidents: %+v", items)
				}
				later, earlier := items[0], items[1]
				if later.GroupKey != earlier.GroupKey || later.GroupID == earlier.GroupID || later.GroupID == 0 || earlier.GroupID == 0 ||
					later.Status != StatusFiring || later.FiringCount != 1 || later.Title != "later" || later.Severity != "P1" ||
					earlier.Status != StatusResolved || earlier.FiringCount != 0 || earlier.Title != "earlier" || earlier.Severity != "P3" {
					t.Fatalf("incident boundary: %+v", items)
				}
				for _, pair := range []struct {
					inc   Incident
					alert webhookAlert
				}{{earlier, a}, {later, b}} {
					inc, alert := pair.inc, pair.alert
					cycles := e.cycles(inc.ID)
					alerts, err := listAlerts(ctx, e.pool, inc.ID)
					if err != nil || inc.AlertCount != 1 || len(cycles) != 1 || cycles[0].TriggerCount != 1 ||
						len(alerts) != 1 || alerts[0].Summary != alert.Annotations["summary"] || alerts[0].Status != inc.Status ||
						!inc.StartedAt.Equal(alert.StartsAt.Truncate(time.Microsecond)) || inc.Labels["severity"] != alert.Labels["severity"] {
						t.Fatalf("incident=%+v cycles=%+v alerts=%+v err=%v", inc, cycles, alerts, err)
					}
					var count int
					var began time.Time
					var ended *time.Time
					if err := e.pool.QueryRow(ctx, `SELECT count(*), min(e.started_at), max(e.ended_at)
						FROM incident_episodes e JOIN incident_alert_generations g ON g.episode_id=e.id AND g.incident_id=e.incident_id
						WHERE e.incident_id=$1`, inc.ID).Scan(&count, &began, &ended); err != nil || count != 1 || !began.Equal(inc.StartedAt) ||
						(inc.ID == earlier.ID && (ended == nil || !ended.Equal(end.EndsAt.Truncate(time.Microsecond)) || cycles[0].Status == "firing")) ||
						(inc.ID == later.ID && (ended != nil || cycles[0].Status != "firing")) {
						t.Fatalf("incident=%d episode=%v→%v count=%d cycles=%+v err=%v", inc.ID, began, ended, count, cycles, err)
					}
				}
				openings := map[int64]int{}
				for _, c := range e.changes.of(ChangeCycleOpened) {
					if !c.Quiet {
						openings[c.Incident.ID]++
					}
				}
				if openings[later.ID] != 1 || openings[earlier.ID] != 1 && !tc.historical || openings[earlier.ID] != 0 && tc.historical {
					t.Fatalf("live first reports: %v", openings)
				}
				replay := &recorder{}
				e.restart(replay)
				e.mustSend(b, end, a)
				e.mustSend(end)
				e.mustSend(b)
				if len(replay.changes) != 0 || len(e.all()) != 2 {
					t.Fatalf("replay effects: %v, %+v", kindsOf(replay.changes), e.all())
				}
				var audits, links int
				if err := e.pool.QueryRow(ctx, `SELECT
					(SELECT count(*) FROM audit_log WHERE action = 'incident.window_corrected'
					 AND detail->>'previous_incident_id' = $1 AND detail->>'next_incident_id' = $2),
					(SELECT count(*) FROM incident_timeline WHERE code = $3)`,
					fmt.Sprint(earlier.ID), fmt.Sprint(later.ID), TimelineWindowCorrected).Scan(&audits, &links); err != nil ||
					(tc.corrected && (audits != 1 || links != 2)) || (!tc.corrected && (audits != 0 || links != 0)) {
					t.Fatalf("audit count=%d timeline links=%d err=%v", audits, links, err)
				}
				e.passStabilityWindow()
				if alerts, total, err := e.service.ActiveAlerts(ctx, nil, 10, 0); err != nil || total != 1 || alerts[0].ID != later.ID {
					t.Fatalf("active alerts=%+v total=%d err=%v", alerts, total, err)
				}
			})
		}
	}
}

func TestRecurrenceWindowRequiresACompleteGap(t *testing.T) {
	a := firing("Load", "A", t0)
	b := firing("Load", "B", t0.Add(20*time.Minute))
	for _, tc := range []struct {
		name  string
		other []webhookAlert
		end   time.Time
	}{
		{"at window", nil, t0.Add(10 * time.Minute)},
		{"missing end", nil, time.Time{}},
		{"future end", nil, time.Now().Add(2 * time.Hour)},
		{"still firing", []webhookAlert{firing("Load", "C", t0.Add(time.Minute))}, t0.Add(5 * time.Minute)},
		{"bridged", []webhookAlert{recoveredAt(firing("Load", "C", t0.Add(time.Minute)), t0.Add(11*time.Minute))}, t0.Add(5 * time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.mustSend(append([]webhookAlert{a}, tc.other...)...)
			e.mustSend(b)
			e.mustSend(recoveredAt(a, tc.end))
			if inc := e.only(); inc.Status != StatusFiring || len(e.changes.of(ChangeCycleOpened)) != 1 {
				t.Fatalf("incident=%+v changes=%v", inc, e.changes.kinds())
			}
		})
	}
}

func TestRecurrenceCorrectionIsAtomic(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Load", "A", t0)
	b := firing("Load", "B", t0.Add(20*time.Minute))
	e.mustSend(a)
	e.mustSend(b)
	original := e.only()
	end := recoveredAt(a, t0.Add(5*time.Minute))
	e.service.OnChange(func(_ context.Context, _ pgx.Tx, c Change) error {
		if c.Kind == ChangeCycleOpened {
			return errors.New("test enqueue failure")
		}
		return nil
	})
	if rec := e.send(end); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if inc := e.only(); inc.ID != original.ID || inc.FiringCount != 2 || e.cycles(inc.ID)[0].TriggerCount != 2 {
		t.Fatalf("partial split: %+v", inc)
	}
	e.restart(&recorder{})
	e.mustSend(end)
	if len(e.all()) != 2 || len(e.changes.of(ChangeCycleOpened)) != 1 {
		t.Fatalf("retry: %+v changes=%v", e.all(), e.changes.kinds())
	}
}

func TestRecurrenceCorrectionPreservesManualHistory(t *testing.T) {
	for _, action := range []string{"acknowledge", "resolve", "close"} {
		t.Run(action, func(t *testing.T) {
			e := newEnv(t, testToken)
			a := firing("Load", "A", t0)
			b := firing("Load", "B", t0.Add(20*time.Minute))
			e.mustSend(a)
			e.mustSend(b)
			id := e.only().ID
			operator := e.login("ops", "operator")
			rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/%s", id, action), `{"confirm_firing":true,"note":"manual decision"}`, operator)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", action, rec.Code, rec.Body)
			}
			e.restart(&recorder{})
			e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
			e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
			var notes int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM incident_timeline
				WHERE incident_id=$1 AND kind='human' AND text='manual decision'`, id).Scan(&notes); err != nil || notes != 1 {
				t.Fatalf("human history=%d err=%v", notes, err)
			}
			if action == "acknowledge" {
				items := e.all()
				if len(items) != 2 || items[1].ID != id || items[1].Assignee != "ops" || items[1].Status != StatusResolved ||
					items[0].Assignee != "" || items[0].Status != StatusFiring {
					t.Fatalf("acknowledgement moved to another incident: %+v", items)
				}
			} else {
				if inc := e.only(); inc.ID != id || inc.Status == StatusFiring || inc.FiringCount != 2 || len(e.changes.changes) != 0 {
					t.Fatalf("manual end altered: %+v changes=%v", inc, e.changes.kinds())
				}
				var deferred int
				if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log
					WHERE action='incident.window_correction_deferred' AND target=$1 AND detail->>'reason' IN ('manual','closed')`,
					fmt.Sprintf("incident:%d", id)).Scan(&deferred); err != nil || deferred != 1 {
					t.Fatalf("deferred audits=%d err=%v", deferred, err)
				}
			}
		})
	}
}

func TestRecurrenceCorrectionPreservesPostmortem(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Disk", "fp", t0)
	b := firing("Disk", "fp", t0.Add(20*time.Minute))
	e.mustSend(a)
	e.mustSend(b)
	e.mustSend(resolved(b))
	e.passStabilityWindow()
	before := e.only()
	var episode int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO postmortems (incident_id,episode_id,status,summary)
		SELECT incident_id,id,'confirmed','reviewed' FROM incident_episodes WHERE incident_id=$1 ORDER BY id DESC LIMIT 1
		RETURNING episode_id`, before.ID).Scan(&episode); err != nil {
		t.Fatal(err)
	}
	e.restart(&recorder{})
	for range 2 {
		e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
	}
	if inc := e.only(); inc.ID != before.ID || inc.AlertCount != 2 || inc.Status != StatusResolved || len(e.changes.changes) != 0 {
		t.Fatalf("reviewed incident altered: %+v", inc)
	}
	var linked, audits int
	if err := e.pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM postmortems p JOIN incident_episodes e ON (p.incident_id,p.episode_id)=(e.incident_id,e.id)
		 WHERE p.incident_id=$1 AND p.episode_id=$2 AND p.summary='reviewed'),
		(SELECT count(*) FROM audit_log WHERE action='incident.window_correction_deferred' AND detail->>'reason'='postmortem')`,
		before.ID, episode).Scan(&linked, &audits); err != nil || linked != 1 || audits != 1 {
		t.Fatalf("postmortem links=%d deferred audits=%d err=%v", linked, audits, err)
	}
}

func TestRecurrenceCorrectsAnAlreadyReplacedGeneration(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Load", "same", t0)
	b := firing("Load", "same", t0.Add(20*time.Minute))
	c := firing("Load", "same", t0.Add(40*time.Minute))
	a.Annotations["summary"], b.Annotations["summary"], c.Annotations["summary"] = "first", "second", "third"
	for _, alert := range []webhookAlert{a, b, c, recoveredAt(b, t0.Add(25*time.Minute))} {
		e.mustSend(alert)
	}
	items := e.all()
	if len(items) != 2 || items[0].Title != "third" || items[1].AlertCount != 2 {
		t.Fatalf("before first recovery: %+v", items)
	}
	activeID := items[0].ID
	e.restart(&recorder{})
	for range 2 {
		e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
		e.mustSend(a, b, c)
	}
	items = e.all()
	if len(items) != 3 || items[0].ID != activeID || items[0].Status != StatusFiring ||
		items[1].Title != "second" || items[1].Status != StatusResolved || items[2].Title != "first" ||
		items[2].Status != StatusResolved || len(e.changes.changes) != 0 {
		t.Fatalf("corrected history=%+v changes=%v", items, e.changes.kinds())
	}
	for _, inc := range items {
		if cycles := e.cycles(inc.ID); inc.AlertCount != 1 || len(cycles) != 1 || cycles[0].TriggerCount != 1 {
			t.Fatalf("incident=%+v cycles=%+v", inc, cycles)
		}
	}
	// The backfilled middle interval has the newest database ID. Once C ends,
	// a recurrence within C's window must nevertheless reopen C.
	e.mustSend(recoveredAt(c, t0.Add(45*time.Minute)))
	e.mustSend(firing("Load", "same", t0.Add(50*time.Minute)))
	if items := e.all(); len(items) != 3 || items[0].ID != activeID || items[0].Status != StatusFiring {
		t.Fatalf("backfill changed latest incident: %+v", items)
	}
}

func TestRecurrenceMovesAnInferredRecoveryWithItsGeneration(t *testing.T) {
	for _, fp := range []string{"A", "B"} {
		t.Run(fp, func(t *testing.T) {
			e := newEnv(t, testToken)
			a := firing("Load", "A", t0)
			b := firing("Load", fp, t0.Add(20*time.Minute))
			e.mustSend(a)
			e.mustSend(b)
			snapshot := func(alert webhookAlert) ActiveFingerprints {
				return func(context.Context) (alertmanager.AlertRounds, error) {
					return alertmanager.AlertRounds{alert.Fingerprint: {alert.StartsAt.Truncate(time.Millisecond): {
						AlertState: alertmanager.AlertState{State: "active"},
					}}}, nil
				}
			}
			missing, err := e.service.reconcileOnce(t.Context(), snapshot(a), t0.Add(31*time.Minute), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.service.reconcileOnce(t.Context(), snapshot(a), t0.Add(36*time.Minute), missing); err != nil {
				t.Fatal(err)
			}
			e.restart(&recorder{})
			e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
			items := e.all()
			if len(items) != 2 || items[0].Status != StatusResolved || items[1].Status != StatusResolved ||
				len(e.changes.of(ChangeCreated)) != 0 || len(e.changes.of(ChangeCycleOpened)) != 0 {
				t.Fatalf("unexpected historical notification: %+v changes=%v", items, kindsOf(e.changes.changes))
			}
			if _, err := e.service.reconcileOnce(t.Context(), snapshot(b), t0.Add(41*time.Minute), nil); err != nil {
				t.Fatal(err)
			}
			items = e.all()
			var retracted int
			for _, line := range e.timeline(items[0].ID) {
				if (line.Code == TimelineAlertReconciliationRetracted || line.Code == TimelineAutoReconciliationRetracted) &&
					len(line.PreviousVersions) == 1 {
					retracted++
				}
			}
			if items[0].Status != StatusFiring || items[1].Status != StatusResolved || retracted != 2 {
				t.Fatalf("lost reconciliation evidence: incidents=%+v timeline=%+v", items, e.timeline(items[0].ID))
			}
		})
	}
}

func TestRecurrenceRoutesPendingTriggersAfterTheSplit(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Load", "A", t0, "host", "db", "severity", "warning")
	b := firing("Load", "B", t0.Add(20*time.Minute), "host", "db", "severity", "warning")
	c := firing("Load", "C", t0.Add(21*time.Minute), "host", "db", "severity", "critical")
	e.mustSend(a)
	original := e.only().ID
	e.mustSend(b)
	e.restart(&recorder{})
	e.mustSend(c, recoveredAt(a, t0.Add(5*time.Minute)))
	e.mustSend(c, recoveredAt(a, t0.Add(5*time.Minute)))
	items := e.all()
	if len(items) != 2 || items[1].ID != original || items[1].Severity != "P3" || items[1].AlertCount != 1 ||
		items[0].Severity != "P1" || items[0].AlertCount != 2 || e.cycles(original)[0].TriggerCount != 1 ||
		e.cycles(items[0].ID)[0].TriggerCount != 2 {
		t.Fatalf("wrong trigger ownership: %+v", items)
	}
	opened := e.changes.of(ChangeCycleOpened)
	if len(opened) != 1 || opened[0].Incident.ID != items[0].ID || opened[0].Incident.Labels["severity"] != "critical" ||
		len(e.changes.of(ChangeCycleTriggered)) != 0 {
		t.Fatalf("stale escalation or missing first alert: %+v", e.changes.changes)
	}
}

func TestRecurrenceBackfillsOverlappingHistoryTogether(t *testing.T) {
	a := recoveredAt(firing("Load", "A", t0, "host", "db"), t0.Add(5*time.Minute))
	d := recoveredAt(firing("Load", "D", t0.Add(2*time.Minute), "host", "db", "severity", "critical"), t0.Add(6*time.Minute))
	b := firing("Load", "B", t0.Add(20*time.Minute), "host", "db")
	for _, tc := range []struct {
		name    string
		batches [][]webhookAlert
	}{
		{"one body", [][]webhookAlert{{d, a}}},
		{"separate", [][]webhookAlert{{a}, {d}}},
		{"separate reversed", [][]webhookAlert{{d}, {a}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.mustSend(b)
			active := e.only().ID
			rec := &recorder{}
			for _, group := range tc.batches {
				e.restart(rec)
				e.mustSend(group...)
			}
			e.mustSend(b, a, d)
			items := e.all()
			if len(items) != 2 || items[0].ID != active || items[0].AlertCount != 1 || items[1].Status != StatusResolved ||
				items[1].Severity != "P1" || items[1].AlertCount != 2 || !items[1].StartedAt.Equal(t0.Truncate(time.Microsecond)) ||
				items[1].ResolvedAt == nil || !items[1].ResolvedAt.Equal(d.EndsAt.Truncate(time.Microsecond)) || len(rec.changes) != 0 {
				t.Fatalf("history=%+v changes=%+v", items, rec.changes)
			}
			if cycles := e.cycles(items[1].ID); len(cycles) != 1 || cycles[0].TriggerCount != 2 || cycles[0].Status != "resolved" {
				t.Fatalf("history cycles=%+v", cycles)
			}
			var auto, recovered int
			for _, line := range e.timeline(items[1].ID) {
				if line.Code == TimelineAutoResolved && line.At.Equal(*items[1].ResolvedAt) {
					auto++
				}
				if line.Code == TimelineAlertRecovered {
					recovered++
				}
			}
			if auto != 1 || recovered != 2 {
				t.Fatalf("historical recovery evidence: %+v", e.timeline(items[1].ID))
			}
			var episodes, generations int
			if err := e.pool.QueryRow(t.Context(), `SELECT count(DISTINCT e.id), count(*) FROM incident_episodes e
				JOIN incident_alert_generations g ON g.episode_id=e.id AND g.incident_id=e.incident_id WHERE e.incident_id=$1`,
				items[1].ID).Scan(&episodes, &generations); err != nil || episodes != 1 || generations != 2 {
				t.Fatalf("episodes=%d generations=%d err=%v", episodes, generations, err)
			}
		})
	}
}

func TestRecurrenceBackfillsMultipleCompleteGenerationsInReverse(t *testing.T) {
	for _, fp := range []string{"B", "A"} {
		for _, start := range []time.Duration{0, 14 * time.Minute} {
			t.Run(fmt.Sprintf("fingerprint=%s/start=%s", fp, start), func(t *testing.T) {
				e := newEnv(t, testToken)
				a := firing("Load", fp, t0.Add(start), "host", "db", "severity", "critical")
				a.Annotations["summary"] = "earliest"
				b := firing("Load", "B", t0.Add(20*time.Minute), "host", "db", "severity", "warning")
				b.Annotations["summary"] = "middle"
				c := firing("Load", "B", t0.Add(40*time.Minute), "host", "db", "severity", "warning")
				e.mustSend(c)
				active := e.only().ID
				early := recoveredAt(a, a.StartsAt.Add(time.Minute))
				middle := recoveredAt(b, t0.Add(25*time.Minute))
				rec := &recorder{}
				for _, batch := range [][]webhookAlert{{middle}, {early}, {c, b, a, early, middle}, {middle}, {early}} {
					e.restart(rec)
					e.mustSend(batch...)
				}
				want := 3
				if start > 0 {
					want = 2 // A and B are within the same recurrence window.
				}
				items := e.all()
				if len(items) != want || items[0].ID != active || items[0].AlertCount != 1 || items[0].Status != StatusFiring ||
					items[1].Status != StatusResolved || items[len(items)-1].Severity != "P1" ||
					!items[len(items)-1].StartedAt.Equal(a.StartsAt.Truncate(time.Microsecond)) || len(rec.changes) != 0 {
					t.Fatalf("backfilled intervals=%+v changes=%v", items, rec.changes)
				}
				alerts, err := listAlerts(t.Context(), e.pool, items[1].ID)
				if err != nil || len(alerts) == 0 || fp == "B" && (len(alerts) != 1 || alerts[0].Summary != "middle") {
					t.Fatalf("lost latest fingerprint row: %+v err=%v", alerts, err)
				}
				var generations, audits, triggers int
				if err := e.pool.QueryRow(t.Context(), `SELECT
					(SELECT count(*) FROM incident_alert_generations g JOIN incident_alert_cycles c
						ON c.id=g.cycle_id AND c.incident_id=g.incident_id WHERE g.incident_id<>$1 AND c.quiet
						AND g.resolved_received_at IS NOT NULL),
					(SELECT count(*) FROM audit_log WHERE action='incident.window_corrected'),
					(SELECT sum(trigger_count) FROM incident_alert_cycles WHERE incident_id<>$1)`, active).
					Scan(&generations, &audits, &triggers); err != nil || generations != 2 || audits != 2 || triggers != 2 {
					t.Fatalf("generations=%d audits=%d triggers=%d err=%v", generations, audits, triggers, err)
				}
			})
		}
	}
}

func TestRecurrenceProtectsAnAlreadyNotifiedCycle(t *testing.T) {
	for _, ended := range []time.Duration{5 * time.Minute, 15 * time.Minute} {
		t.Run(ended.String(), func(t *testing.T) {
			e := newEnv(t, testToken)
			a := firing("Load", "A", t0)
			e.mustSend(a)
			empty := func(context.Context) (alertmanager.AlertRounds, error) { return nil, nil }
			missing, err := e.service.reconcileOnce(t.Context(), empty, t0.Add(10*time.Minute), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.service.reconcileOnce(t.Context(), empty, t0.Add(15*time.Minute), missing); err != nil {
				t.Fatal(err)
			}
			e.passStabilityWindow()
			b := firing("Load", "A", t0.Add(20*time.Minute))
			e.mustSend(b)
			id := e.only().ID
			cycles := e.cycles(id)
			if len(cycles) != 2 || len(e.changes.of(ChangeCycleOpened)) != 2 {
				t.Fatalf("setup cycles=%+v", cycles)
			}
			e.restart(&recorder{})
			e.mustSend(recoveredAt(a, t0.Add(ended)))
			e.mustSend(recoveredAt(a, t0.Add(ended)), b)
			e.passStabilityWindow()
			got := e.cycles(id)
			if e.only().ID != id || len(got) != 2 || got[0].ID != cycles[0].ID || got[0].Status != "resolved" ||
				got[1].ID != cycles[1].ID || got[1].Status != "firing" || len(e.changes.changes) != 0 {
				t.Fatalf("cycles=%+v changes=%+v", got, e.changes.changes)
			}
			var inferred bool
			var reported time.Time
			var deferred, evidence int
			err = e.pool.QueryRow(t.Context(), `SELECT `+EpisodeRecoveryInferredSQL+`, g.ends_at,
				(SELECT count(*) FROM audit_log WHERE action='incident.window_correction_deferred'
					AND detail->>'reason'='independent_cycle'),
				(SELECT count(*) FROM incident_timeline t WHERE t.incident_id=$1 AND t.code IN ($3,$4)
					AND jsonb_array_length(t.previous_versions)=1)
				FROM incident_episodes e JOIN incident_alert_generations g ON g.episode_id=e.id
				WHERE e.incident_id=$1 AND g.starts_at=$2 AND g.resolved_received_at IS NOT NULL`,
				id, a.StartsAt, TimelineAlertRecovered, TimelineAutoResolved).Scan(&inferred, &reported, &deferred, &evidence)
			if err != nil || inferred || !reported.Equal(t0.Add(ended).Truncate(time.Microsecond)) ||
				(ended == 5*time.Minute && deferred != 1) || (ended == 15*time.Minute && deferred != 0) || evidence != 2 {
				t.Fatalf("inferred=%v reported=%v deferred=%d evidence=%d err=%v", inferred, reported, deferred, evidence, err)
			}
		})
	}
}

func TestRecurrenceSeparatesMultipleIntervalsInOneCorrection(t *testing.T) {
	a := firing("Load", "A", t0)
	b := firing("Load", "B", t0.Add(20*time.Minute))
	c := firing("Load", "C", t0.Add(40*time.Minute))
	for _, order := range [][]webhookAlert{{a, b, c}, {c, b, a}} {
		t.Run(order[0].Fingerprint+" first", func(t *testing.T) {
			e := newEnv(t, testToken)
			for _, alert := range order {
				e.mustSend(alert)
			}
			e.restart(&recorder{})
			ends := []webhookAlert{recoveredAt(b, t0.Add(25*time.Minute)), recoveredAt(a, t0.Add(5*time.Minute))}
			e.mustSend(ends...)
			e.restart(&recorder{})
			e.mustSend(ends...)
			e.mustSend(a, b, c)
			items := e.all()
			if len(items) != 3 || len(e.changes.changes) != 0 {
				t.Fatalf("intervals=%+v replay=%+v", items, e.changes.changes)
			}
			for i, inc := range items {
				var matches int
				if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM incident_alert_generations g
					JOIN incident_episodes e ON (e.id,e.incident_id)=(g.episode_id,g.incident_id)
					JOIN incident_alert_cycles c ON (c.id,c.incident_id)=(g.cycle_id,g.incident_id)
					WHERE g.incident_id=$1 AND c.trigger_count=1 AND e.started_at=g.starts_at AND
					((e.ended_at IS NULL AND c.status='firing')=$2) AND e.ended_at IS NOT DISTINCT FROM g.ends_at`,
					inc.ID, i == 0).Scan(&matches); err != nil || matches != 1 || inc.AlertCount != 1 {
					t.Fatalf("incident=%+v matches=%d err=%v cycles=%+v", inc, matches, err, e.cycles(inc.ID))
				}
			}
		})
	}
}

func TestRecurrenceConfiguredWindowUsesDatabasePrecision(t *testing.T) {
	const window = 7 * time.Minute
	a := firing("Load", "A", t0)
	end := recoveredAt(a, t0.Add(5*time.Minute))
	for _, delta := range []time.Duration{-time.Microsecond, 0, time.Microsecond} {
		b := firing("Load", "A", end.EndsAt.Add(window+delta))
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late=%v", delta, late), func(t *testing.T) {
				e := newEnv(t, testToken)
				e.service.fusion.Window = window
				e.mustSend(a)
				if late {
					e.mustSend(b)
					e.mustSend(end)
				} else {
					e.mustSend(end)
					e.mustSend(b)
				}
				e.restart(&recorder{})
				e.service.fusion.Window = window
				e.mustSend(b, a, end)
				want := 1
				if delta > 0 {
					want = 2
				}
				if items := e.all(); len(items) != want || items[0].Status != StatusFiring || len(e.changes.changes) != 0 {
					t.Fatalf("incidents=%+v replay=%+v", items, e.changes.changes)
				}
			})
		}
	}
}

func TestRecurrenceDoesNotGuessMissingLegacySnapshots(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Load", "A", t0)
	b := firing("Load", "A", t0.Add(20*time.Minute))
	c := firing("Load", "A", t0.Add(40*time.Minute))
	for _, alert := range []webhookAlert{a, b, c} {
		e.mustSend(alert)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE incident_alert_generations SET alert_snapshot=NULL, cycle_id=NULL`); err != nil {
		t.Fatal(err)
	}
	e.restart(&recorder{})
	for range 2 {
		e.mustSend(recoveredAt(a, t0.Add(5*time.Minute)))
	}
	var audits int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log
		WHERE action='incident.window_correction_deferred' AND detail->>'reason'='incomplete_history'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("deferred audits=%d err=%v", audits, err)
	}
	if inc := e.only(); inc.Status != StatusFiring || inc.AlertCount != 3 || len(e.changes.changes) != 0 {
		t.Fatalf("altered unknown history: %+v changes=%+v", inc, e.changes.changes)
	}
}

package incidents

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

// Alertmanager may deliver the notifications of an alert out of order (retries, an HA pair, a
// restart of Picus in the middle). What an incident ends up as is decided by the alerts' own times,
// so every order of the same notifications leaves the same incident: its status, how many times an
// investigation was asked for, and when each round of it ended.

// restart replaces the service as a restarted process would: nothing but the database carries over.
// Its changes go to rec.
func (e *testEnv) restart(rec *recorder) {
	e.t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(e.pool)
	service := New(e.pool, authService, config.Config{Security: config.Security{AlertWebhookToken: testToken}}, log)
	service.OnChange(rec.hook)
	e.service, e.changes = service, rec
	e.handler = httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, e.pool.Ping, service)
}

func recoveredAt(a webhookAlert, end time.Time) webhookAlert {
	a.Status = "resolved"
	a.EndsAt = end
	return a
}

// orderOutcome is what the incidents of a group key end up as after every notification arrived.
type orderOutcome struct {
	Incidents  int
	Status     string // of the newest incident
	Firing     int
	AlertCount int
	// Investigations counts the Created and Reopened changes: each is what asks for an investigation.
	Investigations int
	Resolved       int
	Episodes       []string // "start→end by", as offsets from t0
	Cycles         []string // "status×triggers"
	Timeline       []string // codes, oldest first
}

func offset(at time.Time) string { return at.Sub(t0.Truncate(time.Microsecond)).String() }

func (e *testEnv) outcome(changes []Change) orderOutcome {
	e.t.Helper()
	ctx := context.Background()
	items := e.all()
	var out orderOutcome
	out.Incidents = len(items)
	if len(items) == 0 {
		return out
	}
	inc := items[0]
	out.Status, out.Firing, out.AlertCount = inc.Status, inc.FiringCount, inc.AlertCount
	for _, c := range changes {
		switch c.Kind {
		case ChangeCreated, ChangeReopened:
			out.Investigations++
		case ChangeResolved:
			out.Resolved++
		}
	}
	rows, err := e.pool.Query(ctx, `SELECT started_at, ended_at, COALESCE(ended_by, '') FROM incident_episodes
		WHERE incident_id = $1 ORDER BY id`, inc.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for rows.Next() {
		var start time.Time
		var end *time.Time
		var by string
		if err := rows.Scan(&start, &end, &by); err != nil {
			e.t.Fatal(err)
		}
		span := offset(start) + "→"
		if end != nil {
			span += offset(*end) + " " + by
		}
		out.Episodes = append(out.Episodes, span)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	for _, c := range e.cycles(inc.ID) {
		out.Cycles = append(out.Cycles, fmt.Sprintf("%s×%d", c.Status, c.TriggerCount))
	}
	tl := e.timeline(inc.ID)
	for i := len(tl) - 1; i >= 0; i-- {
		out.Timeline = append(out.Timeline, tl[i].Code)
	}
	return out
}

// permutations lists every order of n deliveries.
func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for i := 0; i <= len(p); i++ {
			q := append(append(append([]int{}, p[:i]...), n-1), p[i:]...)
			out = append(out, q)
		}
	}
	return out
}

func TestDeliveryOrderDoesNotChangeTheOutcome(t *testing.T) {
	m := func(d time.Duration) time.Time { return t0.Add(d) }
	sameGen := firing("Order", "fp1", t0)
	first, again := firing("Order", "fp1", t0), firing("Order", "fp1", m(30*time.Minute))
	a, b := firing("Order", "fp1", t0), firing("Order", "fp2", t0)
	recoveredBoth := orderOutcome{Incidents: 1, Status: StatusResolved, AlertCount: 2, Investigations: 1, Resolved: 1,
		Episodes: []string{"0s→20m0s alert"}, Cycles: []string{"resolving×2"},
		Timeline: []string{TimelineAlertCreated, TimelineAlertFired, TimelineAlertRecovered, TimelineAlertRecovered, TimelineAutoResolved}}

	type scenario struct {
		name       string
		deliveries [][]webhookAlert
		// orders lists the orders delivered, by index into deliveries; nil means every order.
		orders [][]int
		want   orderOutcome
	}
	scenarios := []scenario{{
		// The recovery of a firing reaches Picus before the firing itself.
		name:       "recovery before its firing",
		deliveries: [][]webhookAlert{{sameGen}, {recoveredAt(sameGen, m(10*time.Minute))}},
		want: orderOutcome{Incidents: 1, Status: StatusResolved, AlertCount: 1, Investigations: 1, Resolved: 1,
			Episodes: []string{"0s→10m0s alert"}, Cycles: []string{"resolving×1"},
			Timeline: []string{TimelineAlertCreated, TimelineAlertRecovered, TimelineAutoResolved}},
	}, {
		// The alert recovered and fired again; the recovery of the first firing arrives after the
		// second firing. Alertmanager only starts the second after it sent the first, so something
		// of the first reaches Picus before the second does (orders with the second first are
		// left out: see orderingOfTheFirstGeneration).
		name:       "old recovery after the new firing",
		deliveries: [][]webhookAlert{{first}, {recoveredAt(first, m(10*time.Minute))}, {again}},
		orders:     [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}},
		want: orderOutcome{Incidents: 1, Status: StatusFiring, Firing: 1, AlertCount: 2, Investigations: 2, Resolved: 1,
			Episodes: []string{"0s→10m0s alert", "30m0s→"}, Cycles: []string{"firing×2"},
			Timeline: []string{TimelineAlertCreated, TimelineAlertRecovered, TimelineAutoResolved, TimelineAlertFired, TimelineReopened}},
	}, {
		// Two alerts of a round recover at 12:20 and 12:10, in one body in either order.
		name:       "two recoveries in one body",
		deliveries: [][]webhookAlert{{a, b}, {recoveredAt(a, m(20*time.Minute)), recoveredAt(b, m(10*time.Minute))}},
		orders:     [][]int{{0, 1}},
		want:       recoveredBoth,
	}, {
		name:       "two recoveries in one body, swapped",
		deliveries: [][]webhookAlert{{a, b}, {recoveredAt(b, m(10*time.Minute)), recoveredAt(a, m(20*time.Minute))}},
		orders:     [][]int{{0, 1}},
		want:       recoveredBoth,
	}, {
		// The same two recoveries in bodies of their own, the later one delivered first or last.
		name:       "two recoveries in two bodies",
		deliveries: [][]webhookAlert{{a, b}, {recoveredAt(a, m(20*time.Minute))}, {recoveredAt(b, m(10*time.Minute))}},
		orders:     [][]int{{0, 1, 2}, {0, 2, 1}},
		want:       recoveredBoth,
	}}

	for _, sc := range scenarios {
		orders := sc.orders
		if orders == nil {
			orders = permutations(len(sc.deliveries))
		}
		for _, order := range orders {
			// Restarting before every delivery: Alertmanager re-sends to a process that kept nothing in memory.
			for _, restartEach := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%v/restart=%v", sc.name, order, restartEach), func(t *testing.T) {
					e := newEnv(t, testToken)
					rec := e.changes
					for _, i := range order {
						if restartEach {
							e.restart(rec)
						}
						e.mustSend(sc.deliveries[i]...)
					}
					got := e.outcome(rec.changes)
					if !reflect.DeepEqual(got, sc.want) {
						t.Fatalf("outcome\n got %+v\nwant %+v", got, sc.want)
					}

					// After a restart Alertmanager delivers everything again, in either order: nothing changes.
					replay := &recorder{}
					e.restart(replay)
					for i := len(order) - 1; i >= 0; i-- {
						e.mustSend(sc.deliveries[order[i]]...)
					}
					for _, i := range order {
						e.mustSend(sc.deliveries[i]...)
					}
					if len(replay.changes) != 0 {
						t.Fatalf("redelivery emitted %v", kindsOf(replay.changes))
					}
					if again := e.outcome(rec.changes); !reflect.DeepEqual(again, sc.want) {
						t.Fatalf("after redelivery\n got %+v\nwant %+v", again, sc.want)
					}
				})
			}
		}
	}
}

func kindsOf(changes []Change) []string {
	var out []string
	for _, c := range changes {
		out = append(out, string(c.Kind))
	}
	return out
}

// A newer firing that reaches Picus before anything of the older one opens the incident by itself;
// the older firing and its recovery, arriving after it, are history and change nothing.
func TestOrderingOfTheFirstGeneration(t *testing.T) {
	first, again := firing("Order", "fp1", t0), firing("Order", "fp1", t0.Add(30*time.Minute))
	for _, order := range [][]webhookAlert{{again, first, recoveredAt(first, t0.Add(10*time.Minute))}, {again, recoveredAt(first, t0.Add(10*time.Minute)), first}} {
		e := newEnv(t, testToken)
		for _, alert := range order {
			e.mustSend(alert)
		}
		got := e.outcome(e.changes.changes)
		if got.Status != StatusFiring || got.Firing != 1 || got.Investigations != 1 || got.Resolved != 0 ||
			!reflect.DeepEqual(got.Episodes, []string{"30m0s→"}) {
			t.Fatalf("outcome: %+v", got)
		}
	}
}

// What Picus records of a generation: the alert's own times and, apart from them, when Picus received it.
func TestGenerationKeepsEventAndReceiptTimes(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("Times", "fp1", t0)
	before := time.Now()
	e.mustSend(recoveredAt(a, t0.Add(10*time.Minute)))
	e.mustSend(a)
	var startsAt, endsAt, received, resolvedReceived time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT starts_at, ends_at, received_at, resolved_received_at
		FROM incident_alert_generations WHERE fingerprint = 'fp1'`).Scan(&startsAt, &endsAt, &received, &resolvedReceived); err != nil {
		t.Fatal(err)
	}
	if !startsAt.Equal(t0.Truncate(time.Microsecond)) || !endsAt.Equal(t0.Add(10*time.Minute).Truncate(time.Microsecond)) {
		t.Fatalf("event times %v %v", startsAt, endsAt)
	}
	if received.Before(before.Add(-time.Second)) || resolvedReceived.Before(before.Add(-time.Second)) {
		t.Fatalf("receipt times %v %v", received, resolvedReceived)
	}
	if inc := e.only(); inc.Status != StatusResolved || !strings.Contains(inc.Title, "Times") {
		t.Fatalf("incident: %+v", inc)
	}
}

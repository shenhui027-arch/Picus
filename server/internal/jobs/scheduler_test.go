package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"
)

func TestWeightedPlanUsesSpareTurnsWithoutBreakingCaps(t *testing.T) {
	q := New(nil, nil)
	pending := make(map[string]demand)
	for _, kind := range []string{"notify_send", "investigation_run", "inspection_device", "data_retention"} {
		pending[kind] = demand{ready: 1000, priority: kindPriority(kind)}
	}
	count := func(active map[string]int, n int) map[string]int {
		got := map[string]int{}
		for _, kind := range q.plan(pending, active, n) {
			got[kind]++
		}
		return got
	}
	if got := count(nil, maxWorkers); got["notify_send"] != 8 || got["investigation_run"] != 1 ||
		got["inspection_device"]+got["data_retention"] != 1 {
		t.Fatalf("mixed grants = %v", got)
	}
	delete(pending, "investigation_run")
	if got := count(map[string]int{"inspection_device": 3, "data_retention": 1}, 6); got["notify_send"] != 6 {
		t.Fatalf("background saturation must leave all remaining slots to notifications, got %v", got)
	}
	delete(pending, "notify_send")
	if got := count(map[string]int{"inspection_device": 3}, 7); got["data_retention"] != 1 || got["inspection_device"] != 0 {
		t.Fatalf("aggregate and per-kind caps violated: %v", got)
	}
}

// Hold the offered load constant by replacing each job before its slot is
// released. One free slot per call is the worst case for a batch-only quota.
func TestSustainedPriorityBacklogAndDrain(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		name := "high-only"
		if mixed {
			name = "mixed"
		}
		t.Run(name, func(t *testing.T) {
			q, _ := newQueue(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			queued := make(map[int64]time.Time)
			insert := func(kind string) {
				t.Helper()
				submitted := time.Now()
				var id int64
				if err := testPool.QueryRow(ctx, `INSERT INTO jobs (kind, args, max_attempts)
					VALUES ($1, '{}', 1) RETURNING id`, kind).Scan(&id); err != nil {
					t.Fatal(err)
				}
				queued[id] = submitted
			}
			// The other high kind has an older, deeper backlog than notify_send.
			load := map[string]int{"action_execute": 32, "notify_send": 2}
			if mixed {
				load["investigation_run"], load["investigation_persist"] = 12, 2
				load["inspection_device"], load["data_retention"] = 12, 2
			}
			for _, kind := range []string{"action_execute", "notify_send", "investigation_run", "investigation_persist", "inspection_device", "data_retention"} {
				q.handlers[kind] = func(context.Context, row) (time.Time, error) { return time.Time{}, nil }
				for range load[kind] {
					insert(kind)
				}
			}
			start := time.Now()
			// Both fixtures open dispatch only after setup. Exclude the cost of
			// seeding the extra lower-priority rows from notification latency.
			for id := range queued {
				queued[id] = start
			}
			first, grants := map[string]int{}, map[string]int{}
			firstWait := map[string]time.Duration{}
			var notifyMax time.Duration
			var lastNotify, maxGap int
			for i := 1; i <= 60; i++ {
				rows, err := q.take(ctx, 1)
				if err != nil || len(rows) != 1 {
					t.Fatalf("grant %d: got %d jobs, err=%v", i, len(rows), err)
				}
				r := rows[0]
				if first[r.kind] == 0 {
					first[r.kind] = i
					firstWait[r.kind] = time.Since(start)
				}
				grants[r.kind]++
				if r.kind == "notify_send" {
					notifyMax = max(notifyMax, time.Since(queued[r.id]))
					maxGap = max(maxGap, i-lastNotify)
					lastNotify = i
				}
				delete(queued, r.id)
				insert(r.kind)
				q.run(ctx, r)
				if mixed && i%20 == 0 {
					for kind := range load {
						want := i / 20
						if kindPriority(kind) == priorityHigh {
							want = i * 8 / 20
						}
						if grants[kind] != want {
							t.Fatalf("after %d grants: got %v, want %d for %s", i, grants, want, kind)
						}
					}
				}
			}
			// Five seconds is this isolated, no-op worker fixture's time budget.
			// Production progress depends on worker slots actually becoming free.
			for kind := range load {
				if first[kind] == 0 || first[kind] > 20 || firstWait[kind] > 5*time.Second {
					t.Fatalf("kind %s starved: first=%v wait=%v", kind, first, firstWait)
				}
			}
			if first["notify_send"] > 2 || maxGap > 3 || !mixed && maxGap > 2 || notifyMax > 5*time.Second {
				t.Fatalf("notification progress: first=%v max_gap=%d max_wait=%s", first, maxGap, notifyMax)
			}
			if !mixed && grants["notify_send"]+grants["action_execute"] != 60 {
				t.Fatalf("high-only queue lost worker capacity: %v", grants)
			}
			if n := waiting(t); n != len(queued) {
				t.Fatalf("backlog=%d, want %d", n, len(queued))
			}
			stopped := time.Now()
			for len(queued) > 0 {
				rows, err := q.take(ctx, maxWorkers)
				if err != nil || len(rows) == 0 {
					t.Fatalf("drain stalled with %d jobs: %v", len(queued), err)
				}
				for _, r := range rows {
					if _, ok := queued[r.id]; !ok {
						t.Fatalf("duplicate or unknown claim %d", r.id)
					}
					delete(queued, r.id)
					q.run(ctx, r)
				}
			}
			if n := waiting(t); n != 0 {
				t.Fatalf("backlog after drain=%d", n)
			}
			t.Logf("offered=%v first_grant=%v first_wait=%v grants=%v load_duration=%s notify_max_gap=%d notify_max_wait=%s drain_duration=%s remaining=0",
				load, first, firstWait, grants, stopped.Sub(start), maxGap, notifyMax, time.Since(stopped))
		})
	}
}

func TestSlowWorkersLeaveLastSlotForPendingNotifications(t *testing.T) {
	for _, tc := range []struct {
		name  string
		batch int
		kinds []string
	}{
		{"single", 1, []string{"notify_send", "investigation_run"}},
		{"mixed-batches", maxWorkers, []string{"notify_send", "investigation_run", "inspection_device", "data_retention"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := newQueue(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var logs bytes.Buffer
			q.log = slog.New(slog.NewJSONHandler(&logs, nil))
			q.handlers["notify_send"] = func(context.Context, row) (time.Time, error) { return time.Time{}, nil }
			if _, err := testPool.Exec(ctx, `INSERT INTO jobs (kind, args, max_attempts)
				SELECT kind, '{}', 1 FROM unnest($1::text[]) AS t(kind) CROSS JOIN generate_series(1, 128)`, tc.kinds); err != nil {
				t.Fatal(err)
			}

			// Keep every normal/background lease in flight and release only
			// notification slots. Without headroom, grant 95 fills the last slot.
			held, sent := 0, 0
			for sent < 100 {
				rows, err := q.take(ctx, tc.batch)
				if err != nil || len(rows) == 0 {
					t.Fatalf("held=%d sent=%d stalled: %v", held, sent, err)
				}
				for _, r := range rows {
					if r.kind == "notify_send" {
						q.run(ctx, r)
						sent++
					} else {
						held++
					}
				}
				if held >= maxWorkers {
					t.Fatalf("slow jobs took all %d slots with notifications pending", held)
				}
			}
			if held != maxWorkers-1 {
				t.Fatalf("held=%d, want all but the last slot in use", held)
			}
			if _, err := testPool.Exec(ctx, `UPDATE jobs SET run_at = now() + interval '1 hour' WHERE kind = 'notify_send'`); err != nil {
				t.Fatal(err)
			}
			if rows, err := q.take(ctx, maxWorkers); err != nil || len(rows) != 1 || rows[0].kind == "notify_send" {
				t.Fatalf("unneeded high-priority slot was not borrowed: rows=%+v err=%v", rows, err)
			}

			observed := map[string]bool{}
			decoder := json.NewDecoder(&logs)
			for decoder.More() {
				var sample struct {
					Kind       string
					Ready      *int
					LowerBound int `json:"ready_at_least"`
				}
				if err := decoder.Decode(&sample); err != nil {
					t.Fatal(err)
				}
				if sample.Ready != nil || sample.LowerBound != maxWorkers {
					t.Fatalf("reported an exact or unbounded count for a deep queue: %+v", sample)
				}
				observed[sample.Kind] = true
			}
			if len(observed) != len(tc.kinds) {
				t.Fatalf("missing queue samples: %v", observed)
			}
			t.Logf("slow_in_flight=%d notifications_completed=%d last_slot_borrowed=true", held, sent)
		})
	}
}

func TestParallelClaimsRespectLockedRowsAndLocalQuotas(t *testing.T) {
	q, _ := newQueue(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := testPool.Exec(ctx, `INSERT INTO jobs (kind, args, max_attempts)
		SELECT kind, '{}', 1 FROM unnest(ARRAY['notify_send','inspection_device','data_retention']) AS t(kind)
		CROSS JOIN generate_series(1, 24)`); err != nil {
		t.Fatal(err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT id FROM jobs WHERE kind = 'notify_send' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	queues := []*Queue{q, New(testPool, q.log)}
	seen := make(map[int64]bool)
	for _, locked := range []bool{true, false} {
		if !locked {
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		}
		type result struct {
			queue *Queue
			batch []row
			err   error
		}
		results := make(chan result, 4)
		for _, queue := range queues {
			for range 2 {
				go func() {
					batch, err := queue.take(ctx, maxWorkers)
					results <- result{queue, batch, err}
				}()
			}
		}
		totals := make(map[*Queue]int)
		kinds := make(map[*Queue]map[string]int)
		for range 4 {
			r := <-results
			if r.err != nil {
				t.Fatal(r.err)
			}
			if kinds[r.queue] == nil {
				kinds[r.queue] = map[string]int{}
			}
			for _, job := range r.batch {
				if seen[job.id] || job.attempt != 1 || locked != (kindPriority(job.kind) == priorityBackground) {
					t.Fatalf("locked=%t unexpected claim %+v", locked, job)
				}
				seen[job.id] = true
				totals[r.queue]++
				kinds[r.queue][job.kind]++
				if locked && kinds[r.queue][job.kind] > maxBackgroundPerKind {
					t.Fatalf("per-kind cap exceeded: %v", kinds[r.queue])
				}
			}
		}
		want := maxWorkers - maxBackgroundWorkers
		if locked {
			want = maxBackgroundWorkers
		}
		for _, queue := range queues {
			if totals[queue] != want {
				t.Fatalf("locked=%t claimed=%v, want %d jobs per dispatcher", locked, kinds[queue], want)
			}
		}
	}
}

func TestQueueReportsDueWaitAndDurableOutcomes(t *testing.T) {
	q, _ := newQueue(t, nil)
	var logs bytes.Buffer
	q.log = slog.New(slog.NewJSONHandler(&logs, nil))
	ctx := t.Context()
	q.handlers["notify_send"] = func(_ context.Context, r row) (time.Time, error) {
		return time.Now().Add(time.Hour), context.DeadlineExceeded
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO jobs (kind, args, max_attempts, run_at, created_at)
		VALUES ('notify_send', '{}', 2, now()-interval '10 seconds', now()-interval '1 day'),
		       ('notify_send', '{}', 1, now()-interval '2 seconds', now()-interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	take := func() row {
		t.Helper()
		rows, err := q.take(ctx, 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("take=%+v err=%v", rows, err)
		}
		return rows[0]
	}
	first := take()
	q.nextReport = time.Time{}
	second := take()
	q.run(ctx, first)
	q.run(ctx, second)
	if rows, err := q.take(ctx, 1); err != nil || len(rows) != 0 || waiting(t) != 1 {
		t.Fatalf("a deferred retry must remain queued and ineligible, got %+v err=%v", rows, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE jobs SET run_at=now() WHERE id=$1`, first.id); err != nil {
		t.Fatal(err)
	}
	last := take()
	if last.id != first.id || last.attempt != 2 {
		t.Fatalf("unexpected retry %+v for first claim %+v", last, first)
	}
	q.run(ctx, last)
	var observed, retries, terminated int
	decoder := json.NewDecoder(&logs)
	for decoder.More() {
		var event struct {
			Kind, Outcome, Reason, Cause string
			Ready                        int
			Oldest                       int64 `json:"oldest_wait_ms"`
			Active                       int   `json:"in_flight"`
			Delay                        int64 `json:"retry_after_ms"`
		}
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.Kind != "notify_send" {
			t.Fatalf("unexpected kind %q", event.Kind)
		}
		switch event.Outcome {
		case "retry":
			if event.Reason == "timeout" && event.Delay > time.Minute.Milliseconds() {
				retries++
			}
		case "terminated":
			if event.Reason == "attempts_exhausted" && event.Cause == "timeout" {
				terminated++
			}
		default:
			if event.Ready == 1 && event.Active == 1 && event.Oldest >= 2000 && event.Oldest < 10000 {
				observed++
			}
		}
	}
	if observed != 1 || retries != 1 || terminated != 2 || waiting(t) != 0 {
		t.Fatalf("wait samples=%d retries=%d terminated=%d remaining=%d", observed, retries, terminated, waiting(t))
	}
}

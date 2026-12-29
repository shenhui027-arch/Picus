package workflows

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/jobs"
)

func TestWorkflowDispatchAtCapacity(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	const backlog = 1000
	// After restart one queued run has been cancelled, one is still parked
	// and one was abandoned while running. Every other run must finish once.
	const runnable = backlog - 3
	entered := make(chan struct{}, maxDriving)
	drained := make(chan struct{})
	var calls atomic.Int32
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools[0].Run = func(ctx context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
			n := calls.Add(1)
			if n <= maxDriving {
				entered <- struct{}{}
				<-ctx.Done()
				return agent.ToolResult{}, ctx.Err()
			}
			if n == maxDriving+runnable {
				close(drained)
			}
			return agent.ToolResult{Content: `{}`}, nil
		}
	})
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := testPool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	checkJobs := func(want ...int64) {
		t.Helper()
		rows, err := testPool.Query(ctx, `SELECT (args->>'run_id')::bigint FROM jobs WHERE kind = 'workflow_advance' ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("advance jobs %v, want %v, err=%v", got, want, err)
		}
	}
	startQueue := func() {
		t.Helper()
		q := e.m.queue
		if err := q.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := q.Stop(stop); err != nil {
				t.Error(err)
			}
		})
	}
	def := validQueryOnly()
	def.MaxConcurrent = maxDriving + 1
	w := e.create(def)
	var running []int64
	for range maxDriving {
		running = append(running, e.runManually(w).ID)
	}
	startQueue()
	for range maxDriving {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("drivers did not fill all slots")
		}
	}
	// Stop taking jobs while keeping the four independent drivers blocked.
	if err := e.m.queue.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	first := e.runManually(w).ID
	exec(`WITH runs AS (
		INSERT INTO workflow_runs (workflow_id, version, trigger_kind, status)
		SELECT $1, $2, 'manual', 'queued' FROM generate_series(1, $3::int) RETURNING id
	) INSERT INTO workflow_run_steps (run_id, step_id, seq, type, status)
		SELECT id, 'q', 0, 'query', 'pending' FROM runs`, w.ID, w.Version, backlog-1)
	audits := count(`SELECT count(*) FROM audit_log`)
	for range 3 {
		e.tick()
		if err := e.m.requeue(ctx); err != nil {
			t.Fatal(err)
		}
		checkJobs()
	}
	if count(`SELECT count(*) FROM workflow_runs WHERE status = 'queued'`) != backlog ||
		count(`SELECT count(*) FROM audit_log`) != audits {
		t.Fatal("full scans changed the backlog or generated audit events")
	}
	// Even under sustained saturation a genuinely orphaned wait must rejoin
	// the backlog, without issuing a job or auditing the repair twice.
	last := first + backlog - 1
	exec(`UPDATE workflow_runs SET status = 'waiting', started_at = now() WHERE id = $1`, last)
	for range 2 {
		if err := e.m.requeue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	checkJobs()
	if e.run(last).Status != RunQueued || count(`SELECT count(*) FROM audit_log`) != audits+1 {
		t.Fatal("orphaned wait was not repaired exactly once at capacity")
	}

	// The cancellation releases one slot without a tick. The oldest job
	// keeps that reservation during retry, then cancellation passes it on.
	if _, err := e.m.cancelRequestedRun(ctx, w.ID, running[0], adminUser.Username); err != nil {
		t.Fatal(err)
	}
	for e.jobCount(first) == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("release did not wake the oldest queued run")
		case <-time.After(10 * time.Millisecond):
		}
	}
	checkJobs(first)
	exec(`UPDATE jobs SET attempt = 1, run_at = now() + interval '1 hour' WHERE kind = 'workflow_advance'`)
	if err := e.m.requeue(ctx); err != nil {
		t.Fatal(err)
	}
	checkJobs(first)
	if _, err := e.m.cancelRequestedRun(ctx, w.ID, first, adminUser.Username); err != nil {
		t.Fatal(err)
	}
	checkJobs(first + 1)
	e.m.Stop(ctx)

	parked, ready, orphan := first+2, first+3, first+4
	exec(`UPDATE workflow_runs SET status = 'waiting', started_at = now() WHERE id IN ($1, $2)`, parked, ready)
	exec(`UPDATE workflow_run_steps SET status = 'running', wait = jsonb_build_object('kind', 'sleep', 'until', now() + interval '1 hour')
		WHERE run_id = $1`, parked)
	exec(`UPDATE workflow_runs SET status = 'running', started_at = now() WHERE id = $1`, orphan)
	e.m = New(testPool, jobs.New(testPool, e.log), e.m.deps, e.log)
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		// Skip an older locked row, but let it win the next free slot.
		if _, err := tx.Exec(ctx, `SELECT id FROM workflow_runs WHERE id = $1 FOR UPDATE`, first+5); err != nil {
			return err
		}
		return e.m.MarkInterrupted(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	checkJobs(first+1, ready, first+6, first+7)
	if e.run(parked).Status != RunWaiting || e.run(orphan).Status != RunInterrupted {
		t.Fatal("restart confused a live wait with an abandoned driver")
	}
	exec(`DELETE FROM jobs WHERE kind = 'workflow_advance' AND (args->>'run_id')::bigint >= $1`, first+6)
	errs := make(chan error, 8)
	for range cap(errs) {
		go func() { errs <- e.m.fillSlots(ctx) }()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	checkJobs(first+1, ready, first+5, first+6)
	if err := e.m.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	checkJobs(first+1, ready, first+5, first+6)
	startQueue()
	select {
	case <-drained:
	case <-ctx.Done():
		t.Fatalf("queue stalled after %d tool calls", calls.Load())
	}
	if err := e.m.queue.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	e.m.wg.Wait()
	checkJobs()
	if n := count(`SELECT count(*) FROM workflow_runs WHERE status = 'succeeded'`); n != runnable {
		t.Fatalf("finished %d of %d ready runs", n, runnable)
	}
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'workflow.start'`); n != maxDriving+runnable {
		t.Fatalf("unexpected start audit count: %d", n)
	}
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'workflow.requeue'`); n != 2 {
		t.Fatalf("expected only the two parked-to-queued transitions, got %d requeue audits", n)
	}
}

package notify

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Give the entire backlog the same timestamp. The healthy prefix includes
// retries and first attempts, all scheduled in the future so no sender runs.
func seedReconcileBacklog(t *testing.T, size, queued int) int64 {
	t.Helper()
	setup(t)
	channel := newChannel(t, kindWebhook, "https://example.com/hook", "")
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DELETE FROM jobs WHERE kind = 'notify_send'
			AND args->'delivery_id' IN (SELECT to_jsonb(id) FROM notify_deliveries WHERE channel_id = $1)`, channel.ID); err != nil {
			t.Error(err)
		}
	})
	_, err := testPool.Exec(t.Context(), `WITH deliveries AS (
		INSERT INTO notify_deliveries (channel_id, event, title, message, status, attempts, created_at)
		SELECT $1, 'test', i::text AS title, '{}', CASE WHEN i % 2 = 0 THEN 'retrying' ELSE 'pending' END,
			(i + 1) % 2, now() - interval '10 minutes'
		FROM generate_series(1, $2::int) AS sample(i) ORDER BY sample.i
		RETURNING id, title, attempts
	) INSERT INTO jobs (kind, args, attempt, max_attempts, run_at)
		SELECT 'notify_send', jsonb_build_object('delivery_id', id), attempts, 6, now() + interval '1 hour'
		FROM deliveries WHERE title::int <= $3`, channel.ID, size, queued)
	if err != nil {
		t.Fatal(err)
	}
	var ordered bool
	err = testPool.QueryRow(t.Context(), `SELECT count(*) = $2 AND bool_and(ordinal = title::int)
		FROM (SELECT title, row_number() OVER (ORDER BY id) AS ordinal
			FROM notify_deliveries WHERE channel_id = $1) AS backlog`, channel.ID, size).Scan(&ordered)
	if err != nil || !ordered {
		t.Fatalf("expected %d deliveries in numeric fixture order: %v", size, err)
	}
	return channel.ID
}

func TestReconcileBacklog(t *testing.T) {
	for _, size := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			queued := size * 9 / 10
			channelID := seedReconcileBacklog(t, size, queued)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var logs bytes.Buffer
			s := &Service{pool: testPool, queue: testService.queue, log: slog.New(slog.NewJSONHandler(&logs, nil))}
			if _, err := testPool.Exec(ctx, `ANALYZE notify_deliveries; ANALYZE jobs`); err != nil {
				t.Fatal(err)
			}
			rows, err := testPool.Query(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+lockDeliveriesSQL,
				time.Time{}, int64(0), time.Now().Add(-reconcileGrace), reconcileBatchSize)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range plan {
				t.Log(line)
			}

			// Sample the Go test process heap, excluding setup and plan inspection.
			// This includes the shared dispatcher and is not PostgreSQL RSS.
			runtime.GC()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			base, peak := mem.HeapAlloc, mem.HeapAlloc
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			start := time.Now()
			var repaired int64
			done := make(chan struct{})
			go func() {
				defer close(done)
				repaired, err = s.reconcile(ctx)
			}()
		sample:
			for {
				select {
				case <-done:
					break sample
				case <-ticker.C:
					runtime.ReadMemStats(&mem)
					peak = max(peak, mem.HeapAlloc)
				}
			}
			elapsed := time.Since(start)
			runtime.ReadMemStats(&mem)
			peak = max(peak, mem.HeapAlloc)
			if err != nil || repaired != int64(size-queued) {
				t.Fatalf("repaired = %d, %v, want %d", repaired, err, size-queued)
			}
			var correct, falseFailures int
			err = testPool.QueryRow(ctx, `SELECT
				count(*) FILTER (WHERE title::int > $2 AND status = 'failed' AND error_info->>'code' = 'notify.delivery_lost'),
				count(*) FILTER (WHERE title::int <= $2 AND (error_info IS NOT NULL OR error <> ''
					OR status <> CASE WHEN title::int % 2 = 0 THEN 'retrying' ELSE 'pending' END
					OR attempts <> (title::int + 1) % 2))
				FROM notify_deliveries WHERE channel_id = $1`, channelID, queued).Scan(&correct, &falseFailures)
			if err != nil || correct != size-queued || falseFailures != 0 {
				t.Fatalf("correct lost = %d, changed queued = %d, err = %v", correct, falseFailures, err)
			}
			t.Logf("size=%d queued=%d lost=%d changed_queued=%d elapsed=%s go_heap_peak_bytes=%d go_heap_peak_delta_bytes=%d %s",
				size, queued, correct, falseFailures, elapsed, peak, peak-base, logs.String())
			checkReconcileLocks(t, ctx, s, channelID, queued)
		})
	}
}

// Block the last row of the second page where possible. All previous pages
// and all subsequent rows must be available while reconciliation is waiting.
func checkReconcileLocks(t *testing.T, ctx context.Context, s *Service, channelID int64, queued int) {
	t.Helper()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	at := min(queued, 2*reconcileBatchSize)
	var pid int32
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM notify_deliveries WHERE id = (
		SELECT id FROM notify_deliveries WHERE channel_id = $1 ORDER BY id OFFSET $2 LIMIT 1
	) FOR UPDATE`, channelID, at-1).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		n, err := s.reconcile(ctx)
		if n != 0 && err == nil {
			err = fmt.Errorf("second sweep changed %d healthy deliveries", n)
		}
		done <- err
	}()
	var waitUS int64
	waitFor(t, 5*time.Second, "PostgreSQL to report the blocked reconciliation", func() bool {
		err := tx.QueryRow(ctx, `SELECT COALESCE(max(extract(epoch FROM clock_timestamp() - waitstart) * 1000000), 0)::bigint
			FROM pg_locks WHERE NOT granted AND $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&waitUS)
		if err != nil {
			t.Fatal(err)
		}
		return waitUS > 0
	})
	var available int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT id FROM notify_deliveries WHERE channel_id = $1 AND status IN ('pending','retrying')
		FOR UPDATE SKIP LOCKED
	) AS free`, channelID).Scan(&available)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	locked := queued - available
	t.Logf("forced_contention_pg_wait_at_observation_us=%d rows_already_locked=%d", waitUS, locked)
	if locked != (at-1)%reconcileBatchSize {
		t.Fatalf("reconciliation held %d rows before the blocker at position %d", locked, at)
	}
}

func TestReconcileResumesAfterHealthyPrefixAndWraps(t *testing.T) {
	const cap = maxReconcileBatches * reconcileBatchSize
	channelID := seedReconcileBacklog(t, cap+1, cap)
	s := &Service{pool: testPool, queue: testService.queue, log: testService.log}
	ctx := t.Context()
	if n, err := s.reconcile(ctx); err != nil || n != 0 {
		t.Fatalf("first sweep segment = %d, %v", n, err)
	}
	// Remove a job behind the cursor. The next run must reach the tail
	// first, then the following sweep must find the newly orphaned head.
	if _, err := testPool.Exec(ctx, `DELETE FROM jobs WHERE kind = 'notify_send' AND args->'delivery_id' =
		(SELECT to_jsonb(min(id)) FROM notify_deliveries WHERE channel_id = $1)`, channelID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{cap + 1, 1} {
		n, err := s.reconcile(ctx)
		if err != nil || n != 1 {
			t.Fatalf("sweep for position %d = %d, %v", want, n, err)
		}
		var lost bool
		err = testPool.QueryRow(ctx, `SELECT status = 'failed' AND error_info->>'code' = 'notify.delivery_lost'
			FROM notify_deliveries WHERE channel_id = $1 AND title = $2`, channelID, fmt.Sprint(want)).Scan(&lost)
		if err != nil || !lost {
			t.Fatalf("position %d not reconciled: %v", want, err)
		}
	}
}

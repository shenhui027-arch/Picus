package notify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

const (
	reconcileInterval = 5 * time.Minute
	// Keep away from deliveries whose job may not be visible yet.
	reconcileGrace      = 2 * time.Minute
	reconcileBatchSize  = 256
	maxReconcileBatches = 40
)

type reconcileArgs struct{}

func (reconcileArgs) Kind() string { return "notify_reconcile" }

type reconcileWorker struct {
	service *Service
}

func (w *reconcileWorker) Work(ctx context.Context, _ *jobs.Job[reconcileArgs]) error {
	n, err := w.service.reconcile(ctx)
	if n > 0 {
		w.service.log.Warn("reconciled orphaned notification deliveries", "count", n)
	}
	return err
}

// Fix the grace cutoff for a sweep. New arrivals cannot keep the cursor from
// wrapping back to an earlier delivery that has since lost its job.
type reconcileCursor struct {
	cutoff time.Time
	at     time.Time
	id     int64
}

type waitingDelivery struct {
	ID      int64
	Claimed bool
	At      time.Time
}

// GREATEST ignores a null claimed_at. Its index bounds the scan even when
// most rows are terminal, freshly queued or still within their claim lease.
const reconcileCandidates = ` FROM notify_deliveries
	WHERE (status IN ('pending', 'retrying') OR
		(claimed_at IS NOT NULL AND status = 'skipped' AND error_info->>'code' = 'notify.delivery_unknown'))
	AND (GREATEST(created_at, claimed_at), id) > ($1, $2)
	AND GREATEST(created_at, claimed_at) < $3
	ORDER BY GREATEST(created_at, claimed_at), id LIMIT $4`

const lockDeliveriesSQL = `SELECT id, claimed_at IS NOT NULL, GREATEST(created_at, claimed_at)` + reconcileCandidates + ` FOR UPDATE`

// Only one periodic job normally runs. A restart can safely recheck the head
// of the sweep, and healthy jobs never require writes to remember progress.
func (s *Service) reconcile(ctx context.Context) (int64, error) {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	start := time.Now()
	cursor := s.reconcileAfter
	if cursor.cutoff.IsZero() {
		cursor.cutoff = start.Add(-reconcileGrace)
	}
	var repaired int64
	var checked, batches int
	var lockTime, oldestWait time.Duration
	for batches < maxReconcileBatches {
		var waiting []waitingDelivery
		var fixed int64
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			// Lock before reading jobs. The next statement sees any retry that
			// committed while this one was waiting, and the rows stay locked.
			lockStart := time.Now()
			rows, err := tx.Query(ctx, lockDeliveriesSQL, cursor.at, cursor.id, cursor.cutoff, reconcileBatchSize)
			if err != nil {
				return fmt.Errorf("lock waiting deliveries: %w", err)
			}
			waiting, err = pgx.CollectRows(rows, pgx.RowToStructByPos[waitingDelivery])
			lockTime += time.Since(lockStart)
			if err != nil || len(waiting) == 0 {
				return err
			}
			fixed, err = s.reconcileLocked(ctx, tx, waiting)
			return err
		})
		if err != nil {
			return repaired, err
		}
		if len(waiting) > 0 {
			batches++
			checked += len(waiting)
			repaired += fixed
			oldestWait = max(oldestWait, start.Sub(waiting[0].At))
		}
		if len(waiting) < reconcileBatchSize {
			s.reconcileAfter = reconcileCursor{}
			break
		}
		last := waiting[len(waiting)-1]
		cursor.at, cursor.id = last.At, last.ID
		s.reconcileAfter = cursor // advance only after commit, including fully queued batches
	}
	if checked > 0 && s.log != nil {
		// Count only one more page, outside the locking transaction. Never
		// scan a whole queue for telemetry or report a lower bound as exact.
		var remaining int
		if !s.reconcileAfter.cutoff.IsZero() {
			err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1`+reconcileCandidates+`) AS next`,
				cursor.at, cursor.id, cursor.cutoff, reconcileBatchSize+1).Scan(&remaining)
			if err != nil {
				return repaired, fmt.Errorf("check remaining deliveries: %w", err)
			}
			if remaining == 0 {
				s.reconcileAfter = reconcileCursor{}
			}
		}
		s.log.Info("notification delivery reconciliation", "batches", batches, "checked", checked,
			"repaired", repaired, "oldest_wait_ms", oldestWait.Milliseconds(), "lock_query_ms", lockTime.Milliseconds(),
			"elapsed_ms", time.Since(start).Milliseconds(), "remaining", min(remaining, reconcileBatchSize),
			"remaining_truncated", remaining > reconcileBatchSize)
	}
	return repaired, nil
}

func (s *Service) reconcileLocked(ctx context.Context, tx pgx.Tx, waiting []waitingDelivery) (int64, error) {
	ids := make([]int64, 0, len(waiting))
	var recovered int64
	for _, d := range waiting {
		if !d.Claimed {
			ids = append(ids, d.ID)
			continue
		}
		// A cancelled in-flight delivery may still have an accepted receipt.
		if err := s.recoverClaim(ctx, tx, d.ID); err != nil {
			return 0, err
		}
		recovered++
	}
	lost, err := s.queue.DeliveriesWithoutJob(ctx, tx, sendArgs{}.Kind(), ids)
	if err != nil {
		return 0, err
	}
	if len(lost) == 0 {
		return recovered, nil
	}
	failure := &DeliveryFailure{Code: "notify.delivery_lost"}
	tag, err := tx.Exec(ctx,
		`UPDATE notify_deliveries SET status = 'failed', error = $2, error_info = $3
		  WHERE id = ANY($1) AND claimed_at IS NULL AND status IN ('pending', 'retrying')`, lost, failure.Error(), failure)
	if err != nil {
		return 0, fmt.Errorf("fail lost deliveries: %w", err)
	}
	return tag.RowsAffected() + recovered, nil
}

// The lease outlives the worker's 60s timeout and the independent 5s write.
// Even after a restart, a stored receipt can finish bookkeeping without I/O.
func (s *Service) recoverClaim(ctx context.Context, tx pgx.Tx, id int64) error {
	var claim sendClaim
	var expired bool
	var blocked, outcome string
	err := tx.QueryRow(ctx, `SELECT d.claimed_at, d.retry_blocked_reason, COALESCE(a.outcome, ''),
		d.claimed_at < clock_timestamp() - interval '70 seconds'
		FROM notify_deliveries d LEFT JOIN notify_delivery_attempts a ON a.delivery_id = d.id AND a.number = d.attempts + 1
		WHERE d.id = $1 AND d.claimed_at IS NOT NULL AND (d.status IN ('pending','retrying')
			OR (d.status = 'skipped' AND d.error_info->>'code' = 'notify.delivery_unknown'))
		FOR UPDATE OF d`, id).Scan(&claim.at, &blocked, &outcome, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ack, cached := s.pageAcks.Load(id)
	if outcome == "sent" || cached && ack.(time.Time).Equal(claim.at) {
		return s.record(ctx, tx, id, claim, nil, true)
	}
	if !expired {
		return nil
	}
	if outcome == "" {
		// A worker still on the previous version may have claimed after migration.
		if _, err := tx.Exec(ctx, `INSERT INTO notify_delivery_attempts (delivery_id, number, started_at)
			SELECT id, attempts + 1, claimed_at FROM notify_deliveries WHERE id = $1`, id); err != nil {
			return err
		}
	}
	unknown := &DeliveryFailure{Code: "notify.delivery_unknown"}
	if blocked != "" {
		unknown.Params = map[string]any{"reason": blocked}
	}
	return s.record(ctx, tx, id, claim, unknown, true)
}

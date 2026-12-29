package retention

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// A soft link can be stale on only one side. Keep the row if another owner
// survives, including user assets created between the two retention transactions.
const detachedDelivery = `
	NOT EXISTS (SELECT 1 FROM incidents WHERE id = d.incident_id)
	AND NOT EXISTS (SELECT 1 FROM incident_alert_cycles WHERE id = d.cycle_id)
	AND NOT EXISTS (SELECT 1 FROM postmortems WHERE incident_id = d.incident_id)
	AND d.page_id IS NULL AND d.workflow_run_id IS NULL`

const terminalDelivery = `d.status IN ('sent', 'failed', 'digested', 'skipped')`

// notify.reconcile leaves the last claim on a skipped delivery when its job
// disappears. Use the same two-minute grace, and keep a live job or mail lease
// even if a retraction has already changed the delivery's status.
const idleDelivery = `
	(d.claimed_at IS NULL OR (d.status <> 'pending' AND d.claimed_at < now() - interval '2 minutes'))
	AND (d.email_reserved_until IS NULL OR d.email_reserved_until <= now())
	AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = 'notify_send' AND j.attempt <= j.max_attempts
		AND j.args->'delivery_id' = to_jsonb(d.id))`

const detachedReport = `
	NOT EXISTS (SELECT 1 FROM incidents WHERE id = r.incident_id)
	AND NOT EXISTS (SELECT 1 FROM postmortems WHERE incident_id = r.incident_id)
	AND NOT EXISTS (SELECT 1 FROM pages WHERE report_id = r.id)`

func (w worker) purgeIncidents(ctx context.Context, cutoff time.Time, removed map[string]int64) error {
	var after int64
	for {
		reportLimit := min(int64(deleteBatchSize), w.rowCap()-removed["investigation_reports"])
		deliveryLimit := min(int64(deleteBatchSize), w.rowCap()-removed["notify_deliveries"])
		if reportLimit <= 0 && deliveryLimit <= 0 {
			return nil
		}
		var id, reports, deliveries int64
		err := pgx.BeginTxFunc(ctx, w.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			var ids, cycles []int64
			err := tx.QueryRow(ctx, `SELECT id, incident_ids, cycle_ids FROM incident_retention_pending
				WHERE id > $1 ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`, after).Scan(&id, &ids, &cycles)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			reports, err = w.purgeReports(ctx, tx, ids, cutoff, reportLimit)
			if err != nil {
				return err
			}
			deliveries, err = purgeIncidentDeliveries(ctx, tx, ids, cycles, deliveryLimit)
			if err != nil {
				return err
			}
			// A short batch may have skipped a lock or an active claim. Leave its
			// receipt for the next pass without blocking other incidents this run.
			_, err = tx.Exec(ctx, `DELETE FROM incident_retention_pending WHERE id = $1
				AND NOT EXISTS (SELECT 1 FROM investigation_reports r WHERE r.incident_id = ANY($2) AND `+detachedReport+`)
				AND NOT EXISTS (SELECT 1 FROM notify_deliveries d
					WHERE (d.incident_id = ANY($2) OR d.cycle_id = ANY($3)) AND `+detachedDelivery+`)`, id, ids, cycles)
			return err
		})
		if err != nil {
			return err
		}
		if id == 0 {
			// Drain durable work before expiring more incidents. There may be
			// nothing left in incidents when recovering a previous run.
			left := w.incidentCap() - removed["incidents"]
			if left <= 0 || reportLimit <= 0 || deliveryLimit <= 0 {
				return nil
			}
			count, logs, err := w.incidents.PurgeExpiredBatch(ctx, cutoff, left)
			if err != nil || count == 0 {
				return err
			}
			removed["incidents"] += count
			removed["fault_group_log"] += logs
			continue
		}
		removed["investigation_reports"] += reports
		removed["notify_deliveries"] += deliveries
		if (reportLimit == 0 || reports < reportLimit) && (deliveryLimit == 0 || deliveries < deliveryLimit) {
			after = id
		}
		if reports+deliveries > 0 {
			if err := w.pause(ctx); err != nil {
				return err
			}
		}
	}
}

func purgeIncidentDeliveries(ctx context.Context, tx pgx.Tx, ids, cycles []int64, limit int64) (int64, error) {
	rows, err := tx.Query(ctx, `SELECT d.id FROM notify_deliveries d
		WHERE (d.incident_id = ANY($1) OR d.cycle_id = ANY($2)) AND `+detachedDelivery+`
		  AND (`+terminalDelivery+` OR d.status = 'pending') AND `+idleDelivery+`
		ORDER BY d.id LIMIT $3 FOR UPDATE SKIP LOCKED`, ids, cycles, limit)
	if err != nil {
		return 0, err
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(locked) == 0 {
		return 0, err
	}
	// A retry may commit failed -> pending and enqueue a job after the SELECT
	// snapshot but before its row lock. Recheck on a fresh READ COMMITTED snapshot
	// while retry and record are excluded by the delivery lock.
	tag, err := tx.Exec(ctx, `DELETE FROM notify_deliveries d WHERE d.id = ANY($1)
		AND `+detachedDelivery+` AND `+idleDelivery, locked)
	return tag.RowsAffected(), err
}

// Old installations can have reports without a receipt. Only consider those
// after their own activity has aged out, under the incident retention policy.
func (w worker) purgeOrphanReports(ctx context.Context, cutoff time.Time, capRows int64) (int64, error) {
	var count int64
	for count < capRows {
		limit := min(int64(deleteBatchSize), capRows-count)
		var n int64
		err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
			var err error
			n, err = w.purgeReports(ctx, tx, nil, cutoff, limit)
			return err
		})
		if err != nil {
			return count, err
		}
		count += n
		if n < limit || count >= capRows {
			break
		}
		if err := w.pause(ctx); err != nil {
			return count, err
		}
	}
	return count, nil
}

func (w worker) purgeReports(ctx context.Context, tx pgx.Tx, ids []int64, cutoff time.Time, limit int64) (int64, error) {
	filter, arg := `r.incident_id = ANY($1)`, any(ids)
	if ids == nil {
		filter, arg = `r.created_at < $1 AND GREATEST(r.started_at, r.finished_at, r.reviewed_at, r.created_at) < $1
			AND NOT EXISTS (SELECT 1 FROM incident_retention_pending b WHERE r.incident_id = ANY(b.incident_ids))`, cutoff
	}
	rows, err := tx.Query(ctx, `SELECT r.id FROM investigation_reports r WHERE `+filter+` AND `+detachedReport+`
		AND r.status NOT IN ('queued', 'investigating')
		AND NOT EXISTS (SELECT 1 FROM agent_runs a WHERE a.id = ANY(array_append(r.earlier_runs, r.run_id)) AND a.status = 'running')
		ORDER BY r.id LIMIT $2 FOR UPDATE SKIP LOCKED`, arg, limit)
	if err != nil {
		return 0, err
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(locked) == 0 {
		return 0, err
	}
	// Page creation takes a key-share lock on the report. A fresh snapshot
	// after locking sees any page that committed just before the lock.
	rows, err = tx.Query(ctx, `DELETE FROM investigation_reports r WHERE r.id = ANY($1) AND `+detachedReport+`
		RETURNING array_remove(array_append(earlier_runs, run_id), NULL)`, locked)
	if err != nil {
		return 0, err
	}
	var runs, reportRuns []int64
	tag, err := pgx.ForEachRow(rows, []any{&reportRuns}, func() error {
		runs = append(runs, reportRuns...)
		return nil
	})
	if err != nil || len(runs) == 0 {
		return tag.RowsAffected(), err
	}
	// page_versions also references runs directly. Lock before rechecking
	// those references, and never delete another report's current or prior run.
	if _, err := tx.Exec(ctx, `SELECT id FROM agent_runs WHERE id = ANY($1) ORDER BY id FOR UPDATE`, runs); err != nil {
		return 0, err
	}
	rows, err = tx.Query(ctx, `SELECT id FROM agent_runs WHERE id = ANY($1) AND kind = 'investigation' AND status <> 'running'
		EXCEPT SELECT run_id FROM page_versions WHERE run_id = ANY($1)
		EXCEPT SELECT run_id FROM investigation_reports WHERE run_id = ANY($1)
		EXCEPT SELECT unnest(earlier_runs) FROM investigation_reports
			WHERE cardinality(earlier_runs) > 0 AND earlier_runs && $1`, runs)
	if err != nil {
		return 0, err
	}
	unused, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), w.agent.DeleteRuns(ctx, tx, unused)
}

package changerun

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Retention (design §2 保留期, §8 decision 5):
//
//   - change runs, their steps and receipts, the change_run_successes rows and the audit_log rows
//     whose target is "change_run:<id>" or the "action_request:<id>" of its requests: kept
//     Options.AuditRetentionDays (>= 365, application.yaml changes.audit_retention_days) after the
//     run finished. An unfinished run (no finished_at) is never purged.
//   - the action_requests of a purged run are deleted with it (source change_run, origin_id).
//   - restore points live on the hosts only; the platform sends Options.BackupRetentionDays with
//     every step that makes one (ChangeRunParams.BackupRetentionDays) and the Edge deletes them at
//     the expiry written in their own receipt. The run page shows BackupReceipt.ExpiresAt; past it
//     a rollback of that step is manual.
//   - change_run_eligibility rows are kept (they hold no evidence, only the count).

// Purge deletes what is past the audit retention, in batches of 500 runs.
func (m *Module) Purge(ctx context.Context, now time.Time) error {
	const batchSize = 500
	cutoff := now.AddDate(0, 0, -max(365, m.opts.AuditRetentionDays))
	for {
		var count int
		err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM change_runs WHERE finished_at < $1
				ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`, cutoff, batchSize)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			count = len(ids)
			if err != nil || count == 0 {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE target IN (
				SELECT 'change_run:' || id FROM unnest($1::bigint[]) AS runs(id)
				UNION ALL SELECT 'action_request:' || id FROM action_requests WHERE source='change_run' AND origin_id=ANY($1))`, ids); err != nil {
				return err
			}
			// Steps and the run reference their approvals, so delete those referencing rows first.
			if _, err := tx.Exec(ctx, `DELETE FROM change_runs WHERE id=ANY($1)`, ids); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM action_requests WHERE source='change_run' AND origin_id=ANY($1)`, ids)
			return err
		})
		if err != nil || count < batchSize {
			return err
		}
	}
}

// BackupExpiry is when a restore point made at createdAt expires under the options.
func (m *Module) BackupExpiry(createdAt time.Time) time.Time {
	return createdAt.AddDate(0, 0, m.opts.BackupRetentionDays)
}

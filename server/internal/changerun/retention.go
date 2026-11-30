package changerun

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Retention (design §2 保留期, §8 decision 5):
//
//   - change runs, their steps, receipts and successes are kept Options.AuditRetentionDays after
//     the run finished. An unfinished run (no finished_at) is never purged.
//   - if audit retention is enabled, the retention job also purges the runs' audit rows here, or
//     earlier when they pass the general age limit in audit_log.
//   - the action_requests of a purged run are deleted with it (source change_run, origin_id).
//   - restore points live on the hosts only; the platform sends Options.BackupRetentionDays with
//     every step that makes one (ChangeRunParams.BackupRetentionDays) and the Edge deletes them at
//     the expiry written in their own receipt. The run page shows BackupReceipt.ExpiresAt; past it
//     a rollback of that step is manual.
//   - change_run_eligibility rows are kept (they hold no evidence, only the count).

// Purge deletes expired change runs in batches and returns the number of audit rows deleted.
func (m *Module) Purge(ctx context.Context, now time.Time, purgeAudit bool) (int64, error) {
	const batchSize = 500
	cutoff := now.AddDate(0, 0, -max(365, m.opts.AuditRetentionDays))
	var auditDeleted int64
	for {
		var count int
		var batchAuditDeleted int64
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
			if purgeAudit {
				tag, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE target IN (
					SELECT 'change_run:' || id FROM unnest($1::bigint[]) AS runs(id)
					UNION ALL SELECT 'action_request:' || id FROM action_requests WHERE source='change_run' AND origin_id=ANY($1))`, ids)
				if err != nil {
					return err
				}
				batchAuditDeleted = tag.RowsAffected()
			}
			// Steps and the run reference their approvals, so delete those referencing rows first.
			if _, err := tx.Exec(ctx, `DELETE FROM change_runs WHERE id=ANY($1)`, ids); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM action_requests WHERE source='change_run' AND origin_id=ANY($1)`, ids)
			return err
		})
		if err != nil {
			return auditDeleted, err
		}
		auditDeleted += batchAuditDeleted
		if count < batchSize {
			return auditDeleted, nil
		}
	}
}

// BackupExpiry is when a restore point made at createdAt expires under the options.
func (m *Module) BackupExpiry(createdAt time.Time) time.Time {
	return createdAt.AddDate(0, 0, m.opts.BackupRetentionDays)
}

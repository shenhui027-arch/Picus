package changerun

import (
	"context"
	"errors"
	"time"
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
	// TODO(codex): cutoff := now.AddDate(0, 0, -m.opts.AuditRetentionDays); per batch one
	// transaction: SELECT id FROM change_runs WHERE finished_at < cutoff ORDER BY id LIMIT 500 FOR
	// UPDATE SKIP LOCKED; delete audit_log rows of those targets; delete action_requests (source
	// change_run, origin_id in ids); delete change_runs (steps and successes cascade).
	return errors.New("TODO(codex): Purge")
}

// BackupExpiry is when a restore point made at createdAt expires under the options.
func (m *Module) BackupExpiry(createdAt time.Time) time.Time {
	return createdAt.AddDate(0, 0, m.opts.BackupRetentionDays)
}

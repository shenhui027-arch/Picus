package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/alertpush"
	"picus/internal/alertrules"
	"picus/internal/auth"
	"picus/internal/changerun"
	"picus/internal/config"
	"picus/internal/imbot"
	"picus/internal/investigate"
	"picus/internal/managed"
	"picus/internal/notify"
	"picus/internal/store"
	"picus/internal/terminal"
	"picus/internal/workflows"
)

// Use the restored schema as-is. A rollback may be about to start an older
// binary, so neither migrate nor start a service in the offline commands.
func offlineRestore(path, prepareDB, confirmID string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	release, err := store.HoldSite(ctx, cfg.Database.URL(), siteLost)
	if err != nil {
		return err
	}
	defer release()
	pool, err := pgxpool.New(ctx, cfg.Database.URL())
	if err != nil {
		return err
	}
	defer pool.Close()
	if prepareDB != "" {
		id, err := prepareRestoredDB(ctx, pool, prepareDB)
		if err != nil {
			return err
		}
		fmt.Printf("已冻结数据库 %q 的启动，恢复编号 %s。核对备份时间、未结审批和外部回执后再放行。\n", prepareDB, id)
		return nil
	}
	return reconcileRestoredDB(ctx, pool, cfg.Server.Timezone, confirmID)
}

// An offline operator explicitly establishes the recovery boundary after an
// external restore. A normal restart has no marker. install.sh writes {} inside
// its already-confirmed, exclusive scratch database swap.
func prepareRestoredDB(ctx context.Context, pool *pgxpool.Pool, expectedDB string) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT current_database()::text = $1 AND EXISTS (
			SELECT 1 FROM public.schema_lineage WHERE lineage = $2)`, expectedDB, store.Lineage).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return errors.New("恢复目标与当前库名或 Picus 数据库基线不符")
		}
		marker, err := readRestoreMarker(ctx, tx)
		if err != nil {
			return err
		}
		if marker != nil {
			if marker.id == "" {
				return errors.New("数据库已有安装程序写入的恢复标记，请先完成该次恢复")
			}
			id = marker.id // An interrupted operator can retrieve the same ID.
			return nil
		}
		if err := tx.QueryRow(ctx, `INSERT INTO public.jobs (kind, args, max_attempts, run_at)
			SELECT 'database_restore_pending', jsonb_build_object('restore_id', gen_random_uuid(),
				'database', datname, 'oid', oid), 1, 'infinity' FROM pg_catalog.pg_database WHERE datname = current_database()
			RETURNING args->>'restore_id'`).Scan(&id); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, "system", "database.restore_prepared", "database",
			map[string]any{"database": expectedDB, "restore_id": id})
	})
	return id, err
}

type restoreBatch struct {
	id string // empty only for an installer-confirmed swap
}

func readRestoreMarker(ctx context.Context, tx pgx.Tx) (*restoreBatch, error) {
	rows, err := tx.Query(ctx, `SELECT COALESCE(args->>'restore_id',''), args = '{}'::jsonb,
		COALESCE(args->>'database' = current_database()::text AND args->>'oid' =
			(SELECT oid::text FROM pg_catalog.pg_database WHERE datname = current_database()), false)
		FROM public.jobs WHERE `+store.RestoreMarker+` FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch *restoreBatch
	for rows.Next() {
		var id string
		var internal, matches bool
		if err := rows.Scan(&id, &internal, &matches); err != nil {
			return nil, err
		}
		if batch != nil || !internal && (id == "" || !matches) {
			return nil, errors.New("恢复标记重复或与当前数据库身份不符，已阻止启动")
		}
		batch = &restoreBatch{id: id}
	}
	return batch, rows.Err()
}

func reconcileRestoredDB(ctx context.Context, pool *pgxpool.Pool, timezone, confirmID string) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		batch, err := readRestoreMarker(ctx, tx)
		if err != nil {
			return err
		}
		if confirmID != "" && (batch == nil || confirmID != batch.id) {
			return errors.New("恢复编号与当前待确认批次不符")
		}
		if batch == nil {
			return nil
		}
		if batch.id != confirmID {
			return store.ErrRestoreHeld
		}
		// Compensating an interrupted import during the next startup can enqueue a
		// fresh, self-approved Edge delivery via the import trigger. Removing the
		// snapshot's jobs alone would not stop it, especially on an older binary.
		var unsafeImport bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM public.alertmanager_residual WHERE status = 'applying'
		) AND EXISTS (
			SELECT 1 FROM public.managed_targets WHERE kind = 'alertmanager' AND enabled AND auto_approve
		)`).Scan(&unsafeImport); err != nil {
			return err
		}
		if unsafeImport {
			return errors.New("快照中有未完成的 Alertmanager 导入或撤回，且存在自动审批的下发目标。请选用操作完成后的备份，或先在隔离副本核对并暂停相关目标的自动审批")
		}
		// Consume the marker, quarantine the queues and write the audit in one
		// transaction. Failure anywhere leaves the original gate in place.
		if _, err := tx.Exec(ctx, "DELETE FROM public.jobs WHERE "+store.RestoreMarker); err != nil {
			return err
		}
		windows, err := terminal.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		runs, err := workflows.QuarantineRestored(ctx, tx, timezone)
		if err != nil {
			return err
		}
		actionCount, err := actions.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		runCount, err := changerun.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		deliveryCount, err := managed.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		proposalCount, err := alertrules.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		investigations, err := investigate.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		notifications, err := notify.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		localAlerts, err := alertpush.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		cards, err := imbot.QuarantineRestored(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := store.RecordRestoreBoundary(ctx, tx); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, "system", "database.restore_reconciled", "database",
			map[string]any{"action_requests": actionCount, "change_runs": runCount, "managed_deliveries": deliveryCount,
				"config_proposals": proposalCount, "workflow_runs": runs, "terminal_windows": windows,
				"notifications": notifications, "restore_id": batch.id, "investigation_reports": investigations,
				"local_alerts": localAlerts, "im_cards": cards})
	})
	if err != nil {
		return fmt.Errorf("处理数据库恢复标记: %w", err)
	}
	return nil
}

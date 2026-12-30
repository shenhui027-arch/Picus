package inspections

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/devices"
)

// DeviceProgress counts devices, not checks. A failed health check is still
// coverage. Completed is the sum of Covered, Skipped and Failed.
type DeviceProgress struct {
	Requested int `json:"requested"`
	Completed int `json:"completed"`
	Covered   int `json:"covered"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
}

func planDevices(ctx context.Context, tx pgx.Tx, runID int64, requested []int64, targets []devices.InspectionTarget) error {
	ids := make([]int64, len(targets))
	for i, target := range targets {
		ids[i] = target.ID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO inspection_run_devices (run_id, device_id)
		SELECT $1, unnest($2::bigint[])`, runID, ids); err != nil {
		return fmt.Errorf("store inspection targets: %w", err)
	}
	// Missing selections are terminal from the outset and never get a job.
	var skipped int64
	if len(requested) > len(targets) {
		tag, err := tx.Exec(ctx, `INSERT INTO inspection_run_devices (run_id, device_id, state)
			SELECT $1, unnest($2::bigint[]), 'skipped' ON CONFLICT DO NOTHING`, runID, requested)
		if err != nil {
			return fmt.Errorf("record missing inspection targets: %w", err)
		}
		skipped = tag.RowsAffected()
	}
	if _, err := tx.Exec(ctx, `UPDATE inspection_runs
		SET device_total = $2, device_completed = $3, device_skipped = $3 WHERE id = $1`,
		runID, int64(len(targets))+skipped, skipped); err != nil {
		return fmt.Errorf("initialize inspection progress: %w", err)
	}
	return nil
}

func deviceState(outs []outcome) string {
	for _, o := range outs {
		if o.Status != StatusNoData {
			return "covered"
		}
	}
	if len(outs) > 0 && outs[0].ErrorCode == codeDeviceOffline {
		return "skipped"
	}
	return "failed"
}

// recordDevice commits a pending target's results and advances its run exactly
// once. Lock the parent first, as the stale-run sweep does. A racing delivery or
// retry of an already committed job cannot replace results or advance progress.
func (m *Module) recordDevice(ctx context.Context, args deviceArgs, state string, outs []outcome) error {
	batch := &pgx.Batch{}
	for _, o := range outs {
		readings, err := json.Marshal(o.Readings)
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO inspection_results (run_id, device_id, device_name, check_id, status, readings, error_code, error_text)
		             VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			args.RunID, args.DeviceID, args.DeviceName, o.CheckID, o.Status, readings, o.ErrorCode, o.ErrorText)
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `WITH active AS (
			SELECT id FROM inspection_runs WHERE id = $1 AND status = 'running' FOR NO KEY UPDATE
		)
		UPDATE inspection_run_devices d SET state = $3 FROM active
		 WHERE d.run_id = active.id AND d.device_id = $2 AND d.state = 'pending'`,
			args.RunID, args.DeviceID, state)
		if err != nil {
			return fmt.Errorf("complete inspection target: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		if len(outs) > 0 {
			if err := tx.SendBatch(ctx, batch).Close(); err != nil {
				return fmt.Errorf("save device results: %w", err)
			}
		}
		var complete bool
		if err := tx.QueryRow(ctx, `UPDATE inspection_runs SET
			device_completed = device_completed + 1, progress_at = clock_timestamp(),
			device_covered = device_covered + ($2::text = 'covered')::int,
			device_skipped = device_skipped + ($2::text = 'skipped')::int,
			device_failed = device_failed + ($2::text IN ('failed', 'aborted'))::int
			WHERE id = $1 RETURNING device_completed = device_total`, args.RunID, state).Scan(&complete); err != nil {
			return fmt.Errorf("advance inspection progress: %w", err)
		}
		if complete {
			return m.finish(ctx, tx, args.RunID, false)
		}
		return nil
	})
}

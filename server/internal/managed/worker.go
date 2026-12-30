package managed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

// Keep this payload in sync with managed_queue_config_change.
type reconcileArgs struct {
	TargetID        int64  `json:"target_id"`
	Version         int64  `json:"version"`
	Actor           string `json:"actor"`
	ActorID         int64  `json:"actor_id,omitempty"`
	DelegationEpoch int64  `json:"delegation_epoch,omitempty"`
}

func (reconcileArgs) Kind() string { return "managed_reconcile" }

type reconcileWorker struct{ m *Module }

func (w reconcileWorker) Work(ctx context.Context, job *jobs.Job[reconcileArgs]) error {
	a := job.Args
	// Retire expired approvals before reading the source, which can fail or exhaust its retries.
	if err := w.supersedeStalePending(ctx, a); err != nil {
		return err
	}
	_, err := w.m.proposeVersion(ctx, a.TargetID, auth.User{Username: a.Actor, ID: a.ActorID, DelegationEpoch: a.DelegationEpoch}, false, &a.Version)
	var refusal *Error
	if errors.As(err, &refusal) && refusal.Code != "managed.import_pending" && refusal.Code != "managed.unavailable" {
		w.m.log.Warn("managed source is not ready", "target_id", a.TargetID, "code", refusal.Code)
		return nil
	}
	return err
}

func (w reconcileWorker) supersedeStalePending(ctx context.Context, a reconcileArgs) error {
	return pgx.BeginFunc(ctx, w.m.pool, func(tx pgx.Tx) error {
		var kind string
		var deviceID int64
		err := tx.QueryRow(ctx, `SELECT kind, device_id FROM managed_targets
			WHERE id = $1 AND desired_version = $2 FOR UPDATE`, a.TargetID, a.Version).Scan(&kind, &deviceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE managed_deliveries SET status = 'superseded', sealed = NULL, finished_at = now()
			WHERE target_id = $1 AND desired_version < $2 AND status = 'pending' RETURNING id`, a.TargetID, a.Version)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		return auditSupersededIn(ctx, tx, a.Actor, kind, deviceID, a.TargetID, ids...)
	})
}

type executeArgs struct {
	DeliveryID int64 `json:"delivery_id"`
}

func (executeArgs) Kind() string { return "managed_execute" }

const reasonInterrupted = "interrupted"

// QuarantineRestored marks deliveries that may have executed after the snapshot and removes their jobs.
// During rollback the new binary runs this against the old schema. Keep it compatible with v0.1.1 and later.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	var supported bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_constraint c
		WHERE c.conrelid = to_regclass('public.managed_deliveries')
		  AND c.conname = 'managed_deliveries_status_check' AND c.contype = 'c'
		  AND strpos(pg_get_constraintdef(c.oid), quote_literal($1::text)) > 0
		  AND (SELECT count(*) FROM pg_attribute a
		       WHERE a.attrelid = c.conrelid AND NOT a.attisdropped
		         AND a.attname IN ('id', 'status', 'result_code', 'sealed', 'finished_at')) = 5
	)`, StatusUnknown).Scan(&supported)
	if err != nil {
		return 0, err
	}
	status, reason := StatusUnknown, reasonInterrupted
	if !supported {
		// Pre-reconciliation schemas encode an uncertain result this way.
		// The managed_reconciliation migration later maps it back to unknown.
		status, reason = StatusFailed, "no_answer"
	}
	tag, err := tx.Exec(ctx, `UPDATE managed_deliveries SET status = $1,
		result_code = $2, sealed = NULL, finished_at = now()
		WHERE status IN ('approved', 'running')`, status, reason)
	if err != nil {
		return 0, err
	}
	// Old reconciliation jobs can generate newly self-approved deliveries even
	// if the snapshot did not yet contain a delivery for the desired version.
	_, err = tx.Exec(ctx, `DELETE FROM jobs WHERE kind IN ($1, $2)`,
		(executeArgs{}).Kind(), (reconcileArgs{}).Kind())
	return tag.RowsAffected(), err
}

const (
	executeJobTimeout = 75 * time.Second
	targetBusyRetry   = 3 * time.Second
	recordTimeout     = 10 * time.Second
)

var errTargetBusy = errors.New("another delivery is running on the target")

var executeOpts = &jobs.InsertOpts{MaxAttempts: 25}

type executeWorker struct{ m *Module }

func (executeWorker) Timeout() time.Duration { return executeJobTimeout }

func (executeWorker) NextRetryForError(_ *jobs.Job[executeArgs], err error) time.Time {
	if errors.Is(err, errTargetBusy) {
		return time.Now().Add(targetBusyRetry)
	}
	return time.Time{}
}

func (w executeWorker) Work(ctx context.Context, job *jobs.Job[executeArgs]) error {
	err := w.m.execute(ctx, job.Args.DeliveryID)
	if errors.Is(err, errTargetBusy) && job.Attempt >= job.MaxAttempts {
		// Another delivery is still running on this target; keep the retry scheduled rather than dropping it.
		opts := *executeOpts
		opts.ScheduledAt = time.Now().Add(targetBusyRetry)
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
		defer cancel()
		return w.m.queue.Insert(retryCtx, job.Args, &opts)
	}
	return err
}

func (m *Module) execute(ctx context.Context, id int64) error {
	var delivery Delivery
	err := m.pool.QueryRow(ctx, `SELECT target_id FROM managed_deliveries WHERE id = $1`, id).Scan(&delivery.TargetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	lock, _ := m.runMu.LoadOrStore(delivery.TargetID, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	if !mu.TryLock() {
		return errTargetBusy
	}
	defer mu.Unlock()

	auditTarget := fmt.Sprintf("managed_delivery:%d", id)
	var content []byte
	var claimed, interrupted, missingContent bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var enabled bool
		var version int64
		err := tx.QueryRow(ctx, `SELECT enabled, desired_version FROM managed_targets WHERE id = $1 FOR SHARE`, delivery.TargetID).Scan(&enabled, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT d.status, d.sha256, t.kind, t.device_id, d.desired_version
			FROM managed_deliveries d JOIN managed_targets t ON t.id = d.target_id
			WHERE d.id = $1 FOR UPDATE OF d`, id).Scan(&delivery.Status, &delivery.SHA256, &delivery.Kind, &delivery.DeviceID, &delivery.DesiredVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if delivery.Status != StatusApproved && delivery.Status != StatusRunning {
			return nil
		}
		if delivery.Status == StatusRunning {
			// A previous attempt may have reached the Edge before losing its outcome.
			claimed, interrupted = true, true
			return nil
		}
		if !enabled {
			if _, err := tx.Exec(ctx, `UPDATE managed_deliveries
				SET status = 'cancelled', result_code = 'target_disabled', sealed = NULL, finished_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
			detail := map[string]any{"kind": delivery.Kind, "device_id": delivery.DeviceID, "target_id": delivery.TargetID, "reason": "target_disabled"}
			return auth.AuditDetailIn(ctx, tx, "system", "managed.delivery.cancel", auditTarget, detail)
		}
		var newer bool
		if err := tx.QueryRow(ctx, `SELECT $3::boolean OR EXISTS (SELECT 1 FROM managed_deliveries
			WHERE target_id = $1 AND id > $2 AND status IN ('applied','running','unknown'))`, delivery.TargetID, id, delivery.DesiredVersion != version).Scan(&newer); err != nil {
			return err
		}
		if newer {
			if _, err := tx.Exec(ctx, `UPDATE managed_deliveries SET status = 'superseded', sealed = NULL, finished_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
			return auditSupersededIn(ctx, tx, "system", delivery.Kind, delivery.DeviceID, delivery.TargetID, id)
		}
		var sealed []byte
		if err := tx.QueryRow(ctx, `UPDATE managed_deliveries SET status = 'running' WHERE id = $1 RETURNING sealed`, id).Scan(&sealed); err != nil {
			return err
		}
		missingContent = sealed == nil
		if !missingContent {
			content, err = m.box.Open(deliveryPurpose, sealed)
			if err != nil {
				return err
			}
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return err
	}

	result := edgeproto.ManagedWriteResult{Code: "content_missing", Message: "下发内容已缺失"}
	status := StatusFailed
	if interrupted {
		status, result = StatusUnknown, edgeproto.ManagedWriteResult{Code: reasonInterrupted}
	} else if !missingContent {
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		raw, callErr := m.devs.Call(callCtx, delivery.DeviceID, edgeproto.MethodManagedWrite,
			edgeproto.ManagedWriteParams{Target: delivery.Kind, Content: string(content), SHA256: delivery.SHA256})
		cancel()
		status, result = classify(raw, callErr)
	}
	// PostgreSQL text excludes NUL bytes and a byte limit can cut a UTF-8 character.
	message := strings.ReplaceAll(strings.ToValidUTF8(result.Message, "�"), "\x00", "")
	if len(message) > 2000 {
		message = message[:2000]
		for !utf8.ValidString(message) {
			message = message[:len(message)-1]
		}
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return pgx.BeginFunc(writeCtx, m.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(writeCtx, `UPDATE managed_deliveries
			SET status = $2, result_code = $3, result_message = $4, previous_sha256 = $5, sealed = NULL, finished_at = now()
			WHERE id = $1 AND status = 'running'`, id, status, result.Code, message, result.PreviousSHA256)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return auth.AuditDetailIn(writeCtx, tx, "system", "managed.delivery.apply", auditTarget, map[string]any{
			"kind": delivery.Kind, "device_id": delivery.DeviceID, "ok": result.OK, "status": status, "code": result.Code,
			"sha256": delivery.SHA256, "previous_sha256": result.PreviousSHA256,
		})
	})
}

func classify(raw json.RawMessage, callErr error) (string, edgeproto.ManagedWriteResult) {
	var edgeErr *devices.EdgeError
	switch {
	case errors.Is(callErr, devices.ErrNotConnected):
		return StatusFailed, edgeproto.ManagedWriteResult{Code: "device_offline"}
	case errors.Is(callErr, devices.ErrEdgeOutdated):
		return StatusFailed, edgeproto.ManagedWriteResult{Code: "edge_outdated"}
	case errors.Is(callErr, devices.ErrServerOutdated):
		return StatusFailed, edgeproto.ManagedWriteResult{Code: "server_outdated"}
	case errors.Is(callErr, devices.ErrRequestNotSent):
		return StatusFailed, edgeproto.ManagedWriteResult{Code: "request_not_sent"}
	case errors.As(callErr, &edgeErr):
		return StatusFailed, edgeproto.ManagedWriteResult{Code: "edge_refused", Message: edgeErr.Message}
	case callErr != nil:
		return StatusUnknown, edgeproto.ManagedWriteResult{Code: "no_answer"}
	}
	var result *edgeproto.ManagedWriteResult
	if err := json.Unmarshal(raw, &result); err != nil || result == nil || (!result.OK && result.Code == "") {
		return StatusUnknown, edgeproto.ManagedWriteResult{Code: "no_answer"}
	}
	if result.OK {
		return StatusApplied, *result
	}
	return StatusFailed, *result
}

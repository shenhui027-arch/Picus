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

type executeArgs struct {
	DeliveryID int64 `json:"delivery_id"`
}

func (executeArgs) Kind() string { return "managed_execute" }

var executeOpts = &jobs.InsertOpts{MaxAttempts: 3}

type executeWorker struct{ m *Module }

func (w executeWorker) Work(ctx context.Context, job *jobs.Job[executeArgs]) error {
	return w.m.execute(ctx, job.Args.DeliveryID)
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
	mu.Lock()
	defer mu.Unlock()

	auditTarget := fmt.Sprintf("managed_delivery:%d", id)
	var content []byte
	var claimed, missingContent bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var enabled bool
		err := tx.QueryRow(ctx, `SELECT enabled FROM managed_targets WHERE id = $1 FOR SHARE`, delivery.TargetID).Scan(&enabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT d.status, d.sha256, t.kind, t.device_id
			FROM managed_deliveries d JOIN managed_targets t ON t.id = d.target_id
			WHERE d.id = $1 FOR UPDATE OF d`, id).Scan(&delivery.Status, &delivery.SHA256, &delivery.Kind, &delivery.DeviceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if delivery.Status != StatusApproved && delivery.Status != StatusRunning {
			return nil
		}
		// An execution already in flight has passed this claim. A running delivery
		// seen here is a retry and must respect the current target state.
		if !enabled {
			if _, err := tx.Exec(ctx, `UPDATE managed_deliveries
				SET status = 'cancelled', result_code = 'target_disabled', sealed = NULL, finished_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
			detail := map[string]any{"kind": delivery.Kind, "device_id": delivery.DeviceID, "target_id": delivery.TargetID, "reason": "target_disabled"}
			if delivery.Status == StatusRunning {
				detail["retry"] = true
			}
			return auth.AuditDetailIn(ctx, tx, "system", "managed.delivery.cancel", auditTarget, detail)
		}
		var newer bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM managed_deliveries
			WHERE target_id = $1 AND id > $2 AND status IN ('applied','running'))`, delivery.TargetID, id).Scan(&newer); err != nil {
			return err
		}
		if newer {
			if _, err := tx.Exec(ctx, `UPDATE managed_deliveries SET status = 'superseded', sealed = NULL, finished_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
			return auth.AuditDetailIn(ctx, tx, "system", "managed.delivery.supersede", auditTarget,
				map[string]any{"kind": delivery.Kind, "device_id": delivery.DeviceID, "target_id": delivery.TargetID})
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
	if !missingContent {
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		raw, callErr := m.devs.Call(callCtx, delivery.DeviceID, edgeproto.MethodManagedWrite,
			edgeproto.ManagedWriteParams{Target: delivery.Kind, Content: string(content), SHA256: delivery.SHA256})
		cancel()
		result = classify(raw, callErr)
	}
	status := StatusFailed
	if result.OK {
		status = StatusApplied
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
			"kind": delivery.Kind, "device_id": delivery.DeviceID, "ok": result.OK, "code": result.Code,
			"sha256": delivery.SHA256, "previous_sha256": result.PreviousSHA256,
		})
	})
}

func classify(raw json.RawMessage, callErr error) edgeproto.ManagedWriteResult {
	var edgeErr *devices.EdgeError
	switch {
	case errors.Is(callErr, devices.ErrNotConnected), errors.Is(callErr, devices.ErrDisconnected):
		return edgeproto.ManagedWriteResult{Code: "device_offline"}
	case errors.Is(callErr, devices.ErrEdgeOutdated):
		return edgeproto.ManagedWriteResult{Code: "edge_outdated"}
	case errors.Is(callErr, devices.ErrServerOutdated):
		return edgeproto.ManagedWriteResult{Code: "server_outdated"}
	case errors.Is(callErr, devices.ErrRequestNotSent):
		return edgeproto.ManagedWriteResult{Code: "request_not_sent"}
	case errors.Is(callErr, context.DeadlineExceeded):
		return edgeproto.ManagedWriteResult{Code: "timeout"}
	case errors.As(callErr, &edgeErr):
		return edgeproto.ManagedWriteResult{Code: "edge_refused", Message: edgeErr.Message}
	case callErr != nil:
		return edgeproto.ManagedWriteResult{Code: "no_answer"}
	}
	var result *edgeproto.ManagedWriteResult
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		return edgeproto.ManagedWriteResult{Code: "no_answer"}
	}
	return *result
}

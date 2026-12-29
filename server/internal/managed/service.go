package managed

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/secrets"
)

// Devices is what this module needs of the devices module.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

type Module struct {
	pool         *pgxpool.Pool
	queue        *jobs.Queue
	box          *secrets.Box
	devs         Devices
	selfApproval func() bool
	sources      map[string]Source
	log          *slog.Logger
	runMu        sync.Map // per target id *sync.Mutex
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, box *secrets.Box, devs Devices, selfApproval func() bool, sources map[string]Source, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, box: box, devs: devs, selfApproval: selfApproval, sources: sources, log: log}
	jobs.AddWorker[executeArgs](queue, executeWorker{m})
	jobs.AddWorker[reconcileArgs](queue, reconcileWorker{m})
	return m
}

var kinds = map[string]string{
	KindAlertmanager:    edgeproto.CapManagedAlertmanager,
	KindPrometheusRules: edgeproto.CapManagedPrometheusRules,
}

const kindUnavailable = "这个版本还不能经 Edge 下发这类文件"
const autoApproveForbidden = "不允许自审时不能开启自动批准：自动批准等于提出人自己批准自己的下发"

func (m *Module) deviceCap(d devices.Device, kind string) (capability DeviceCap, path string, supported bool) {
	for _, p := range d.Facts.Managed {
		if p.Target == kind {
			path = p.Path
			break
		}
	}
	for _, c := range d.Facts.Capabilities {
		if c.Name != kinds[kind] {
			continue
		}
		capability = DeviceCap{State: c.State, Reason: c.Reason, Detail: c.Detail}
		supported = c.Granted && c.State != "missing"
		return capability, path, supported
	}
	return DeviceCap{State: "missing"}, path, false
}

// RecordChange advances the desired version and queues enabled targets in the caller's transaction.
func (m *Module) RecordChange(ctx context.Context, tx pgx.Tx, kind, actor string) error {
	if actor == "" {
		actor = "system"
	}
	rows, err := tx.Query(ctx, `SELECT t.id, t.version, COALESCE(u.id, 0), COALESCE(u.delegation_epoch, 0)
		FROM managed_advance_targets($1) t LEFT JOIN users u ON u.username = NULLIF($2, 'system')`, kind, actor)
	if err != nil {
		return err
	}
	args, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (reconcileArgs, error) {
		a := reconcileArgs{Actor: actor}
		err := row.Scan(&a.TargetID, &a.Version, &a.ActorID, &a.DelegationEpoch)
		return a, err
	})
	if err != nil {
		return err
	}
	for _, a := range args {
		if err := m.queue.InsertTx(ctx, tx, a, nil); err != nil {
			return err
		}
	}
	return nil
}

// Changed records activations that do not have a catalog edit transaction, such as a file reload.
func (m *Module) Changed(ctx context.Context, kind, actor string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		return m.RecordChange(ctx, tx, kind, actor)
	})
}

func (m *Module) propose(ctx context.Context, targetID int64, requester auth.User, manual bool) (Delivery, error) {
	return m.proposeVersion(ctx, targetID, requester, manual, nil)
}

func (m *Module) proposeVersion(ctx context.Context, targetID int64, requester auth.User, manual bool, expected *int64) (Delivery, error) {
	actor := requester.Username
	var kind string
	var version int64
	err := m.pool.QueryRow(ctx, `SELECT kind, desired_version FROM managed_targets WHERE id = $1`, targetID).Scan(&kind, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		if expected != nil {
			return Delivery{}, nil
		}
		return Delivery{}, refusal(http.StatusNotFound, "managed.not_found", "下发目标不存在")
	}
	if err != nil {
		return Delivery{}, err
	}
	if expected != nil && version != *expected {
		return Delivery{}, nil
	}
	source := m.sources[kind]
	if source == nil {
		return Delivery{}, refusal(http.StatusConflict, "managed.kind_unavailable", kindUnavailable)
	}
	if code, message := source.Ready(ctx); code != "" {
		return Delivery{}, refusal(http.StatusConflict, "managed."+code, message)
	}
	content, err := source.Content(ctx)
	if err != nil {
		// A configuration validator can include secret-bearing input in its error.
		return Delivery{}, errors.New("generate managed content failed")
	}
	if len(content) > edgeproto.ManagedMaxContent {
		return Delivery{}, refusal(http.StatusRequestEntityTooLarge, "managed.too_large", "生成的文件超过 512 KB，无法经 Edge 下发")
	}
	sha := fmt.Sprintf("%x", sha256.Sum256(content))
	trigger := "change"
	if manual {
		trigger = "manual"
	}

	var delivery Delivery
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// File reloads have no user grant. Changes bound to a user carry
		// that user's epoch across the durable reconciliation queue.
		if manual || requester.ID != 0 {
			role := "admin"
			if expected != nil {
				role = "operator"
			}
			allowed, err := requester.CanDelegate(ctx, tx, role)
			if err != nil {
				return err
			}
			if !allowed {
				if manual {
					return refusal(http.StatusForbidden, "managed.forbidden", "没有权限发起下发")
				}
				return auth.AuditDetailIn(ctx, tx, "system", "managed.delivery.cancel", fmt.Sprintf("managed_target:%d", targetID),
					map[string]any{"reason": "user_revoked", "requested_by": actor, "kind": kind, "desired_version": version})
			}
		}
		var deviceID, currentVersion int64
		var autoApprove, enabled bool
		err := tx.QueryRow(ctx, `SELECT device_id, auto_approve, enabled, desired_version FROM managed_targets WHERE id = $1 FOR UPDATE`,
			targetID).Scan(&deviceID, &autoApprove, &enabled, &currentVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			if expected != nil {
				return nil
			}
			return refusal(http.StatusNotFound, "managed.not_found", "下发目标不存在")
		}
		if err != nil {
			return err
		}
		if !enabled {
			if manual {
				return refusal(http.StatusConflict, "managed.target_disabled", "下发目标已停用")
			}
			return nil
		}
		if version != currentVersion {
			if manual {
				return refusal(http.StatusConflict, "managed.config_changed", "配置已更新，请重新发起下发")
			}
			return nil
		}
		if expected != nil {
			var proposed bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM managed_deliveries
				WHERE target_id = $1 AND desired_version = $2 AND "trigger" = 'change')`, targetID, version).Scan(&proposed); err != nil || proposed {
				return err
			}
		}

		var id int64
		if !manual {
			var applied bool
			err := tx.QueryRow(ctx, `SELECT COALESCE((
					SELECT id FROM managed_deliveries
					WHERE target_id = $1 AND desired_version = $3 AND status = 'pending' AND sha256 = $2 ORDER BY id DESC LIMIT 1
				), 0), EXISTS (
					SELECT 1 FROM (
						SELECT id, sha256 FROM managed_deliveries
						WHERE target_id = $1 AND status = 'applied' ORDER BY id DESC LIMIT 1
					) last_applied
					WHERE sha256 = $2 AND NOT EXISTS (
						SELECT 1 FROM managed_deliveries
						WHERE target_id = $1 AND id > last_applied.id AND status IN ('pending','approved','running','unknown')
					)
				)`, targetID, sha, version).Scan(&id, &applied)
			if err != nil {
				return err
			}
			if id == 0 && applied {
				return nil
			}
		}
		if id == 0 {
			sealed, err := m.box.Seal(deliveryPurpose, content)
			if err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `UPDATE managed_deliveries SET status = 'superseded', sealed = NULL, finished_at = now()
				WHERE target_id = $1 AND (status = 'pending' OR (status = 'approved' AND desired_version < $2)) RETURNING id`, targetID, version)
			if err != nil {
				return err
			}
			superseded, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			if err := auditSupersededIn(ctx, tx, actor, kind, deviceID, targetID, superseded...); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO managed_deliveries
				(target_id, sha256, size, sealed, status, "trigger", requested_by, requested_by_id, desired_version)
				VALUES ($1, $2, $3, $4, 'pending', $5, $6,
					COALESCE(NULLIF($7::bigint, 0), CASE WHEN $6 <> 'system' THEN (SELECT id FROM users WHERE username = $6) END), $8)
				RETURNING id`,
				targetID, sha, len(content), sealed, trigger, actor, requester.ID, version).Scan(&id); err != nil {
				return err
			}
			auditTarget := fmt.Sprintf("managed_delivery:%d", id)
			detail := map[string]any{
				"kind": kind, "device_id": deviceID, "target_id": targetID, "sha256": sha, "size": len(content), "trigger": trigger, "desired_version": version,
			}
			if err := auth.AuditDetailIn(ctx, tx, actor, "managed.delivery.propose", auditTarget, detail); err != nil {
				return err
			}
			if autoApprove && m.selfApproval() {
				if _, err := tx.Exec(ctx, `UPDATE managed_deliveries
					SET status = 'approved', decided_by = 'system', auto_approved = true, decided_at = now() WHERE id = $1`, id); err != nil {
					return err
				}
				if err := auth.AuditDetailIn(ctx, tx, "system", "managed.delivery.approve", auditTarget,
					map[string]any{"kind": kind, "device_id": deviceID, "target_id": targetID, "auto": true}); err != nil {
					return err
				}
				if err := m.queue.InsertTx(ctx, tx, executeArgs{DeliveryID: id}, executeOpts); err != nil {
					return err
				}
			}
		}
		rows, err := tx.Query(ctx, deliverySelect+` WHERE d.id = $1`, id)
		if err != nil {
			return err
		}
		delivery, err = pgx.CollectOneRow(rows, pgx.RowToStructByNameLax[Delivery])
		return err
	})
	return delivery, err
}

func auditSupersededIn(ctx context.Context, tx pgx.Tx, actor, kind string, deviceID, targetID int64, ids ...int64) error {
	for _, id := range ids {
		if err := auth.AuditDetailIn(ctx, tx, actor, "managed.delivery.supersede", fmt.Sprintf("managed_delivery:%d", id),
			map[string]any{"kind": kind, "device_id": deviceID, "target_id": targetID}); err != nil {
			return err
		}
	}
	return nil
}

// WithdrawDeliveriesOf cancels queued approvals under the same row lock as
// execute. The decision remains visible, but the sealed payload is discarded.
func WithdrawDeliveriesOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `UPDATE managed_deliveries d
		SET status = 'cancelled', result_code = 'user_revoked', sealed = NULL, finished_at = now()
		FROM managed_targets t WHERE d.target_id = t.id AND d.status IN ('pending', 'approved')
		AND (d.requested_by_id = (SELECT id FROM users WHERE username=$1)
			OR (d.requested_by_id IS NULL AND d.requested_by <> 'system' AND d.requested_by = $1)
			OR (d.status = 'approved' AND NOT d.auto_approved AND d.decided_by = $1))
		RETURNING d.id, d.target_id, t.kind, t.device_id, d.requested_by, d.decided_by`, username)
	if err != nil {
		return err
	}
	deliveries, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[Delivery])
	if err != nil {
		return err
	}
	for _, d := range deliveries {
		if err := auth.AuditDetailIn(ctx, tx, actor, "managed.delivery.cancel", fmt.Sprintf("managed_delivery:%d", d.ID),
			map[string]any{"kind": d.Kind, "device_id": d.DeviceID, "target_id": d.TargetID, "reason": "user_revoked",
				"revoked_user": username, "requested_by": d.RequestedBy, "approved_by": d.DecidedBy}); err != nil {
			return err
		}
	}
	return nil
}

// DecideApproval translates the approval center's ID and refusals. Both entry points use decide.
func (m *Module) DecideApproval(ctx context.Context, approvalID int64, user auth.User, approve bool, note string) error {
	if !user.Can("admin") {
		return &actions.Error{Status: http.StatusForbidden, Code: "forbidden", Message: "没有权限执行这个操作"}
	}
	var id int64
	err := m.pool.QueryRow(ctx, `SELECT id FROM managed_deliveries WHERE approval_id = $1`, approvalID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return actions.ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = m.decide(ctx, id, user, approve, note)
	var failure *Error
	if !errors.As(err, &failure) {
		return err
	}
	code := strings.TrimPrefix(failure.Code, "managed.")
	if code == "target_disabled" {
		code = "not_pending"
	}
	return &actions.Error{Status: failure.Status, Code: code, Message: failure.Message}
}

func (m *Module) decide(ctx context.Context, id int64, user auth.User, approve bool, note string) (Delivery, error) {
	note = strings.TrimSpace(note)
	if !approve && note == "" {
		return Delivery{}, refusal(http.StatusBadRequest, "managed.note_required", "拒绝下发时请填写原因")
	}
	if utf8.RuneCountInString(note) > 500 {
		return Delivery{}, refusal(http.StatusBadRequest, "managed.note_too_long", "备注不能超过 500 字")
	}
	var targetID int64
	err := m.pool.QueryRow(ctx, `SELECT target_id FROM managed_deliveries WHERE id = $1`, id).Scan(&targetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, refusal(http.StatusNotFound, "managed.not_found", "下发记录不存在")
	}
	if err != nil {
		return Delivery{}, err
	}
	var delivery Delivery
	var stale bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		allowed, err := user.CanDelegate(ctx, tx, "admin")
		if err != nil {
			return err
		}
		if !allowed {
			return refusal(http.StatusForbidden, "managed.forbidden", "没有权限审批下发")
		}
		var enabled bool
		var version int64
		err = tx.QueryRow(ctx, `SELECT enabled, desired_version FROM managed_targets WHERE id = $1 FOR SHARE`, targetID).Scan(&enabled, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return refusal(http.StatusNotFound, "managed.not_found", "下发记录不存在")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, deliverySelect+` WHERE d.id = $1 FOR UPDATE OF d`, id)
		if err != nil {
			return err
		}
		delivery, err = pgx.CollectOneRow(rows, pgx.RowToStructByNameLax[Delivery])
		if errors.Is(err, pgx.ErrNoRows) {
			return refusal(http.StatusNotFound, "managed.not_found", "下发记录不存在")
		}
		if err != nil {
			return err
		}
		if !enabled {
			return refusal(http.StatusConflict, "managed.target_disabled", "下发目标已停用，排队中的下发已取消")
		}
		if delivery.DesiredVersion != version && (delivery.Status == StatusPending || delivery.Status == StatusSuperseded) {
			stale = true
			if delivery.Status == StatusSuperseded {
				return nil
			}
			if err := tx.QueryRow(ctx, `UPDATE managed_deliveries SET status = 'superseded', sealed = NULL, finished_at = now()
				WHERE id = $1 RETURNING finished_at`, id).Scan(&delivery.FinishedAt); err != nil {
				return err
			}
			delivery.Status = StatusSuperseded
			return auditSupersededIn(ctx, tx, user.Username, delivery.Kind, delivery.DeviceID, targetID, id)
		}
		if delivery.Status != StatusPending {
			return refusal(http.StatusConflict, "managed.not_pending", "这条下发已不在待审批状态")
		}
		selfApproval := delivery.requestedBy(user)
		if selfApproval && !m.selfApproval() {
			return refusal(http.StatusForbidden, "managed.self_approval", "不能审批自己提出的下发")
		}
		status, action := StatusRejected, "managed.delivery.reject"
		detail := map[string]any{"kind": delivery.Kind, "device_id": delivery.DeviceID, "target_id": delivery.TargetID}
		if selfApproval {
			detail["self_approval"] = true
		}
		if approve {
			status, action = StatusApproved, "managed.delivery.approve"
		} else {
			detail["note"] = note
		}
		if err := tx.QueryRow(ctx, `UPDATE managed_deliveries SET status = $2, decided_by = $3,
			decided_at = now(), decision_note = $4, self_approval = $5,
			sealed = CASE WHEN $2 = 'rejected' THEN NULL ELSE sealed END WHERE id = $1 RETURNING decided_at`,
			id, status, user.Username, note, selfApproval).Scan(&delivery.DecidedAt); err != nil {
			return err
		}
		delivery.Status, delivery.DecidedBy, delivery.DecisionNote, delivery.SelfApproval = status, user.Username, note, selfApproval
		if err := auth.AuditDetailIn(ctx, tx, user.Username, action, fmt.Sprintf("managed_delivery:%d", id), detail); err != nil {
			return err
		}
		if approve {
			return m.queue.InsertTx(ctx, tx, executeArgs{DeliveryID: id}, executeOpts)
		}
		return nil
	})
	if err == nil && stale {
		err = refusal(http.StatusConflict, "managed.config_changed", "配置已更新，请查看最新的下发申请")
	}
	return delivery, err
}

func (m *Module) MayDecide(d Delivery, user auth.User) bool {
	return d.Status == StatusPending && !user.MustChangePassword && user.Can("admin") && (!d.requestedBy(user) || m.selfApproval())
}

func (d Delivery) requestedBy(user auth.User) bool {
	return d.RequestedBy == user.Username || (d.RequestedByID != nil && *d.RequestedByID == user.ID)
}

func (m *Module) createTarget(ctx context.Context, kind string, deviceID int64, autoApprove bool, user auth.User) (Target, error) {
	if _, ok := kinds[kind]; !ok {
		return Target{}, refusal(http.StatusBadRequest, "managed.invalid_kind", "不支持这类下发文件")
	}
	if autoApprove && !m.selfApproval() {
		return Target{}, refusal(http.StatusForbidden, "managed.auto_approve_forbidden", autoApproveForbidden)
	}
	source := m.sources[kind]
	if source == nil {
		return Target{}, refusal(http.StatusConflict, "managed.kind_unavailable", kindUnavailable)
	}
	if code, message := source.Ready(ctx); code != "" {
		return Target{}, refusal(http.StatusConflict, "managed."+code, message)
	}
	knownDevices, err := m.devs.Devices(ctx)
	if err != nil {
		return Target{}, err
	}
	i := slices.IndexFunc(knownDevices, func(d devices.Device) bool { return d.ID == deviceID })
	if i < 0 {
		return Target{}, refusal(http.StatusNotFound, "managed.device_not_found", "设备不存在")
	}
	device := knownDevices[i]
	capability, path, supported := m.deviceCap(device, kind)
	if !supported {
		message := "这台机器的 Edge 还未上报受管路径能力，可改用下载"
		if capability.State != "missing" && slices.ContainsFunc(device.Facts.Capabilities, func(c edgeproto.Capability) bool {
			return c.Name == kinds[kind] && !c.Granted
		}) {
			message = "这台机器安装 Edge 时没有声明这个受管路径"
		}
		return Target{}, refusal(http.StatusConflict, "managed.capability_missing", message)
	}
	target := Target{
		Kind: kind, DeviceID: deviceID, DeviceName: device.Name, Online: device.Status == "online",
		Path: path, Capability: capability, AutoApprove: autoApprove, Enabled: true,
		CreatedBy: user.Username, UpdatedBy: user.Username,
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO managed_targets (kind, device_id, auto_approve, created_by, updated_by)
			VALUES ($1, $2, $3, $4, $4) ON CONFLICT (kind, device_id) DO NOTHING
			RETURNING id, created_at, updated_at`, kind, deviceID, autoApprove, user.Username).
			Scan(&target.ID, &target.CreatedAt, &target.UpdatedAt)
		var pgErr *pgconn.PgError
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return refusal(http.StatusConflict, "managed.target_exists", "这台设备已是该类文件的下发目标")
		case errors.As(err, &pgErr) && pgErr.Code == "23503":
			return refusal(http.StatusNotFound, "managed.device_not_found", "设备不存在")
		case err != nil:
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "managed.target.create", fmt.Sprintf("managed_target:%d", target.ID),
			map[string]any{"kind": kind, "device_id": deviceID, "auto_approve": autoApprove})
	})
	return target, err
}

func (m *Module) updateTarget(ctx context.Context, id int64, autoApprove, enabled *bool, user auth.User) (Target, error) {
	devices, err := m.devs.Devices(ctx)
	if err != nil {
		return Target{}, err
	}
	var target Target
	var reenabled bool
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, targetSelect+` WHERE t.id = $1 FOR UPDATE OF t`, id)
		if err != nil {
			return err
		}
		target, err = pgx.CollectOneRow(rows, pgx.RowToStructByNameLax[Target])
		if errors.Is(err, pgx.ErrNoRows) {
			return refusal(http.StatusNotFound, "managed.not_found", "下发目标不存在")
		}
		if err != nil {
			return err
		}
		detail := map[string]any{"kind": target.Kind, "device_id": target.DeviceID}
		if autoApprove != nil && target.AutoApprove != *autoApprove {
			if *autoApprove && !m.selfApproval() {
				return refusal(http.StatusForbidden, "managed.auto_approve_forbidden", autoApproveForbidden)
			}
			target.AutoApprove = *autoApprove
			detail["auto_approve"] = target.AutoApprove
		}
		if enabled != nil && target.Enabled != *enabled {
			target.Enabled = *enabled
			reenabled = target.Enabled
			detail["enabled"] = target.Enabled
			if !target.Enabled {
				inFlight, err := tx.Exec(ctx, `UPDATE managed_deliveries SET started_before_disable = true
					WHERE target_id = $1 AND status = 'running'`, id)
				if err != nil {
					return err
				}
				rows, err := tx.Query(ctx, `UPDATE managed_deliveries
					SET status = 'cancelled', result_code = 'target_disabled', sealed = NULL, finished_at = now()
					WHERE target_id = $1 AND status IN ('pending','approved') RETURNING id`, id)
				if err != nil {
					return err
				}
				cancelled, err := pgx.CollectRows(rows, pgx.RowTo[int64])
				if err != nil {
					return err
				}
				for _, deliveryID := range cancelled {
					if err := auth.AuditDetailIn(ctx, tx, user.Username, "managed.delivery.cancel", fmt.Sprintf("managed_delivery:%d", deliveryID),
						map[string]any{"kind": target.Kind, "device_id": target.DeviceID, "target_id": id, "reason": "target_disabled"}); err != nil {
						return err
					}
				}
				detail["cancelled"] = len(cancelled)
				detail["in_flight"] = inFlight.RowsAffected()
			}
		}
		target.UpdatedBy = user.Username
		if err := tx.QueryRow(ctx, `UPDATE managed_targets SET auto_approve = $2, enabled = $3,
			updated_by = $4, updated_at = now() WHERE id = $1 RETURNING updated_at`,
			id, target.AutoApprove, target.Enabled, target.UpdatedBy).Scan(&target.UpdatedAt); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "managed.target.update", fmt.Sprintf("managed_target:%d", id), detail)
	})
	if err != nil {
		return Target{}, err
	}
	if reenabled {
		if _, err := m.propose(ctx, id, user, false); err != nil {
			m.log.Warn("propose managed delivery after enabling target", "kind", target.Kind, "target_id", id, "error", err)
		}
	}
	for _, device := range devices {
		if device.ID == target.DeviceID {
			target.Online = device.Status == "online"
			target.Capability, target.Path, _ = m.deviceCap(device, target.Kind)
			break
		}
	}
	return target, nil
}

func (m *Module) deleteTarget(ctx context.Context, id int64, user auth.User) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var kind string
		var deviceID int64
		err := tx.QueryRow(ctx, `DELETE FROM managed_targets WHERE id = $1 RETURNING kind, device_id`, id).Scan(&kind, &deviceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return refusal(http.StatusNotFound, "managed.not_found", "下发目标不存在")
		}
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "managed.target.delete", fmt.Sprintf("managed_target:%d", id),
			map[string]any{"kind": kind, "device_id": deviceID})
	})
}

func (m *Module) overview(ctx context.Context, kind string, user auth.User) (Overview, error) {
	if _, ok := kinds[kind]; !ok {
		return Overview{}, refusal(http.StatusBadRequest, "managed.invalid_kind", "不支持这类下发文件")
	}
	result := Overview{Kind: kind, Candidates: []Candidate{}, SelfApproval: m.selfApproval()}
	if source := m.sources[kind]; source == nil {
		result.Ready, result.Message = "managed.kind_unavailable", kindUnavailable
	} else if code, message := source.Ready(ctx); code != "" {
		result.Ready, result.Message = "managed."+code, message
	}
	rows, err := m.pool.Query(ctx, targetSelect+` WHERE t.kind = $1 ORDER BY t.id`, kind)
	if err != nil {
		return Overview{}, err
	}
	result.Targets, err = pgx.CollectRows(rows, pgx.RowToStructByNameLax[Target])
	if err != nil {
		return Overview{}, err
	}
	targets := make(map[int64]*Target, len(result.Targets))
	for i := range result.Targets {
		t := &result.Targets[i]
		t.Capability = DeviceCap{State: "missing"}
		targets[t.DeviceID] = t
	}
	devices, err := m.devs.Devices(ctx)
	if err != nil {
		return Overview{}, err
	}
	for _, device := range devices {
		capability, path, supported := m.deviceCap(device, kind)
		online := device.Status == "online"
		if target := targets[device.ID]; target != nil {
			target.DeviceName, target.Online, target.Capability, target.Path = device.Name, online, capability, path
		} else if capability.State != "missing" {
			result.Candidates = append(result.Candidates, Candidate{
				DeviceID: device.ID, Name: device.Name, Online: online, Path: path, Capability: capability, Supported: supported,
			})
		}
	}
	rows, err = m.pool.Query(ctx, deliverySelect+` WHERE t.kind = $1 ORDER BY d.id DESC LIMIT 10`, kind)
	if err != nil {
		return Overview{}, err
	}
	result.Deliveries, err = pgx.CollectRows(rows, pgx.RowToStructByNameLax[Delivery])
	if err != nil {
		return Overview{}, err
	}
	for i := range result.Deliveries {
		d := &result.Deliveries[i]
		d.MayDecide = m.MayDecide(*d, user)
	}
	err = m.pool.QueryRow(ctx, `SELECT count(*) FROM managed_deliveries d
		JOIN managed_targets t ON t.id = d.target_id WHERE t.kind = $1 AND d.status = 'pending'`, kind).Scan(&result.Pending)
	return result, err
}

type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }

func refusal(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

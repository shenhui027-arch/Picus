// Package actions is the approval gate for changes to managed hosts. Someone (a person or the AI)
// proposes one action of package actioncatalog for one device; nothing runs until a second person
// approves it. The approved request is run exactly once through the device's Edge, and every step
// is written to the audit log in the transaction that makes it.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

const (
	// requestTTL is how long a request waits for a decision.
	requestTTL = 24 * time.Hour
	maxReason  = 500 // characters
	maxNote    = 500 // characters
	// expireInterval is how often pending requests past their time are marked expired.
	expireInterval = time.Minute

	// The actor of what the platform does on its own, and of what the AI proposes.
	actorSystem = "system"
	actorAI     = "ai"
	aiName      = "AI 助手"
)

// Devices is what this module needs of the devices module; *devices.Module satisfies it.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Incidents is what this module needs of the incidents module; *incidents.Service satisfies it.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
}

// Module serves /api/v1/actions and /api/v1/approvals and runs approved requests.
type Module struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	devs  Devices
	incs  Incidents
	log   *slog.Logger
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, incs Incidents, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, devs: devs, incs: incs, log: log}
	jobs.AddWorker[executeArgs](queue, executeWorker{m: m})
	jobs.AddWorker[expireArgs](queue, expireWorker{m: m})
	queue.AddPeriodic(expireInterval, expireArgs{})
	return m
}

// Error is a refusal the caller can act on: Code (without the "actions." prefix) is stable, Message
// is the Chinese fallback text, and Param names the parameter for "invalid_params".
type Error struct {
	Status  int
	Code    string
	Message string
	Param   string
}

func (e *Error) Error() string { return e.Message }

func refuse(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

var (
	errNotFoundAPI  = refuse(http.StatusNotFound, "not_found", "审批单不存在")
	errNotPending   = refuse(http.StatusConflict, "not_pending", "审批单已经处理过了")
	errExpired      = refuse(http.StatusConflict, "expired", "审批单已过期")
	errSelfApproval = refuse(http.StatusForbidden, "self_approval", "不能审批自己发起的请求")
	errNoteRequired = refuse(http.StatusBadRequest, "note_required", "拒绝时必须写明原因")
	errNoteTooLong  = refuse(http.StatusBadRequest, "note_too_long", "备注最多 500 字")
	errCannotCancel = refuse(http.StatusForbidden, "cannot_cancel", "只有发起人或管理员可以撤回")
)

// Proposal is an action someone wants run. Proposing only files a pending request: nothing runs
// until a person approves it.
type Proposal struct {
	Action     string
	Params     map[string]string
	DeviceID   int64
	Reason     string
	IncidentID int64 // 0 = none
	// OnBehalfOf is the username of the person the AI was working for (a conversation); empty when
	// it worked on its own (an automatic investigation). That person may not approve the request.
	OnBehalfOf string
}

// ProposeFromAI files a pending request the AI suggests (source "ai"). The entry point for
// agenttools. The requester is the person the AI worked for, so asking the AI to propose does not
// get around "the requester may not approve"; without one it is "ai". A refusal is an *Error.
func (m *Module) ProposeFromAI(ctx context.Context, p Proposal) (Request, error) {
	by := actorAI
	if p.OnBehalfOf != "" {
		by = p.OnBehalfOf
	}
	return m.propose(ctx, p, by, aiName, "ai")
}

// Catalog is the fixed list of actions that can be proposed.
func (m *Module) Catalog() []actioncatalog.Action { return actioncatalog.List() }

// propose validates p and files it as a pending request. source is "ai", or "" to choose between
// "manual" and "incident".
func (m *Module) propose(ctx context.Context, p Proposal, by, byName, source string) (Request, error) {
	action, commands, err := commandsFor(p.Action, p.Params)
	if err != nil {
		return Request{}, err
	}
	reason := strings.TrimSpace(p.Reason)
	if reason == "" {
		return Request{}, refuse(http.StatusBadRequest, "reason_required", "请写明执行原因")
	}
	if utf8.RuneCountInString(reason) > maxReason {
		return Request{}, refuse(http.StatusBadRequest, "reason_too_long", "原因最多 500 字")
	}
	device, found, err := m.device(ctx, p.DeviceID)
	if err != nil {
		return Request{}, err
	}
	if !found {
		return Request{}, refuse(http.StatusBadRequest, "device_not_found", "设备不存在")
	}
	var incidentID *int64
	if p.IncidentID != 0 {
		if _, err := m.incs.Incident(ctx, p.IncidentID); errors.Is(err, incidents.ErrNotFound) {
			return Request{}, refuse(http.StatusBadRequest, "incident_not_found", "事件不存在")
		} else if err != nil {
			return Request{}, fmt.Errorf("look up incident: %w", err)
		}
		incidentID = &p.IncidentID
	}
	if source == "" {
		source = "manual"
		if incidentID != nil {
			source = "incident"
		}
	}
	params := map[string]string{}
	for k, v := range p.Params {
		params[k] = v
	}
	var req Request
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		req, err = insertRequest(ctx, tx, newRequest{
			action: action.ID, risk: action.Risk, params: params, commands: commands, deviceID: device.ID,
			deviceName: device.Name, reason: reason, source: source, incidentID: incidentID,
			requestedBy: by, requestedByName: byName,
		})
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, by, "action.request", target(req.ID),
			map[string]any{"action": req.Action, "device": req.DeviceName, "source": req.Source})
	})
	return req, err
}

// commandsFor checks an action and its parameters and returns the commands they make.
func commandsFor(id string, params map[string]string) (actioncatalog.Action, [][]string, error) {
	action, ok := actioncatalog.Lookup(id)
	if !ok {
		return action, nil, refuse(http.StatusBadRequest, "unknown_action", "不支持的动作")
	}
	commands, err := actioncatalog.Commands(id, params)
	var paramErr *actioncatalog.ParamError
	if errors.As(err, &paramErr) {
		return action, nil, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 " + paramErr.Param + " 不合法", Param: paramErr.Param}
	}
	return action, commands, err
}

func (m *Module) device(ctx context.Context, id int64) (devices.Device, bool, error) {
	list, err := m.devs.Devices(ctx)
	if err != nil {
		return devices.Device{}, false, fmt.Errorf("list devices: %w", err)
	}
	for _, d := range list {
		if d.ID == id {
			return d, true, nil
		}
	}
	return devices.Device{}, false, nil
}

func target(id int64) string { return "action_request:" + strconv.FormatInt(id, 10) }

// decide approves or rejects a pending request for user. Approving queues its execution in the
// same transaction. A request found past its time is marked expired (and that committed) before
// the refusal.
func (m *Module) decide(ctx context.Context, id int64, user auth.User, approve bool, note string) (Request, error) {
	note = strings.TrimSpace(note)
	if !approve && note == "" {
		return Request{}, errNoteRequired
	}
	if utf8.RuneCountInString(note) > maxNote {
		return Request{}, errNoteTooLong
	}
	var req Request
	var refusal *Error
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		req, err = getRequest(ctx, tx, id, true)
		if errors.Is(err, errNotFound) {
			refusal = errNotFoundAPI
			return nil
		}
		if err != nil {
			return err
		}
		if req.Status != StatusPending {
			refusal = errNotPending
			return nil
		}
		var expired bool
		if err := tx.QueryRow(ctx, `SELECT $1::timestamptz <= now()`, req.ExpiresAt).Scan(&expired); err != nil {
			return fmt.Errorf("check expiry: %w", err)
		}
		if expired {
			refusal = errExpired
			if req, err = setStatus(ctx, tx, id, StatusExpired); err != nil {
				return err
			}
			return auth.AuditIn(ctx, tx, actorSystem, "action.expire", target(id))
		}
		if req.RequestedBy == user.Username {
			refusal = errSelfApproval
			return nil
		}
		status, auditAction := StatusRejected, "action.reject"
		if approve {
			status, auditAction = StatusApproved, "action.approve"
		}
		if req, err = setDecision(ctx, tx, id, status, user.Username, user.DisplayName, note); err != nil {
			return err
		}
		if err := auth.AuditDetailIn(ctx, tx, user.Username, auditAction, target(id),
			map[string]any{"action": req.Action, "device": req.DeviceName, "requested_by": req.RequestedBy}); err != nil {
			return err
		}
		if approve {
			return m.queue.InsertTx(ctx, tx, executeArgs{RequestID: id}, executeOpts)
		}
		return nil
	})
	if err != nil {
		return Request{}, err
	}
	if refusal != nil {
		return Request{}, refusal
	}
	return req, nil
}

// cancel withdraws a pending request; only its requester or an admin may.
func (m *Module) cancel(ctx context.Context, id int64, user auth.User) (Request, error) {
	var req Request
	var refusal *Error
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		req, err = getRequest(ctx, tx, id, true)
		switch {
		case errors.Is(err, errNotFound):
			refusal = errNotFoundAPI
			return nil
		case err != nil:
			return err
		case req.RequestedBy != user.Username && !user.Can("admin"):
			refusal = errCannotCancel
			return nil
		case req.Status != StatusPending:
			refusal = errNotPending
			return nil
		}
		if req, err = setStatus(ctx, tx, id, StatusCancelled); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "action.cancel", target(id))
	})
	if err != nil {
		return Request{}, err
	}
	if refusal != nil {
		return Request{}, refusal
	}
	return req, nil
}

// WithdrawRequestsOf cancels the pending requests of an account that is being disabled: what that
// person asked for no longer has anyone standing behind it. Requests already approved are left to
// run (a second person decided them) and requests already decided keep their record. It runs
// inside the transaction that disables the account; register it with auth.Service.OnUserDisabled.
func WithdrawRequestsOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx,
		`UPDATE action_requests SET status = 'cancelled', decided_by = $2, decided_at = now(), error_code = 'requester_disabled'
		 WHERE status = 'pending' AND requested_by = $1 RETURNING id`, username, actor)
	if err != nil {
		return fmt.Errorf("withdraw action requests: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("withdraw action requests: %w", err)
	}
	for _, id := range ids {
		if err := auth.AuditDetailIn(ctx, tx, actor, "action.cancel", target(id),
			map[string]any{"reason": "requester_disabled", "requested_by": username}); err != nil {
			return err
		}
	}
	return nil
}

// expireDue marks every pending request past its time expired, auditing each.
func (m *Module) expireDue(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`UPDATE action_requests SET status = 'expired'
			 WHERE id IN (SELECT id FROM action_requests WHERE status = 'pending' AND expires_at <= now() FOR UPDATE SKIP LOCKED)
			 RETURNING id`)
		if err != nil {
			return fmt.Errorf("expire action requests: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("expire action requests: %w", err)
		}
		for _, id := range ids {
			if err := auth.AuditIn(ctx, tx, actorSystem, "action.expire", target(id)); err != nil {
				return err
			}
		}
		return nil
	})
}

// forUser fills in what user may do with the request.
func forUser(r Request, user auth.User, now time.Time) Request {
	pending := r.Status == StatusPending && r.ExpiresAt.After(now)
	r.CanDecide = pending && user.Can("operator") && r.RequestedBy != user.Username
	r.CanCancel = r.Status == StatusPending && user.Can("operator") && (r.RequestedBy == user.Username || user.Can("admin"))
	return r
}

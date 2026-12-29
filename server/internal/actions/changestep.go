package actions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

// Change run approvals (docs/设计/变更沉淀成技能.md §4, PR 3). A change run (package changerun)
// files one request per ready write step and host, and at most one group request per run, through
// the same gate as every other request: the approvals page lists them, a second person decides,
// expiry, audit and cancellation are the same. What differs:
//
//   - source and origin_kind are "change_run", origin_id the run. The requester is the run's
//     requester and may never decide it, whatever AllowSelfApproval says (barred): the change
//     approvals take no global self-approval switch.
//   - They are console only (ConsoleOnly): the IM bot cannot decide them.
//   - Approving does not queue this package's executor. The approval hook of package changerun
//     (OnChangeApproved) runs in the approving transaction and queues the run's own dispatch,
//     which re-checks everything, claims the request (ClaimChangeStep) and records the outcome
//     (FinishChangeStep). executeWorker never runs a change request.
//   - A group request (action ActionChangeGroup, device_id 0) is never run either: it stays
//     approved until the run ends and only lets the run skip per-step approval for the steps it
//     lists (never one with an approval class: changerun decides which).
//
// The request's change column holds ChangeView: what the approval drawer shows beyond the action.

// SourceChangeRun is the source and origin kind of a change run's requests.
const (
	SourceChangeRun = "change_run"
	OriginChangeRun = "change_run"
)

// ActionChangeGroup is the action of a group approval request. Like terminal.open it is not in the
// action catalog: nothing can propose or run it but package changerun.
const ActionChangeGroup = "change.group"

// ChangeView is what an approver sees of a change step or group beyond the action and params.
type ChangeView struct {
	RunID       int64  `json:"run_id"`
	StepID      int64  `json:"step_id,omitempty"` // 0 for a group
	SkillName   string `json:"skill_name"`
	Revision    int    `json:"revision"`
	Digest      string `json:"content_digest"`
	Role        string `json:"role,omitempty"`
	Seq         int    `json:"seq,omitempty"`
	Direction   string `json:"direction,omitempty"` // forward, rollback
	Attempt     int    `json:"attempt,omitempty"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	// Classes are the step's approval classes (root, restart, config, package).
	Classes []string `json:"classes,omitempty"`
	// Precheck is what the run's precheck found on this host (versions, artifact digest and
	// transaction, config digests, unit state), as the approver must see it.
	Precheck map[string]any `json:"precheck,omitempty"`
	// Rollback says how this step is undone, or why it cannot be.
	Rollback string `json:"rollback,omitempty"`
	// Group lists the steps a group request covers (device, seq, action).
	Group []ChangeGroupItem `json:"group,omitempty"`
}

// ChangeGroupItem is one step a group approval covers.
type ChangeGroupItem struct {
	StepID     int64  `json:"step_id"`
	DeviceID   int64  `json:"device_id"`
	DeviceName string `json:"device_name"`
	Seq        int    `json:"seq"`
	Action     string `json:"action"`
}

// ChangeStepProposal is one step attempt to approve on one host.
type ChangeStepProposal struct {
	Requester  auth.User
	Initiator  auth.User // the original requester, if another operator took over
	DeviceID   int64
	DeviceName string
	Action     string
	// Params include the Runtime ones bound for this attempt; Steps are actioncatalog.ChangeSteps of them.
	Params    map[string]string
	Steps     []actioncatalog.Step
	Reason    string
	ExpiresAt time.Time // not later than the run's deadline
	View      ChangeView
}

// ChangeGroupProposal asks one approval for the groupable steps of a run.
type ChangeGroupProposal struct {
	Requester auth.User
	Reason    string
	ExpiresAt time.Time
	View      ChangeView // View.Group lists the steps
}

// ChangeApprovedHook runs inside the transaction that approves a change request; an error rolls
// the approval back.
type ChangeApprovedHook func(ctx context.Context, tx pgx.Tx, req Request) error

// OnChangeApproved registers package changerun's approval hook. Register at startup.
func (m *Module) OnChangeApproved(hook ChangeApprovedHook) { m.onChange = hook }

// OnChangeEnded registers the hook told (after commit) of a change request that was rejected,
// expired or cancelled without being claimed, so the run can stop waiting. Register at startup.
func (m *Module) OnChangeEnded(hook func(ctx context.Context, req Request)) { m.onChangeEnded = hook }

// FileChangeStep files a pending request for one change step in tx (the run's transaction).
// A refusal is an *Error.
func (m *Module) FileChangeStep(ctx context.Context, tx pgx.Tx, p ChangeStepProposal) (Request, error) {
	a, _ := actioncatalog.Lookup(p.Action)
	steps, err := actioncatalog.ChangeSteps(p.Action, p.Params)
	if err != nil || !reflect.DeepEqual(steps, p.Steps) {
		return Request{}, refuse(http.StatusBadRequest, "invalid_params", "变更步骤与动作参数不一致")
	}
	n := newRequest{
		action: p.Action, params: p.Params, steps: steps, risk: a.Risk,
		deviceID: p.DeviceID, deviceName: p.DeviceName, reason: p.Reason,
	}
	if p.Initiator.ID != 0 && p.Initiator.ID != p.Requester.ID {
		n.originAuthor, n.originAuthorID = p.Initiator.Username, &p.Initiator.ID
	}
	return fileChangeRequest(ctx, tx, p.Requester, p.ExpiresAt, p.View, n)
}

// FileChangeGroup files the pending group request of a run in tx.
func (m *Module) FileChangeGroup(ctx context.Context, tx pgx.Tx, p ChangeGroupProposal) (Request, error) {
	return fileChangeRequest(ctx, tx, p.Requester, p.ExpiresAt, p.View, newRequest{
		action: ActionChangeGroup, risk: actioncatalog.RiskHigh, reason: p.Reason,
		params: map[string]string{"run_id": strconv.FormatInt(p.View.RunID, 10), "steps": strconv.Itoa(len(p.View.Group))},
		steps:  []actioncatalog.Step{},
	})
}

func fileChangeRequest(ctx context.Context, tx pgx.Tx, user auth.User, deadline time.Time, view ChangeView, n newRequest) (Request, error) {
	if err := lockOperator(ctx, tx, user); err != nil {
		return Request{}, err
	}
	n.source, n.originKind, n.originID = SourceChangeRun, OriginChangeRun, &view.RunID
	n.requestedBy, n.requestedByName, n.requestedByID = user.Username, user.DisplayName, &user.ID
	n.deadline, n.change = &deadline, &view
	req, err := insertRequest(ctx, tx, n)
	if err != nil {
		return Request{}, err
	}
	return req, auth.AuditDetailIn(ctx, tx, user.Username, "action.request", target(req.ID),
		changeAuditDetail(req, map[string]any{"source": SourceChangeRun, "requested_by": user.Username}))
}

func changeAuditDetail(req Request, extra map[string]any) map[string]any {
	if req.Change != nil {
		extra["run_id"], extra["step_id"], extra["attempt"] = req.Change.RunID, req.Change.StepID, req.Change.Attempt
		extra["classes"] = req.Change.Classes
	}
	return auditDetail(req, extra)
}

// ClaimChangeStep moves an approved change request to running under the device lock that
// executeWorker uses, in tx: the run's dispatch calls it right before sending change.run. It
// refuses (no change) with: errNotFound, errNotPending (not approved), errExpired (execute_by
// passed: the request is also marked expired, audited), errDeviceBusy (another action runs on the
// device, or a terminal window with write access is open there: ErrTerminalOpen).
func ClaimChangeStep(ctx context.Context, tx pgx.Tx, requestID int64) (Request, error) {
	req, err := getRequest(ctx, tx, requestID, true)
	if err != nil {
		return Request{}, err
	}
	if req.Source != SourceChangeRun || req.Action == ActionChangeGroup {
		return Request{}, errNotFound
	}
	if req.Status != StatusApproved {
		return req, errNotPending
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('picus.action.device', $1))`, req.DeviceID); err != nil {
		return Request{}, fmt.Errorf("lock device: %w", err)
	}
	var inTime, busy, terminal bool
	err = tx.QueryRow(ctx, `SELECT coalesce(least($1::timestamptz, $2::timestamptz) > clock_timestamp(), FALSE)
			AND $1::timestamptz IS NOT NULL,
		EXISTS (SELECT 1 FROM action_requests WHERE device_id = $3 AND status = 'running'),
		EXISTS (SELECT 1 FROM action_requests WHERE device_id = $3 AND action = $4
			AND status = 'approved' AND execute_by > clock_timestamp())`,
		req.ExecuteBy, req.ExpiresAt, req.DeviceID, ActionTerminal).Scan(&inTime, &busy, &terminal)
	if err != nil {
		return Request{}, err
	}
	detail := map[string]any{"requested_by": req.RequestedBy, "approved_by": req.DecidedBy}
	if !inTime {
		req, err = scanRequest(tx.QueryRow(ctx, `UPDATE action_requests SET status = 'expired', error_code = $2,
			finished_at = now() WHERE id = $1 RETURNING `+selectColumns(true), requestID, reasonExecuteDeadline))
		if err != nil {
			return Request{}, err
		}
		detail["reason"] = reasonExecuteDeadline
		if err := auth.AuditDetailIn(ctx, tx, actorSystem, "action.expire", target(req.ID), changeAuditDetail(req, detail)); err != nil {
			return Request{}, err
		}
		return req, errExpired
	}
	if busy {
		return req, errDeviceBusy
	}
	if terminal {
		return req, ErrTerminalOpen
	}
	req, err = scanRequest(tx.QueryRow(ctx, `UPDATE action_requests SET status = 'running', started_at = now()
		WHERE id = $1 RETURNING `+selectColumns(true), requestID))
	if err != nil {
		return Request{}, err
	}
	return req, auth.AuditDetailIn(ctx, tx, actorSystem, "action.dispatch", target(req.ID), changeAuditDetail(req, detail))
}

// IsChangeDeviceBusy identifies the shared device lock's busy result for change dispatch.
func IsChangeDeviceBusy(err error) bool { return errors.Is(err, errDeviceBusy) }

// ErrTerminalOpen: a terminal window is open on the device; a write step must wait (design §4.3).
var ErrTerminalOpen = errors.New("a terminal window is open on the device")

// ChangeStepOutcome is what the run's dispatch learnt of a claimed step.
type ChangeStepOutcome struct {
	Status    string // StatusSucceeded, StatusFailed or StatusUnknown
	ExitCode  *int
	Output    string // masked by the caller (redact.String), capped at maxOutput
	Truncated bool
	ErrorCode string
	ErrorText string
}

// FinishChangeStep records the outcome of a claimed change request in tx, with its audit row
// "action.result". Recording unknown and later the resolved status is allowed (unknown ->
// succeeded/failed, audited as "action.resolve" with the resolver); nothing else is rewritten.
func FinishChangeStep(ctx context.Context, tx pgx.Tx, requestID int64, o ChangeStepOutcome, resolver string) error {
	req, err := getRequest(ctx, tx, requestID, true)
	if err != nil {
		return err
	}
	if req.Source != SourceChangeRun || req.Action == ActionChangeGroup {
		return errNotFound
	}
	switch {
	case req.Status == StatusRunning && resolver == "":
		if o.Status != StatusSucceeded && o.Status != StatusFailed && o.Status != StatusUnknown {
			return errNotPending
		}
		written, detail, err := finish(ctx, tx, requestID, outcome{
			status: o.Status, exitCode: o.ExitCode, output: clean(o.Output, maxOutput),
			truncated: o.Truncated || len(o.Output) > maxOutput, errorCode: o.ErrorCode, errorText: clean(o.ErrorText, maxErrorText),
		})
		if err != nil || !written {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actorSystem, "action.result", target(req.ID), changeAuditDetail(req, detail))
	case req.Status == StatusUnknown && resolver != "" && (o.Status == StatusSucceeded || o.Status == StatusFailed):
		if _, err := tx.Exec(ctx, `UPDATE action_requests SET status = $2, finished_at = now(),
			exit_code = coalesce($3, exit_code), output = coalesce(nullif($4, ''), output),
			output_truncated = output_truncated OR $5, error_code = $6, error_text = $7
			WHERE id = $1 AND status = 'unknown'`, requestID, o.Status, o.ExitCode,
			clean(o.Output, maxOutput), o.Truncated || len(o.Output) > maxOutput, o.ErrorCode, clean(o.ErrorText, maxErrorText)); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, resolver, "action.resolve", target(req.ID),
			changeAuditDetail(req, map[string]any{"resolver": resolver, "status": o.Status, "reason": o.ErrorCode}))
	default:
		return errNotPending
	}
}

// EndChangeGroup ends a run's group request in tx when the run ends: approved -> succeeded, pending -> cancelled.
func EndChangeGroup(ctx context.Context, tx pgx.Tx, requestID int64, actor, reason string) error {
	r, err := scanRequest(tx.QueryRow(ctx, `UPDATE action_requests
		SET status = CASE WHEN status = 'approved' THEN 'succeeded' ELSE 'cancelled' END,
		    finished_at = now(), error_code = $2
		WHERE id = $1 AND source = 'change_run' AND action = $3 AND status IN ('approved', 'pending')
		RETURNING `+selectColumns(false), requestID, reason, ActionChangeGroup))
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	event := "action.result"
	if r.Status == StatusCancelled {
		event = "action.cancel"
	}
	return auth.AuditDetailIn(ctx, tx, actor, event, target(r.ID), changeAuditDetail(r, map[string]any{
		"status": r.Status, "reason": reason, "requested_by": r.RequestedBy, "approved_by": r.DecidedBy,
	}))
}

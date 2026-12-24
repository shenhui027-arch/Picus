package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/redact"
)

const (
	// callTimeout outlasts the Edge's own 45s limit for an action, so the Edge reports a timeout
	// first, and stays inside the job queue's one-minute attempt.
	callTimeout = 50 * time.Second
	// writeTimeout bounds recording the outcome; it runs even when the attempt's context has ended.
	writeTimeout   = 10 * time.Second
	dispatchWindow = callTimeout + writeTimeout
	maxOutput      = 64 << 10 // bytes kept of a run's output
	maxErrorText   = 2000     // bytes kept of an Edge error

	// Reasons (error_code) of an outcome.
	reasonOffline           = "device_offline"
	reasonEdgeOutdated      = "edge_outdated"
	reasonServerOutdated    = "server_outdated"
	reasonNotSent           = "request_not_sent"
	reasonEdgeRefused       = "edge_refused"
	reasonTimeout           = "timeout"
	reasonExitNonzero       = "exit_nonzero"
	reasonUnitNotAuthorized = "unit_not_authorized"
	reasonNoAnswer          = "no_answer"
	reasonInterrupted       = "interrupted"
	reasonNotDispatched     = "not_dispatched"
	reasonExecuteDeadline   = "execute_deadline"
)

type executeArgs struct {
	RequestID int64 `json:"request_id"`
}

func (executeArgs) Kind() string { return "action_execute" }

// QuarantineRestored marks approvals that may have been executed after the snapshot and removes their jobs.
// During rollback the new binary runs this against the old schema. Keep it compatible with v0.1.1 and later.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	var count int64
	err := tx.QueryRow(ctx, `WITH affected AS (
		UPDATE action_requests SET status = $1, error_code = $2, finished_at = now()
		WHERE status IN ('approved', 'running') RETURNING id
	), removed AS (
		DELETE FROM jobs j USING affected a WHERE j.kind = $3 AND j.args->>'request_id' = a.id::text
	)
	SELECT count(*) FROM affected`, StatusUnknown, reasonInterrupted, (executeArgs{}).Kind()).Scan(&count)
	return count, err
}

// A retry that finds a running request checks its receipt without running the action again.
//
// Actions on one device run one at a time: an attempt that finds the device busy leaves the
// request approved and comes back after busyRetry, until the request's execute_by passes. The
// attempts allowed cover that whole window.
var executeOpts = &jobs.InsertOpts{MaxAttempts: int(executeWindow/busyRetry) + 10}

const busyRetry = 3 * time.Second

// errDeviceBusy means another action is running on the device; the request was not touched.
var errDeviceBusy = errors.New("another action is running on the device")

var errActionDispatchPending = errors.New("the action request may still be in transit")

type executeWorker struct{ m *Module }

func (w executeWorker) Work(ctx context.Context, job *jobs.Job[executeArgs]) error {
	err := w.m.execute(ctx, job.Args.RequestID)
	if errors.Is(err, errActionDispatchPending) && job.Attempt >= job.MaxAttempts {
		// The queue drops the current job after its last attempt. Keep the receipt check scheduled.
		opts := *executeOpts
		opts.ScheduledAt = w.NextRetryForError(job, err)
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
		defer cancel()
		return w.m.queue.Insert(retryCtx, job.Args, &opts)
	}
	return err
}

// NextRetryForError retries fast only when the device is busy or a dispatch may still be in transit.
// Non-busy transient errors return the zero time so the queue applies exponential backoff.
func (executeWorker) NextRetryForError(_ *jobs.Job[executeArgs], err error) time.Time {
	if errors.Is(err, errDeviceBusy) || errors.Is(err, errActionDispatchPending) {
		return time.Now().Add(busyRetry)
	}
	return time.Time{}
}

type expireArgs struct{}

func (expireArgs) Kind() string { return "action_expire" }

type expireWorker struct{ m *Module }

func (w expireWorker) Work(ctx context.Context, _ *jobs.Job[expireArgs]) error {
	return w.m.expireDue(ctx)
}

// execute runs an approved request at most once. Jobs may repeat, so the run is claimed by moving
// the request from approved to running; a repeat that finds it running only asks for its receipt.
func (m *Module) execute(ctx context.Context, id int64) error {
	req, rawArguments, claimed, interrupted, changed, err := m.claim(ctx, id)
	if err != nil || (!claimed && !interrupted) {
		if err == nil && changed {
			m.notify(ctx, id)
		}
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var o outcome
	switch {
	case interrupted:
		o, err = m.recoverAction(callCtx, req)
		if err != nil {
			return err
		}
	case req.Action == ActionMCPCall:
		result := MCPOutcome{Status: StatusFailed, Code: "no_executor", Text: "外部工具执行器未配置，没有执行"}
		if m.mcp != nil {
			result = m.mcp.ExecuteApproved(callCtx, *req.MCP, rawArguments)
		}
		o = outcome{status: result.Status, errorCode: result.Code, errorText: clean(result.Text, maxErrorText),
			output: clean(result.Output, maxOutput)}
		o.truncated = len(o.output) < len(result.Output)
	default:
		raw, callErr := m.devs.Call(callCtx, req.DeviceID, edgeproto.MethodActionRun,
			edgeproto.ActionRunParams{Action: req.Action, Params: req.Params, Steps: req.Steps, OpID: req.opID})
		var unexpected error
		o, unexpected = classify(raw, callErr)
		if unexpected != nil {
			// Only the code goes into the record; keep the cause in the log.
			m.log.Warn("action run without an answer", "request", id, "error", unexpected)
		}
	}
	cancel()
	// What the run printed is masked before it is stored, so every reader (the approvals page, the
	// notice to the conversation, get_action_status, a report, the MCP note) sees it masked.
	o.output, _ = redact.String(o.output)
	o.errorText, _ = redact.String(o.errorText)

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	written, err := m.record(writeCtx, id, o)
	if err == nil && written {
		m.notify(ctx, id)
	}
	return err
}

func (m *Module) recoverAction(ctx context.Context, req Request) (outcome, error) {
	raw, err := m.devs.Call(ctx, req.DeviceID, edgeproto.MethodActionOp, edgeproto.ActionOpParams{OpID: req.opID})
	var receipt edgeproto.ActionOpResult
	if err == nil && json.Unmarshal(raw, &receipt) == nil {
		switch {
		case receipt.State == edgeproto.ActionOpFinished && receipt.Result != nil:
			return classifyActionResult(*receipt.Result), nil
		case receipt.State == edgeproto.ActionOpNotSeen && req.StartedAt != nil:
			if !req.dispatchWindowElapsed {
				return outcome{}, errActionDispatchPending
			}
			return outcome{status: StatusFailed, errorCode: reasonNotDispatched}, nil
		}
	}
	return outcome{status: StatusUnknown, errorCode: reasonInterrupted}, nil
}

// claim decides, under the request's row lock, what this attempt does. An approved request still
// inside its window is moved to running and claimed is true: the caller executes it with the
// external arguments read in the same transaction for an MCP call.
// One past its window expires. A running Edge action is resolved outside the transaction.
// A running MCP call is recorded as unknown in the transaction as before.
func (m *Module) claim(ctx context.Context, id int64) (Request, json.RawMessage, bool, bool, bool, error) {
	var req Request
	var rawArguments json.RawMessage
	var claimed, interrupted, changed bool
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		req, err = getRequest(ctx, tx, id, true)
		if errors.Is(err, errNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if req.Source == SourceChangeRun {
			// Claimed and recorded by package changerun (ClaimChangeStep, FinishChangeStep) only.
			return nil
		}
		if req.Action != ActionMCPCall && (req.Status == StatusApproved || req.Status == StatusRunning) {
			// Use the clock that set started_at, and measure before the Edge can observe not_seen.
			if err := tx.QueryRow(ctx, `SELECT op_id,
				coalesce(clock_timestamp() - started_at > make_interval(secs => $2), false)
				FROM action_requests WHERE id = $1`, id, dispatchWindow.Seconds()).
				Scan(&req.opID, &req.dispatchWindowElapsed); err != nil {
				return fmt.Errorf("read action operation id: %w", err)
			}
		}
		switch req.Status {
		case StatusApproved:
			var inTime bool
			if err := tx.QueryRow(ctx, `SELECT coalesce($1::timestamptz > now(), FALSE)`, req.ExecuteBy).Scan(&inTime); err != nil {
				return fmt.Errorf("check execute deadline: %w", err)
			}
			if !inTime { // also when execute_by is NULL
				if _, err := tx.Exec(ctx, `UPDATE action_requests SET status = 'expired', error_code = $2, finished_at = now() WHERE id = $1`,
					id, reasonExecuteDeadline); err != nil {
					return fmt.Errorf("expire action request: %w", err)
				}
				changed = true
				return auth.AuditDetailIn(ctx, tx, actorSystem, "action.expire", target(id),
					auditDetail(req, map[string]any{"reason": reasonExecuteDeadline, "requested_by": req.RequestedBy, "approved_by": req.DecidedBy}))
			}
			if req.Action == ActionMCPCall {
				if err := tx.QueryRow(ctx, `SELECT external_arguments FROM action_requests WHERE id = $1`, id).Scan(&rawArguments); err != nil {
					return fmt.Errorf("read approved mcp arguments: %w", err)
				}
			} else {
				// One action at a time per device. The lock makes "nothing is running there" and the
				// claim one step, so two requests for a device cannot both pass the check.
				// (Two statements: the second must see what was committed while the first waited.)
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('picus.action.device', $1))`, req.DeviceID); err != nil {
					return fmt.Errorf("lock device: %w", err)
				}
				var busy bool
				if err := tx.QueryRow(ctx,
					// A terminal window stays approved while it is open, so it never holds the device.
					`SELECT EXISTS (SELECT 1 FROM action_requests WHERE device_id = $1 AND status = 'running'
					 UNION ALL SELECT 1 FROM change_run_steps WHERE device_id = $1 AND phase = 'change'
					 AND status IN ('dispatched', 'unknown'))`, req.DeviceID).Scan(&busy); err != nil {
					return fmt.Errorf("check device is free: %w", err)
				}
				if busy {
					return errDeviceBusy
				}
			}
			// For an Edge dispatch, measure the window from after the device lock was acquired.
			if _, err := tx.Exec(ctx, `UPDATE action_requests SET status = 'running',
				started_at = CASE WHEN action = $2 THEN now() ELSE clock_timestamp() END WHERE id = $1`, id, ActionMCPCall); err != nil {
				return fmt.Errorf("claim action request: %w", err)
			}
			claimed = true
			return auth.AuditDetailIn(ctx, tx, actorSystem, "action.dispatch", target(id),
				auditDetail(req, map[string]any{"requested_by": req.RequestedBy, "approved_by": req.DecidedBy}))
		case StatusRunning:
			if req.Action != ActionMCPCall {
				interrupted = true
				return nil
			}
			changed, err = recordIn(ctx, tx, id, outcome{status: StatusUnknown, errorCode: reasonInterrupted})
			return err
		}
		return nil
	})
	return req, rawArguments, claimed, interrupted, changed, err
}

// record writes the outcome and its audit record together.
func (m *Module) record(ctx context.Context, id int64, o outcome) (bool, error) {
	var written bool
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		written, err = recordIn(ctx, tx, id, o)
		return err
	})
	return written, err
}

func recordIn(ctx context.Context, tx pgx.Tx, id int64, o outcome) (bool, error) {
	written, detail, err := finish(ctx, tx, id, o)
	if err != nil || !written {
		return false, err
	}
	return true, auth.AuditDetailIn(ctx, tx, actorSystem, "action.result", target(id), detail)
}

// notify tells the result hook (OnResult) of a request that came to an end, reading the committed
// outcome even when the attempt's context has ended. A terminal window is not told of.
func (m *Module) notify(ctx context.Context, id int64) {
	if m.onResult == nil && m.onChangeEnded == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	req, err := getRequest(ctx, m.pool, id, false)
	if err != nil || req.Action == ActionTerminal {
		return
	}
	if req.Source == SourceChangeRun {
		if m.onChangeEnded != nil {
			switch req.Status {
			case StatusRejected, StatusExpired, StatusCancelled:
				m.onChangeEnded(ctx, req)
			}
		}
		return
	}
	if m.onResult == nil {
		return
	}
	switch req.Status {
	case StatusSucceeded, StatusFailed, StatusUnknown, StatusExpired, StatusRejected, StatusCancelled:
		m.onResult(ctx, req)
	}
}

// classify turns the Edge's answer into an outcome. A run is failed only when it is known not to
// have happened or the Edge said how it ended; when the answer is missing it may have run, so the
// outcome is unknown. unexpected is the error behind an unknown outcome, for the log.
func classify(raw json.RawMessage, callErr error) (o outcome, unexpected error) {
	var edgeErr *devices.EdgeError
	switch {
	case errors.Is(callErr, devices.ErrNotConnected):
		return outcome{status: StatusFailed, errorCode: reasonOffline}, nil
	case errors.Is(callErr, devices.ErrEdgeOutdated):
		return outcome{status: StatusFailed, errorCode: reasonEdgeOutdated, errorText: reasonText[reasonEdgeOutdated]}, nil
	case errors.Is(callErr, devices.ErrServerOutdated):
		return outcome{status: StatusFailed, errorCode: reasonServerOutdated, errorText: reasonText[reasonServerOutdated]}, nil
	case errors.Is(callErr, devices.ErrRequestNotSent):
		return outcome{status: StatusFailed, errorCode: reasonNotSent, errorText: reasonText[reasonNotSent]}, nil
	case errors.As(callErr, &edgeErr):
		return outcome{status: StatusFailed, errorCode: reasonEdgeRefused, errorText: clean(edgeErr.Message, maxErrorText)}, nil
	case callErr != nil:
		return outcome{status: StatusUnknown, errorCode: reasonNoAnswer}, callErr
	}
	var res edgeproto.ActionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return outcome{status: StatusUnknown, errorCode: reasonNoAnswer}, fmt.Errorf("parse the answer: %w", err)
	}
	return classifyActionResult(res), nil
}

func classifyActionResult(res edgeproto.ActionResult) outcome {
	switch res.Reason {
	case edgeproto.ActionReasonOpInterrupted:
		return outcome{status: StatusUnknown, errorCode: res.Reason}
	case edgeproto.ActionReasonOpConflict, edgeproto.ActionReasonOpLedgerUnavailable:
		return outcome{status: StatusFailed, errorCode: res.Reason}
	}
	o := outcome{exitCode: &res.ExitCode, output: clean(res.Output, maxOutput), truncated: res.Truncated, replayed: res.Replayed}
	if len(o.output) < len(res.Output) {
		o.truncated = true
	}
	switch {
	case res.TimedOut:
		o.status, o.errorCode = StatusFailed, reasonTimeout
	case res.ExitCode != 0 && res.Reason == edgeproto.ActionReasonUnitNotAuthorized:
		o.status, o.errorCode = StatusFailed, reasonUnitNotAuthorized
	case res.ExitCode != 0:
		o.status, o.errorCode = StatusFailed, reasonExitNonzero
	default:
		o.status = StatusSucceeded
	}
	return o
}

// clean makes text storable: valid UTF-8 without NUL bytes, at most limit bytes, not splitting a character.
func clean(s string, limit int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	// The input was valid, so a RuneError of width 1 at the end can only be a character cut short.
	for i := 0; i < utf8.UTFMax-1 && len(s) > 0; i++ {
		if r, size := utf8.DecodeLastRuneInString(s); r != utf8.RuneError || size != 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

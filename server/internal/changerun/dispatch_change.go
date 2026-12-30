package changerun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/redact"
)

// dispatch sends one approved write step to its Edge, at most once.
//
// Transaction 1 (re-check and claim), under the run and step row locks:
//
//	run running/rolling_back and not expired; step approved; its request (or the run's group
//	request for a groupable step) approved and execute_by in the future, bound to this run,
//	device, action and params digest (ReasonBindingMismatch); the revision's digest still the run's
//	(changeskill.ReadRevisionDigest, ReasonDigestChanged); the device's reported scope still allows
//	the action (ReasonNotAllowed); actions.ClaimChangeStep (device busy -> requeue in 3s without
//	change; ErrTerminalOpen -> step refused ReasonTerminalOpen, run paused; expired ->
//	ReasonApprovalExpired, paused). Then step dispatched, op_id = newOpID() (unless the step has
//	one: a repeated job finding it dispatched goes to the unknown path below), dispatched_at.
//	Commit before calling the Edge.
//
// The call: change.run with ChangeRunParams{OpID, RunID, StepID, Attempt, Action, Params, Steps:
// actioncatalog.ChangeSteps, Expect from BindRuntime, NotAfter = request execute_by,
// BackupRetentionDays}. Bounded by edgeCallTimeout.
//
// Transaction 2 (record), whatever ctx says (context.WithoutCancel, 10s):
//
//	answer succeeded            -> step succeeded, receipt/pre/post/backup/already_at; FinishChangeStep
//	                               succeeded; advance.
//	answer refused, or an Edge
//	error code before writing   -> step refused (ReasonEdgeRefused, Detail the code); run paused;
//	                               eligibility kept (nothing was written).
//	answer failed               -> step failed; run failed (ReasonStepFailed); ResetEligibility.
//	no answer (timeout, tunnel
//	dropped, ErrNotConnected after
//	sending)                    -> step unknown, run unknown (ReasonNoAnswer); ResetEligibility;
//	                               nothing else is dispatched to any host of the run (advance step 1),
//	                               and no other run may write to this device (advance step 3).
//	devices.ErrNotConnected / ErrRequestNotSent before sending -> refused (nothing sent).
//
// A dispatch job that finds its step already dispatched (the process died between the two
// transactions) asks change.op once: a finished entry records it as above; in_progress requeues;
// unknown or not_seen -> step unknown (not_seen means it never started: still unknown until a
// person resolves it, since the call may yet arrive - the Edge refuses it then: approval_expired).
func (m *Module) dispatch(ctx context.Context, stepID int64) error {
	// Load devices before opening the FOR UPDATE transaction to avoid nested pool acquisition.
	hosts, hostsErr := m.preloadDevices(ctx)
	var step StepRecord
	var request edgeproto.ChangeRunParams
	recovering := false
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var runID int64
		if err := tx.QueryRow(ctx, `SELECT run_id FROM change_run_steps WHERE id=$1`, stepID).Scan(&runID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		run, err := loadRun(ctx, tx, runID, true)
		if err != nil {
			return err
		}
		for _, s := range run.Steps {
			if s.ID == stepID {
				step = s
				break
			}
		}
		if step.Action == "" {
			return nil
		}
		if step.Status == StepDispatched {
			recovering = true
			return nil
		}
		if step.Status != StepApproved || (run.Status != RunRunning && run.Status != RunRollingBack) ||
			changesInFlight(run) {
			return nil
		}
		direction := DirectionForward
		if run.Status == RunRollingBack {
			direction = DirectionRollback
		}
		for _, s := range currentSteps(run, direction) {
			if s.Status == StepSucceeded || s.Status == StepSkipped {
				continue
			}
			if s.ID != step.ID {
				return nil
			}
			break
		}
		if step.Direction != direction {
			return nil
		}
		now := m.now()
		if !now.Before(run.executionDeadline()) {
			return expireRun(ctx, tx, run)
		}
		if step.Direction == DirectionRollback && step.Action == "config.restore" {
			_, backup := rollbackRestoreSource(run, step)
			if reason := restorePointReason(backup, now); reason != "" {
				return stopRollback(ctx, tx, run, step, reason, "")
			}
		}
		if step.RequestID == nil || step.ParamsDigest == "" || step.ParamsDigest != ParamsDigest(step.Action, step.Params) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		approval, err := readChangeApproval(ctx, tx, *step.RequestID)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if err != nil {
			return err
		}
		group := approval.Action == actions.ActionChangeGroup
		bound := stepBound(run, step, approval)
		if group {
			bound = groupBound(run, step, approval) && stepMatchesPlan(run, step)
		}
		if !bound || approval.DecidedByID == nil || *approval.DecidedByID == run.RequestedID || *approval.DecidedByID == run.delegate.ID {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if approval.Status == actions.StatusCancelled || approval.Status == actions.StatusRejected {
			reason := ReasonApprovalCancelled
			if approval.Status == actions.StatusRejected {
				reason = ReasonRejected
			}
			return refuseStep(ctx, tx, run, step, StepCancelled, reason, "")
		}
		if approval.Status == actions.StatusExpired || approval.Status == actions.StatusApproved && !approvalInTime(run, approval, m.now()) {
			if approval.Status == actions.StatusApproved {
				if err := expireApproval(ctx, tx, approval); err != nil {
					return err
				}
			}
			return refuseStep(ctx, tx, run, step, StepExpired, ReasonApprovalExpired, "")
		}
		if approval.Status != actions.StatusApproved {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if group {
			eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
			if err != nil {
				return err
			}
			if !eligibility.Eligible {
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonApprovalCancelled, ReasonNotEligible)
			}
		}
		digest, _, err := changeskill.ReadRevisionDigest(ctx, tx, run.RevisionID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if digest != run.Digest || PlanDigest(run.Plan) != run.PlanDigest {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonDigestChanged, "")
		}
		if hostsErr != nil {
			return hostsErr
		}
		if detail, ok := checkDispatchDevice(hosts, run, step); !ok {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, detail)
		}
		commands, err := actioncatalog.ChangeSteps(step.Action, step.Params)
		if err != nil || !group && !reflect.DeepEqual(commands, approval.Steps) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		var expect edgeproto.ChangeExpect
		if len(step.Pre) == 0 || json.Unmarshal(step.Pre, &expect) != nil {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, ReasonPrecheckStale)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('picus.action.device',$1))`, step.DeviceID); err != nil {
			return err
		}
		busy, err := activeElsewhere(ctx, tx, run.ID, step.DeviceID)
		if err != nil {
			return err
		}
		if busy {
			return m.retryDispatch(ctx, tx, step, 3*time.Second)
		}
		if group {
			var terminal bool
			if err := tx.QueryRow(ctx, `SELECT COALESCE(bool_or(status='running'),FALSE),
				COALESCE(bool_or(action=$2 AND status='approved' AND execute_by>clock_timestamp()),FALSE)
				FROM action_requests WHERE device_id=$1`, step.DeviceID, actions.ActionTerminal).Scan(&busy, &terminal); err != nil {
				return err
			}
			if terminal {
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonTerminalOpen, "")
			}
			if busy {
				return m.retryDispatch(ctx, tx, step, 3*time.Second)
			}
		} else {
			_, err := actions.ClaimChangeStep(ctx, tx, approval.ID)
			var refusal *actions.Error
			switch {
			case actions.IsChangeDeviceBusy(err):
				return m.retryDispatch(ctx, tx, step, 3*time.Second)
			case errors.Is(err, actions.ErrTerminalOpen):
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonTerminalOpen, "")
			case errors.As(err, &refusal) && refusal.Code == "expired":
				return refuseStep(ctx, tx, run, step, StepExpired, ReasonApprovalExpired, "")
			case err != nil:
				return err
			}
		}
		if step.Direction == DirectionRollback && !slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
			return s.Direction == DirectionRollback && s.Action != "" && s.DispatchedAt != nil
		}) {
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, "rollback"); err != nil {
				return err
			}
		}
		if step.OpID == "" {
			step.OpID = m.newOpID()
		}
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET op_id=$2, dispatched_at=clock_timestamp() WHERE id=$1`, step.ID, step.OpID); err != nil {
			return err
		}
		if err := setStepStatus(ctx, tx, step, StepDispatched, "", "system", ""); err != nil {
			return err
		}
		request = edgeproto.ChangeRunParams{OpID: step.OpID, RunID: run.ID, StepID: step.ID, Attempt: step.Attempt,
			Action: step.Action, Params: step.Params, Steps: commands, Expect: expect,
			NotAfter: approvalDeadline(run, approval), BackupRetentionDays: m.opts.BackupRetentionDays}
		return nil
	})
	if err != nil || !recovering && request.OpID == "" {
		return err
	}
	var status, reason, detail string
	var receipt *edgeproto.ChangeReceipt
	if recovering {
		ledger, callErr := m.readOp(ctx, step)
		status, reason = StepUnknown, ReasonNoAnswer
		if callErr == nil {
			switch ledger.Status {
			case edgeproto.ChangeInProgress:
				return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return m.retryDispatch(ctx, tx, step, 10*time.Second) })
			case edgeproto.ChangeSucceeded, edgeproto.ChangeFailed, edgeproto.ChangeRefused:
				status, reason, detail = changeReceiptOutcome(ledger)
				receipt = ledger
			case edgeproto.ChangeUnknown:
				receipt = ledger
			}
		}
	} else {
		callCtx, cancel := context.WithTimeout(ctx, edgeCallTimeout)
		var raw json.RawMessage
		var callErr error
		if !m.now().Before(request.NotAfter) {
			callErr = &devices.EdgeError{Message: ReasonApprovalExpired}
		} else {
			raw, callErr = m.devs.Call(callCtx, step.DeviceID, edgeproto.MethodChangeRun, request)
		}
		cancel()
		status, reason, detail, receipt = classifyChangeForOp(step.OpID, raw, callErr)
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return m.recordDispatch(recordCtx, step, receipt, status, reason, detail)
}

func (m *Module) preloadDevices(ctx context.Context) ([]devices.Device, error) {
	if m.devs == nil {
		return nil, nil
	}
	return m.devs.Devices(ctx)
}

func checkDispatchDevice(hosts []devices.Device, run Run, step StepRecord) (string, bool) {
	i := slices.IndexFunc(hosts, func(d devices.Device) bool { return d.ID == step.DeviceID })
	if i < 0 {
		return ReasonDeviceMissing, false
	}
	d := hosts[i]
	if detail := deviceChangeReason(d); detail != "" {
		return detail, false
	}
	if detail := d.Facts.Scope.Check(step.Action, step.Params); detail != "" {
		return detail, false
	}
	scopeDigest := devicePlanScope(run, d)
	if !slices.ContainsFunc(run.Plan.Roles, func(role RoleBinding) bool {
		return role.Role == step.Role && slices.ContainsFunc(role.Devices, func(bound BoundDevice) bool {
			return bound.ID == step.DeviceID && bound.ScopeDigest == scopeDigest
		})
	}) {
		return ReasonBindingMismatch, false
	}
	return "", true
}

// classifyChange turns the Edge's answer into the step outcome (status, reason, detail).
func classifyChange(raw []byte, callErr error) (status, reason, detail string, receipt *edgeproto.ChangeReceipt) {
	var refusal *devices.EdgeError
	switch {
	case errors.Is(callErr, devices.ErrNotConnected):
		return StepRefused, ReasonEdgeRefused, ReasonDeviceOffline, nil
	case errors.Is(callErr, devices.ErrEdgeOutdated), errors.Is(callErr, devices.ErrServerOutdated):
		return StepRefused, ReasonEdgeRefused, ReasonEdgeOutdated, nil
	case errors.Is(callErr, devices.ErrRequestNotSent):
		return StepRefused, ReasonEdgeRefused, "request_not_sent", nil
	case errors.As(callErr, &refusal):
		return StepRefused, ReasonEdgeRefused, cmp.Or(refusal.Message, refusal.Code), nil
	case callErr != nil:
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt == nil || !changeOpIDPattern.MatchString(receipt.OpID) {
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	status, reason, detail = changeReceiptOutcome(receipt)
	return status, reason, detail, receipt
}

var changeOpIDPattern = regexp.MustCompile(edgeproto.OpIDPattern)

func classifyChangeForOp(opID string, raw []byte, callErr error) (string, string, string, *edgeproto.ChangeReceipt) {
	status, reason, detail, receipt := classifyChange(raw, callErr)
	if receipt != nil && receipt.OpID != opID {
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	return status, reason, detail, receipt
}

func changeReceiptOutcome(receipt *edgeproto.ChangeReceipt) (string, string, string) {
	switch receipt.Status {
	case edgeproto.ChangeSucceeded:
		if receipt.Result.ExitCode == 0 && !receipt.Result.TimedOut {
			return StepSucceeded, "", ""
		}
	case edgeproto.ChangeFailed:
		return StepFailed, ReasonStepFailed, receipt.Reason
	case edgeproto.ChangeRefused:
		return StepRefused, ReasonEdgeRefused, receipt.Reason
	}
	return StepUnknown, ReasonNoAnswer, ""
}

func readChangeApproval(ctx context.Context, tx pgx.Tx, id int64) (actions.Request, error) {
	var req actions.Request
	err := tx.QueryRow(ctx, `SELECT id, source, origin_kind, origin_id, device_id, action, params, steps, status,
		requested_by_id, decided_by_id, execute_by, expires_at, change FROM action_requests WHERE id=$1 FOR UPDATE`, id).Scan(
		&req.ID, &req.Source, &req.OriginKind, &req.OriginID, &req.DeviceID, &req.Action, &req.Params, &req.Steps, &req.Status,
		&req.RequestedByID, &req.DecidedByID, &req.ExecuteBy, &req.ExpiresAt, &req.Change)
	return req, err
}

func groupableStep(step StepRecord) bool {
	action, ok := actioncatalog.Lookup(step.Action)
	return ok && action.SupportsChange() && !action.PerHostAlways() && step.Approval == ApprovalGroupable && step.Direction == DirectionForward
}

func approvalForRun(run Run, req actions.Request) bool {
	return req.Source == actions.SourceChangeRun && req.OriginKind == actions.OriginChangeRun &&
		req.OriginID != nil && *req.OriginID == run.ID && req.RequestedByID != nil && *req.RequestedByID == run.delegate.ID &&
		req.Change != nil && req.Change.RunID == run.ID && req.Change.Digest == run.Digest
}

func stepBound(run Run, step StepRecord, req actions.Request) bool {
	return approvalForRun(run, req) && req.Change.StepID == step.ID && req.Change.Seq == step.Seq &&
		req.Change.Direction == step.Direction && req.Change.Attempt == step.Attempt && req.DeviceID == step.DeviceID &&
		req.Action == step.Action && ParamsDigest(req.Action, req.Params) == step.ParamsDigest
}

func groupBound(run Run, step StepRecord, req actions.Request) bool {
	return run.Mode == ModeGroup && run.GroupRequestID != nil && *run.GroupRequestID == req.ID && groupableStep(step) &&
		step.Attempt == 1 && approvalForRun(run, req) && req.Action == actions.ActionChangeGroup && req.DeviceID == 0 &&
		slices.ContainsFunc(req.Change.Group, func(item actions.ChangeGroupItem) bool {
			return item.StepID == step.ID && item.DeviceID == step.DeviceID && item.Seq == step.Seq && item.Action == step.Action
		})
}

func stepMatchesPlan(run Run, step StepRecord) bool {
	for _, planned := range run.Plan.Steps {
		if planned.Seq == step.Seq {
			return planned.Action == step.Action && planned.DeviceID == step.DeviceID && planned.Approval == ApprovalGroupable &&
				len(planned.Classes) == 0 && maps.Equal(planned.Params, step.Params)
		}
	}
	return false
}

func approvalDeadline(run Run, req actions.Request) time.Time {
	if req.ExecuteBy == nil {
		return time.Time{}
	}
	return earlierTime(run.executionDeadline(), earlierTime(req.ExpiresAt, *req.ExecuteBy))
}

func approvalInTime(run Run, req actions.Request, now time.Time) bool {
	return req.Status == actions.StatusApproved && now.Before(approvalDeadline(run, req))
}

func expireApproval(ctx context.Context, tx pgx.Tx, req actions.Request) error {
	if _, err := tx.Exec(ctx, `UPDATE action_requests SET status='expired', error_code=$2, finished_at=now() WHERE id=$1`,
		req.ID, ReasonApprovalExpired); err != nil {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, "system", "action.expire", "action_request:"+strconv.FormatInt(req.ID, 10),
		map[string]any{"reason": ReasonApprovalExpired, "run_id": req.OriginID})
}

func (m *Module) retryDispatch(ctx context.Context, tx pgx.Tx, step StepRecord, delay time.Duration) error {
	return m.queue.InsertTx(ctx, tx, dispatchArgs{StepID: step.ID}, &jobs.InsertOpts{
		MaxAttempts: dispatchOpts.MaxAttempts, ScheduledAt: m.now().Add(delay),
	})
}

func (m *Module) recordDispatch(ctx context.Context, step StepRecord, receipt *edgeproto.ChangeReceipt, status, reason, detail string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		run, err := loadRun(ctx, tx, step.RunID, true)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(run.Steps, func(s StepRecord) bool { return s.ID == step.ID })
		if i < 0 || run.Steps[i].Status != StepDispatched || run.Steps[i].OpID != step.OpID {
			return nil
		}
		step = run.Steps[i]
		if status == StepSucceeded && !satisfiesWrite(run, step, receipt) {
			status, reason = StepFailed, ReasonVerifyFailed
		}
		if err := storeChangeResult(ctx, tx, step, receipt, status, reason, detail, "", ""); err != nil {
			return err
		}
		runStatus := ""
		if run.Status == RunCancelled {
			runStatus = RunCancelled
		}
		switch status {
		case StepUnknown:
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
			if runStatus == RunCancelled {
				reason = ReasonApprovalCancelled
			}
			runStatus = RunUnknown
		case StepFailed:
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
			if runStatus == "" {
				runStatus = failedDirection(step)
			}
		case StepRefused:
			if runStatus == "" {
				if step.Direction == DirectionRollback {
					if manual := rollbackRefusalReason(detail); manual != "" {
						return stopRollback(ctx, tx, run, step, manual, detail)
					}
				}
				runStatus = RunPaused
			}
		}
		if runStatus != "" {
			return setRunStatus(ctx, tx, run.ID, runStatus, reason, "system", terminalRun(runStatus))
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	})
}

func rollbackRefusalReason(detail string) string {
	switch refusal := precheckReason(detail, ReasonEdgeRefused); refusal {
	case ReasonConfigBaseline, ReasonSourceVersion:
		return ReasonExternalChange
	case ReasonBackupMissing, ReasonBackupExpired, ReasonBackupMismatch:
		return refusal
	case ReasonArtifact:
		return ReasonRollbackManual
	}
	return ""
}

func satisfiesWrite(run Run, step StepRecord, receipt *edgeproto.ChangeReceipt) bool {
	if receipt == nil || receipt.OpID != step.OpID {
		return false
	}
	switch step.Action {
	case "package.switch_version":
		return receipt.After != nil && edgeproto.VersionMatches(receipt.After.InstalledVersion, step.Params["to_version"])
	case "config.backup":
		return receipt.Backup != nil && actioncatalog.BackupIDPattern.MatchString(receipt.Backup.ID) &&
			receipt.Backup.Root == step.Params["root"] && len(receipt.Backup.Files) != 0 &&
			receipt.Backup.ExpiresAt.After(receipt.Backup.CreatedAt)
	case "config.apply":
		return receipt.After != nil && receipt.After.Config[configPath(step)] != ""
	case "config.restore":
		if receipt.After == nil {
			return false
		}
		for _, s := range slices.Backward(run.Steps) {
			if s.Direction != DirectionForward || s.Action != "config.apply" || s.DeviceID != step.DeviceID ||
				s.PlanStep != step.PlanStep || s.Params["backup_id"] != step.Params["backup_id"] {
				continue
			}
			if point := rollbackBackup(run, s, step.Params["backup_id"]); point != nil && len(point.Files) != 0 {
				return !slices.ContainsFunc(point.Files, func(file edgeproto.BackupFile) bool {
					return file.SHA256 == "" || receipt.After.Config[file.Path] != file.SHA256
				})
			}
		}
		return false
	case "service.reload", "service.restart":
		return receipt.After != nil && receipt.After.UnitActive == "active"
	}
	return true
}

func storeChangeResult(ctx context.Context, tx pgx.Tx, step StepRecord, receipt *edgeproto.ChangeReceipt, status, reason, detail, resolver, resolution string) error {
	var pre, post *edgeproto.ChangeState
	var backup *edgeproto.BackupReceipt
	alreadyAt := false
	outcome := actions.ChangeStepOutcome{Status: actions.StatusFailed, ErrorCode: reason}
	if receipt != nil {
		receipt.Result.Output, receipt.Result.Truncated = cleanChangeOutput(receipt.Result.Output, 32<<10, receipt.Result.Truncated)
		pre, post, backup, alreadyAt = receipt.Before, receipt.After, receipt.Backup, receipt.AlreadyAt
		if receipt.Status == edgeproto.ChangeSucceeded || receipt.Status == edgeproto.ChangeFailed {
			outcome.ExitCode = &receipt.Result.ExitCode
		}
		outcome.Output, outcome.Truncated = receipt.Result.Output, receipt.Result.Truncated
	}
	detail, _ = cleanChangeOutput(detail, 300, false)
	outcome.ErrorText = detail
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET pre=COALESCE($2,pre), post=$3,
		receipt=$4, backup=$5, already_at=$6, resolved_by=$7, resolution=$8 WHERE id=$1`, step.ID, pre, post,
		receipt, backup, alreadyAt, resolver, resolution); err != nil {
		return err
	}
	actor := cmp.Or(resolver, "system")
	if err := setStepStatus(ctx, tx, step, status, reason, actor, detail); err != nil {
		return err
	}
	if step.RequestID == nil {
		return ErrState
	}
	var group bool
	if err := tx.QueryRow(ctx, `SELECT action=$2 FROM action_requests WHERE id=$1`, *step.RequestID, actions.ActionChangeGroup).Scan(&group); err != nil {
		return err
	}
	if group {
		return nil
	}
	switch status {
	case StepSucceeded:
		outcome.Status = actions.StatusSucceeded
	case StepUnknown:
		outcome.Status = actions.StatusUnknown
	}
	return actions.FinishChangeStep(ctx, tx, *step.RequestID, outcome, resolver)
}

func cleanChangeOutput(s string, maxBytes int, truncated bool) (string, bool) {
	s = strings.ReplaceAll(s, "\x00", "")
	s, _ = redact.String(s)
	if len(s) > maxBytes {
		s, truncated = s[:maxBytes], true
	}
	return strings.ToValidUTF8(s, ""), truncated
}

// sweep expires runs past their deadline.
func (m *Module) sweep(ctx context.Context, now time.Time) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id FROM change_runs r
			WHERE COALESCE(r.rollback_expires_at, r.expires_at) <= $1 AND r.finished_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM change_run_steps s WHERE s.run_id=r.id AND s.action<>'' AND s.status IN ('dispatched','unknown'))
			ORDER BY r.id LIMIT 500 FOR UPDATE SKIP LOCKED`, now)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			run, err := loadRun(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if err := expireRun(ctx, tx, run); err != nil {
				return err
			}
		}
		return nil
	})
}

func expireRun(ctx context.Context, tx pgx.Tx, run Run) error {
	if err := closePending(ctx, tx, run, "system", StepSkipped, ReasonRunExpired); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, RunExpired, ReasonRunExpired, "system", true)
}

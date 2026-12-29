package changerun

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

// advance moves a running run forward from its persisted state, under the run's row lock. It does
// at most one thing per call and queues the next call when that thing finished synchronously:
//
//  1. run not running/rolling_back, or past its execution deadline (-> expired, steps skipped, pending
//     requests withdrawn), or any step dispatched/unknown/approved-in-flight -> nothing.
//  2. next step = the lowest seq (of the current direction) not succeeded/skipped whose DependsOn
//     all succeeded. None left -> finish (succeeded / rolled_back) + CountSuccess or nothing.
//  3. its device has another change run's dispatched or unknown step -> wait (requeue in 10s).
//  4. phase observe: not started -> mark dispatched with the start time; elapsed -> succeeded.
//     During the window the canary's verify probes are re-run once at the end; failing -> failed.
//  5. probe steps (precheck/version_check/verify): run the probes now (change.precheck probes
//     only), record pre/post, succeeded or failed (ReasonProbeFailed / ReasonVerifyFailed; a
//     failed verify after a write resets eligibility and stops: RunFailed).
//  6. write step waiting: host precheck older than PrecheckMaxAge -> queue a one-host precheck and
//     return. BindRuntime (reason -> paused with it). Group mode and ApprovalGroupable -> status
//     approved with request_id = the group request (no own request), queue dispatch. Otherwise
//     FileChangeStep (requester = run's requester, ExpiresAt = min(now+StepApprovalTTL,
//     execution deadline, also capped by the restore point's expiry for config.restore), View with
//     precheck facts, classes and the rollback line), status
//     awaiting_approval. Rollback direction: always FileChangeStep.
//
// Every status change is audited ("change_run.step" {step, seq, device, status, reason}) in tx.
func (m *Module) advance(ctx context.Context, tx pgx.Tx, runID int64) error {
	run, err := loadRun(ctx, tx, runID, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.Status != RunRunning && run.Status != RunRollingBack {
		return nil
	}
	if changesInFlight(run) {
		return nil
	}
	now := m.now()
	if !now.Before(run.executionDeadline()) {
		return expireRun(ctx, tx, run)
	}
	direction := DirectionForward
	if run.Status == RunRollingBack {
		direction = DirectionRollback
	}
	steps := currentSteps(run, direction)
	if direction == DirectionRollback && !slices.ContainsFunc(steps, func(s StepRecord) bool {
		return s.Status == StepSucceeded || s.Status == StepSkipped || s.Status == StepAwaitingApproval || s.Status == StepApproved
	}) {
		// Every rollback host must be known safe before any host receives its first approval.
		var toSkip []StepRecord
		for _, s := range steps {
			if s.Action == "" {
				continue
			}
			pre := hostCheck(run, s.DeviceID)
			if pre.At.IsZero() {
				return nil
			}
			p, err := plannedStep(ctx, tx, run, s)
			if err != nil {
				return err
			}
			skip, _, reason := checkRollbackStep(run, s, p, pre, now)
			if reason != "" {
				return stopRollback(ctx, tx, run, s, reason, "")
			}
			if skip {
				toSkip = append(toSkip, s)
			}
		}
		for _, s := range toSkip {
			if err := setStepStatus(ctx, tx, s, StepSkipped, "", "system", "already_restored"); err != nil {
				return err
			}
		}
		if len(toSkip) > 0 {
			return m.queueAdvance(ctx, tx, run.ID, time.Time{})
		}
	}
	complete := make(map[int]bool)
	for _, step := range steps {
		if step.Status == StepSucceeded || step.Status == StepSkipped {
			complete[step.Seq] = true
			continue
		}
		if step.Status != StepWaiting && !(step.Phase == PhaseObserve && step.Status == StepDispatched) {
			return nil
		}
		p, err := plannedStep(ctx, tx, run, step)
		if err != nil {
			return err
		}
		for _, dependency := range p.DependsOn {
			if !complete[dependency] {
				return nil
			}
		}
		if step.DeviceID != 0 {
			busy, err := activeElsewhere(ctx, tx, run.ID, step.DeviceID)
			if err != nil {
				return err
			}
			if busy {
				return m.queueAdvance(ctx, tx, run.ID, m.now().Add(10*time.Second))
			}
		}
		switch {
		case step.Phase == PhaseObserve:
			return m.observe(ctx, tx, run, step)
		case step.Action == "":
			findings, ok := m.evalProbes(ctx, run, p)
			return m.recordProbe(ctx, tx, run, step, findings, ok)
		default:
			return m.fileStep(ctx, tx, run, step, p)
		}
	}
	status := RunSucceeded
	if direction == DirectionRollback {
		status = RunRolledBack
	}
	if err := setRunStatus(ctx, tx, run.ID, status, "", "system", true); err != nil {
		return err
	}
	if run.GroupRequestID != nil {
		if err := actions.EndChangeGroup(ctx, tx, *run.GroupRequestID, "system", status); err != nil {
			return err
		}
	}
	if status == RunSucceeded {
		run.Status = status
		_, err := CountSuccess(ctx, tx, run)
		return err
	}
	return nil
}

func plannedStep(ctx context.Context, tx pgx.Tx, run Run, record StepRecord) (PlannedStep, error) {
	if record.Direction == DirectionForward {
		for _, step := range run.Plan.Steps {
			if step.Seq == record.Seq {
				return step, nil
			}
		}
		return PlannedStep{}, ErrState
	}
	step := PlannedStep{Seq: record.Seq, PlanStep: record.PlanStep, Role: record.Role, DeviceID: record.DeviceID,
		Device: record.DeviceName, Phase: record.Phase, Action: record.Action, Params: maps.Clone(record.Params), Approval: record.Approval}
	if a, ok := actioncatalog.Lookup(step.Action); ok {
		step.Classes = a.Classes
	}
	if step.Action == "config.restore" && step.Params["file"] == "" {
		for _, s := range slices.Backward(run.Steps) {
			if s.Direction == DirectionForward && s.Action == "config.apply" && s.DeviceID == step.DeviceID &&
				s.PlanStep == step.PlanStep && s.Params["backup_id"] == step.Params["backup_id"] && s.Receipt != nil &&
				s.Receipt.After != nil && s.Receipt.After.Config[configPath(s)] == step.Params["expect"] {
				step.Params["file"] = s.Params["file"]
				break
			}
		}
	}
	err := tx.QueryRow(ctx, `SELECT probes FROM change_run_steps WHERE id=$1`, record.ID).Scan(&step.Probes)
	return step, err
}

func changesInFlight(run Run) bool {
	return slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
		return s.Action != "" && (s.Status == StepDispatched || s.Status == StepUnknown)
	})
}

func activeElsewhere(ctx context.Context, tx pgx.Tx, runID, deviceID int64) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM change_run_steps
		WHERE run_id <> $1 AND device_id=$2 AND phase='change' AND status IN ('dispatched','unknown'))`, runID, deviceID).Scan(&busy)
	return busy, err
}

func (m *Module) queueAdvance(ctx context.Context, tx pgx.Tx, id int64, when time.Time) error {
	return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, &jobs.InsertOpts{ScheduledAt: when})
}

func (m *Module) observe(ctx context.Context, tx pgx.Tx, run Run, step StepRecord) error {
	now := m.now()
	if step.DispatchedAt == nil {
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET status='dispatched', dispatched_at=$2 WHERE id=$1`, step.ID, now); err != nil {
			return err
		}
		if err := auditStep(ctx, tx, step, StepDispatched, "", "system", ""); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, now.Add(time.Duration(run.Plan.ObserveSeconds)*time.Second))
	}
	end := step.DispatchedAt.Add(time.Duration(run.Plan.ObserveSeconds) * time.Second)
	if now.Before(end) {
		return m.queueAdvance(ctx, tx, run.ID, end)
	}
	var findings []ProbeFinding
	ok := true
	for _, p := range run.Plan.Steps {
		if p.Seq >= step.Seq || p.Role != step.Role || p.Phase != changeskill.PhaseVerify {
			continue
		}
		result, passed := m.evalProbes(ctx, run, p)
		findings = append(findings, result...)
		ok = ok && passed
		if !ok {
			break
		}
	}
	return m.recordProbe(ctx, tx, run, step, findings, ok)
}

func (m *Module) recordProbe(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, findings []ProbeFinding, ok bool) error {
	column := "pre"
	if step.Phase == PhaseObserve || step.Phase == changeskill.PhaseVerify {
		column = "post"
	}
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET `+column+`=$2 WHERE id=$1`, step.ID, findings); err != nil {
		return err
	}
	if ok {
		if err := setStepStatus(ctx, tx, step, StepSucceeded, "", "system", ""); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	}
	reason := ReasonProbeFailed
	if column == "post" {
		reason = ReasonVerifyFailed
		if hasWritten(run) {
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
		}
	}
	if err := setStepStatus(ctx, tx, step, StepFailed, reason, "system", ""); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, failedDirection(step), reason, "system", true)
}

func (m *Module) fileStep(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, p PlannedStep) error {
	pre := hostCheck(run, step.DeviceID)
	now := m.now()
	if pre.At.IsZero() || now.Sub(pre.At) > m.opts.PrecheckMaxAge {
		return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: run.ID, DeviceID: step.DeviceID}, nil)
	}
	if !pre.OK {
		detail := ""
		if len(pre.Reasons) > 0 {
			detail = pre.Reasons[0].Reason
		}
		if step.Direction == DirectionRollback {
			return stopRollback(ctx, tx, run, step, rollbackReason(pre), detail)
		}
		return refuseStep(ctx, tx, run, step, StepRefused, ReasonPrecheckStale, detail)
	}
	expiresAt := earlierTime(now.Add(m.opts.StepApprovalTTL), run.executionDeadline())
	if step.Direction == DirectionRollback {
		skip, backupExpiry, reason := checkRollbackStep(run, step, p, pre, now)
		if reason != "" {
			return stopRollback(ctx, tx, run, step, reason, "")
		}
		if skip {
			if err := setStepStatus(ctx, tx, step, StepSkipped, "", "system", "already_restored"); err != nil {
				return err
			}
			return m.queueAdvance(ctx, tx, run.ID, time.Time{})
		}
		if !backupExpiry.IsZero() {
			expiresAt = earlierTime(expiresAt, backupExpiry)
		}
	}
	if step.Direction == DirectionForward && step.Action == "package.switch_version" && pre.Result != nil &&
		slices.ContainsFunc(pre.Result.Actions, func(f edgeproto.ChangeActionFinding) bool {
			return f.Key == strconv.Itoa(step.Seq) && f.OK && f.AlreadyAt && edgeproto.VersionMatches(f.InstalledVersion, p.Params["to_version"])
		}) {
		// A host already at the target has no artifact to approve. Recheck that
		// fact at this step and still run the frozen post-change verification.
		probe := ResolvedProbe{ID: "already_target", ExpectVersion: p.Params["to_version"], Probe: edgeproto.ChangeProbe{
			Key: "already_target", Kind: changeskill.ProbePackage, Package: p.Params["package"],
		}}
		findings, ok := m.evalProbes(ctx, run, PlannedStep{DeviceID: step.DeviceID, Probes: []ResolvedProbe{probe}})
		if !ok {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonPrecheckStale, ReasonSourceVersion)
		}
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET already_at=TRUE, post=$2 WHERE id=$1`, step.ID, findings); err != nil {
			return err
		}
		if err := setStepStatus(ctx, tx, step, StepSucceeded, "", "system", "already_target"); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	}
	params, expect, reason := BindRuntime(p, pre, run.Steps)
	if reason != "" {
		return refuseStep(ctx, tx, run, step, StepRefused, reason, "")
	}
	commands, err := actioncatalog.ChangeSteps(step.Action, params)
	if err != nil {
		return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, "invalid_params")
	}
	if params == nil {
		params = map[string]string{}
	}
	// Probe I/O must not hold the account lock. We already own the run, so
	// never wait on a concurrent revocation: let the job retry after rollback.
	if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE id=$1 FOR SHARE NOWAIT`, run.delegate.ID); err != nil {
		return err
	}
	allowed, err := run.delegate.CanDelegate(ctx, tx, "operator")
	if err != nil {
		return err
	}
	if !allowed {
		return refuseStep(ctx, tx, run, step, StepCancelled, ReasonApprovalCancelled, "user_revoked")
	}
	step.Params, step.ParamsDigest = params, ParamsDigest(step.Action, params)
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET params=$2, params_digest=$3, pre=$4 WHERE id=$1`, step.ID, params, step.ParamsDigest, expect); err != nil {
		return err
	}
	if run.Mode == ModeGroup && run.GroupRequestID != nil && groupableStep(step) {
		eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return err
		}
		group, err := readChangeApproval(ctx, tx, *run.GroupRequestID)
		if err != nil {
			return err
		}
		if eligibility.Eligible && groupBound(run, step, group) && approvalInTime(run, group, m.now()) {
			step.RequestID = &group.ID
			if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET request_id=$2 WHERE id=$1`, step.ID, group.ID); err != nil {
				return err
			}
			if err := setStepStatus(ctx, tx, step, StepApproved, "", "system", ""); err != nil {
				return err
			}
			return m.queue.InsertTx(ctx, tx, dispatchArgs{StepID: step.ID}, dispatchOpts)
		}
	}
	var rollback string
	for _, r := range run.Plan.Rollback {
		if step.Direction == DirectionForward && r.ForSeq == step.Seq {
			rollback = cmp.Or(r.Manual, r.Action)
			break
		}
	}
	if step.Direction == DirectionRollback {
		rollback = step.Action
	}
	registered, _ := actioncatalog.Lookup(step.Action)
	view := actions.ChangeView{RunID: run.ID, StepID: step.ID, SkillName: run.SkillName, Revision: run.Revision,
		Digest: run.Digest, Role: step.Role, Seq: step.Seq, Direction: step.Direction, Attempt: step.Attempt,
		FromVersion: run.FromVersion, ToVersion: run.ToVersion, Classes: registered.Classes, Rollback: rollback,
		Precheck: map[string]any{"at": pre.At, "ok": pre.OK, "result": pre.Result, "skill_ops": pre.SkillOps}}
	request, err := m.approvals.FileChangeStep(ctx, tx, actions.ChangeStepProposal{
		Requester: run.delegate, Initiator: auth.User{ID: run.RequestedID, Username: run.RequestedBy}, DeviceID: step.DeviceID, DeviceName: step.DeviceName,
		Action: step.Action, Params: params, Steps: commands, Reason: run.SkillName,
		ExpiresAt: expiresAt, View: view,
	})
	if err != nil {
		return err
	}
	step.RequestID = &request.ID
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET request_id=$2 WHERE id=$1`, step.ID, request.ID); err != nil {
		return err
	}
	return setStepStatus(ctx, tx, step, StepAwaitingApproval, "", "system", "")
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func setStepStatus(ctx context.Context, tx pgx.Tx, step StepRecord, status, reason, actor, detail string) error {
	_, err := tx.Exec(ctx, `UPDATE change_run_steps SET status=$2, reason=$3,
		finished_at=CASE WHEN $2 IN ('waiting','awaiting_approval','approved','dispatched') THEN NULL ELSE COALESCE(finished_at,now()) END WHERE id=$1`,
		step.ID, status, reason)
	if err != nil {
		return err
	}
	return auditStep(ctx, tx, step, status, reason, actor, detail)
}

func auditStep(ctx context.Context, tx pgx.Tx, step StepRecord, status, reason, actor, detail string) error {
	return auditRun(ctx, tx, actor, "step", step.RunID, map[string]any{"step_id": step.ID, "seq": step.Seq,
		"direction": step.Direction, "attempt": step.Attempt, "device_id": step.DeviceID, "status": status, "reason": reason,
		"detail": detail, "request_id": step.RequestID, "op_id": step.OpID, "action": step.Action, "params_digest": step.ParamsDigest})
}

func refuseStep(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, status, reason, detail string) error {
	if err := setStepStatus(ctx, tx, step, status, reason, "system", detail); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, RunPaused, reason, "system", false)
}

func failedDirection(step StepRecord) string {
	if step.Direction == DirectionRollback {
		return RunRollbackFailed
	}
	return RunFailed
}

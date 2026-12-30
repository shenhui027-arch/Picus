package changerun

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/edgeproto"
)

// PlanRollback builds the rollback of a failed, resolved, cancelled, expired or succeeded run
// and moves the run to rolling_back with a new execution deadline. Nothing runs until
// each rollback step is approved on its own (always ApprovalPerStep, never covered by a group
// request).
//
// Which steps: every forward write step that succeeded, or failed / was resolved "failed" after it
// may have written (its receipt has Before and After that differ, or no receipt). Order: reverse of
// the forward order (the last host first; on a host, the reverse of its steps; the plan's
// HandlingPlan.RollbackOrder breaks ties). Per step, PlannedRollback:
//
//	package.switch_version  -> package.switch_version from/to swapped; the old version's file must
//	                           be pre-placed (the rollback precheck finds its artifact)
//	config.apply            -> config.restore root, backup_id = the backup the apply used,
//	                           expect = the file's digest in the apply's receipt After. Only that
//	                           restore point: never a newer or older one (核对后只恢复指定点).
//	service.reload / restart -> follows the restore: the plan's own rollback says whether to
//	                           reload/restart again (a step with Action) or skip it (None)
//	config.backup           -> skip it (retained for plans predating None)
//	Manual rollback         -> the run goes manual for that step: ReasonRollbackManual
//
// Refused before anything is filed (run manual with the specific reason): a
// backup missing or expired (BackupReceipt.ExpiresAt), a restore whose file digest now is
// neither the apply's After nor its Before (external change), a package installed now that is
// neither from nor to version, a rollback action the host's scope no longer allows. A host whose
// file is back at Before already (someone restored it) gets its restore step marked skipped.
//
// The rollback steps are new change_run_steps rows (direction rollback, seq 1..n, attempt 1),
// prechecked per host (precheckArgs one host each) before the first is filed. The eligibility
// scope is reset when the first rollback step is dispatched (实际执行回滚后清零), not when it is
// only planned.
func (m *Module) PlanRollback(ctx context.Context, user auth.User, runID int64, note string) (Run, error) {
	return m.mutateRun(ctx, user, runID, func(tx pgx.Tx, run Run) error {
		allowed, err := mayRollback(ctx, tx, run, user)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrNotRequester
		}
		if !canPlanRollback(run) {
			return ErrState
		}
		now := m.now()
		steps, hosts, blockedStep, reason := planRollback(run, now)
		if reason != "" {
			return stopRollback(ctx, tx, run, blockedStep, reason, "")
		}
		if len(steps) == 0 {
			return ErrNothingWritten
		}
		if err := renewDelegation(ctx, tx, run, user); err != nil {
			return err
		}
		if err := closePending(ctx, tx, run, user.Username, StepSkipped, ReasonApprovalCancelled); err != nil {
			return err
		}
		details := make([]map[string]any, 0, len(steps))
		for i, step := range steps {
			step.Seq = i + 1
			if err := insertPlannedStep(ctx, tx, run.ID, DirectionRollback, step, StepWaiting); err != nil {
				return err
			}
			details = append(details, map[string]any{"seq": step.Seq, "device_id": step.DeviceID, "action": step.Action,
				"params_digest": ParamsDigest(step.Action, step.Params), "backup_id": step.Params["backup_id"]})
		}
		expiresAt := now.Add(m.opts.RunTTL)
		if _, err := tx.Exec(ctx, `UPDATE change_runs SET precheck=$2, precheck_at=NULL, rollback_expires_at=$3 WHERE id=$1`,
			run.ID, invalidatePrechecks(run.Precheck, 0), expiresAt); err != nil {
			return err
		}
		if err := setRunStatus(ctx, tx, run.ID, RunRollingBack, "", user.Username, false); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, user.Username, "rollback_plan", run.ID,
			map[string]any{"steps": details, "note": note, "expires_at": expiresAt}); err != nil {
			return err
		}
		for _, host := range hosts {
			if err := m.queue.InsertTx(ctx, tx, precheckArgs{RunID: run.ID, DeviceID: host}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// planRollback uses the frozen forward evidence. The queued host prechecks
// confirm the current state and the presence of the exact point on each Edge.
func planRollback(run Run, now time.Time) ([]PlannedStep, []int64, StepRecord, string) {
	var steps []PlannedStep
	var hostOrder []int64
	perHost := make(map[int64][]StepRecord)
	for _, step := range slices.Backward(run.Steps) {
		if step.Direction != DirectionForward || step.Action == "" || step.Action == "config.backup" || !possiblyChanged(step) {
			continue
		}
		if len(perHost[step.DeviceID]) == 0 {
			hostOrder = append(hostOrder, step.DeviceID)
		}
		perHost[step.DeviceID] = append(perHost[step.DeviceID], step)
	}
	var hosts []int64
	for _, host := range hostOrder {
		forward := perHost[host]
		start := len(steps)
		var reloads []PlannedStep
		for _, s := range forward {
			undo, reason := RollbackFor(run.Plan, s)
			if reason != "" {
				if s.Action == "service.reload" && slices.ContainsFunc(forward, func(other StepRecord) bool { return other.Action == "config.apply" }) &&
					slices.ContainsFunc(run.Plan.Rollback, func(r PlannedRollback) bool {
						return r.ForSeq == s.Seq && r.Action == "config.restore" && r.Manual == ""
					}) {
					continue // A reload after restoring the file is added below from the published mapping.
				}
				return nil, nil, s, reason
			}
			if undo.None != "" {
				continue
			}
			step := PlannedStep{PlanStep: s.PlanStep, Role: s.Role, DeviceID: s.DeviceID, Device: s.DeviceName,
				Phase: changeskill.PhaseChange, Action: undo.Action, Params: undo.Params, Approval: ApprovalPerStep}
			if undo.Action == "config.restore" {
				backup := rollbackBackup(run, s, undo.Params["backup_id"])
				if reason := restorePointReason(backup, now); reason != "" {
					return nil, nil, s, reason
				}
			}
			if undo.Action == "service.reload" {
				reloads = append(reloads, step)
			} else {
				steps = append(steps, step)
			}
		}
		if len(reloads) == 0 && slices.ContainsFunc(forward, func(s StepRecord) bool { return s.Action == "config.apply" }) {
			for _, s := range slices.Backward(run.Steps) {
				if s.DeviceID == host && s.Direction == DirectionForward && s.Action == "service.reload" && s.DispatchedAt != nil &&
					slices.ContainsFunc(run.Plan.Rollback, func(r PlannedRollback) bool { return r.ForSeq == s.Seq && r.Action == "config.restore" }) {
					reloads = append(reloads, PlannedStep{PlanStep: s.PlanStep, Role: s.Role, DeviceID: host, Device: s.DeviceName,
						Phase: changeskill.PhaseChange, Action: "service.reload", Params: map[string]string{"unit": s.Params["unit"]}, Approval: ApprovalPerStep})
					break
				}
			}
		}
		steps = append(steps, reloads...)
		if len(steps) == start {
			continue
		}
		hosts = append(hosts, host)
		for _, p := range run.Plan.Steps {
			if p.DeviceID == host && p.Phase == changeskill.PhaseVerify {
				p.Probes = rollbackProbes(p.Probes, run)
				steps = append(steps, p)
			}
		}
	}
	return steps, hosts, StepRecord{}, ""
}

// RollbackFor returns the PlannedRollback of a forward step on its device (from RunPlan.Rollback)
// with the runtime values bound from that step's receipt, or a reason it cannot be rolled back.
func RollbackFor(plan RunPlan, step StepRecord) (PlannedRollback, string) {
	for _, undo := range plan.Rollback {
		if undo.ForSeq != step.Seq {
			continue
		}
		if undo.Manual != "" {
			return PlannedRollback{}, ReasonRollbackManual
		}
		if undo.None != "" {
			return undo, ""
		}
		if undo.Action == "" {
			return PlannedRollback{}, ReasonRollbackManual
		}
		if undo.Action != "config.restore" {
			return undo, ""
		}
		if step.Action != "config.apply" || step.Params["backup_id"] == "" || step.Params["file"] == "" ||
			step.Receipt == nil || step.Receipt.After == nil || step.Receipt.After.Config[configPath(step)] == "" {
			return PlannedRollback{}, ReasonRollbackManual
		}
		undo.Params = map[string]string{"root": step.Params["root"], "file": step.Params["file"],
			"backup_id": step.Params["backup_id"], "expect": step.Receipt.After.Config[configPath(step)]}
		return undo, ""
	}
	return PlannedRollback{}, ReasonRollbackManual
}

func possiblyChanged(step StepRecord) bool {
	if step.AlreadyAt {
		return false
	}
	if step.Status == StepSucceeded {
		return true
	}
	if step.Status != StepFailed && step.Status != StepSuperseded {
		return false
	}
	if step.DispatchedAt == nil {
		return false
	}
	if step.Receipt == nil || step.Receipt.Status == edgeproto.ChangeUnknown {
		return step.Resolution != "not_run" && step.Reason != ReasonEdgeRefused
	}
	if step.Receipt.Status == edgeproto.ChangeSucceeded {
		return true // The host wrote, but a postcondition or later proof did not hold.
	}
	if step.Receipt.Status != edgeproto.ChangeFailed {
		return false
	}
	before, after := step.Receipt.Before, step.Receipt.After
	return before == nil || after == nil || before.InstalledVersion != after.InstalledVersion ||
		before.UnitActive != after.UnitActive || !maps.Equal(before.Config, after.Config)
}

func rollbackBackup(run Run, s StepRecord, id string) *edgeproto.BackupReceipt {
	if s.Backup != nil && s.Backup.ID == id && s.Backup.Root == s.Params["root"] {
		return s.Backup
	}
	for _, prior := range run.Steps {
		if prior.Direction == DirectionForward && prior.Action == "config.backup" && prior.Seq < s.Seq &&
			prior.DeviceID == s.DeviceID && prior.Status == StepSucceeded && prior.Backup != nil &&
			prior.Backup.ID == id && prior.Backup.Root == s.Params["root"] {
			return prior.Backup
		}
	}
	return nil
}

func rollbackRestoreSource(run Run, step StepRecord) (StepRecord, *edgeproto.BackupReceipt) {
	for _, s := range slices.Backward(run.Steps) {
		if s.Direction == DirectionForward && s.DeviceID == step.DeviceID && s.PlanStep == step.PlanStep &&
			s.Action == "config.apply" && s.Params["backup_id"] == step.Params["backup_id"] &&
			s.Receipt != nil && s.Receipt.After != nil {
			return s, rollbackBackup(run, s, step.Params["backup_id"])
		}
	}
	return StepRecord{}, nil
}

func restorePointReason(backup *edgeproto.BackupReceipt, now time.Time) string {
	switch {
	case backup == nil:
		return ReasonBackupMissing
	case len(backup.Files) == 0:
		return ReasonBackupMismatch
	case !now.Before(backup.ExpiresAt):
		return ReasonBackupExpired
	}
	return ""
}

func rollbackProbes(probes []ResolvedProbe, run Run) []ResolvedProbe {
	out := slices.Clone(probes)
	for i := range out {
		if edgeproto.VersionMatches(out[i].ExpectVersion, run.ToVersion) {
			out[i].ExpectVersion = run.FromVersion
		}
	}
	return out
}

func rollbackReason(pre HostPrecheck) string {
	if len(pre.Reasons) > 0 {
		switch pre.Reasons[0].Reason {
		case ReasonConfigBaseline, ReasonSourceVersion:
			return ReasonExternalChange
		case ReasonBackupMissing, ReasonBackupExpired, ReasonBackupMismatch:
			return pre.Reasons[0].Reason
		}
	}
	return ReasonRollbackManual
}

func stopRollback(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, reason, detail string) error {
	if err := closePending(ctx, tx, run, "system", StepSkipped, reason); err != nil {
		return err
	}
	if err := setRunStatus(ctx, tx, run.ID, RunManual, reason, "system", true); err != nil {
		return err
	}
	return auditRun(ctx, tx, "system", "rollback_manual", run.ID,
		map[string]any{"step_id": step.ID, "device_id": step.DeviceID, "reason": reason, "detail": detail})
}

func checkRollbackStep(run Run, step StepRecord, p PlannedStep, pre HostPrecheck, now time.Time) (skip bool, backupExpiry time.Time, reason string) {
	if !pre.OK {
		return false, time.Time{}, rollbackReason(pre)
	}
	if pre.Result == nil {
		return false, time.Time{}, ReasonRollbackManual
	}
	var finding edgeproto.ChangeActionFinding
	for _, f := range pre.Result.Actions {
		if f.Key == strconv.Itoa(step.Seq) {
			finding = f
			break
		}
	}
	if step.Action == "package.switch_version" {
		if finding.OK && edgeproto.VersionMatches(finding.InstalledVersion, p.Params["to_version"]) {
			return true, time.Time{}, ""
		}
		if !finding.OK || !edgeproto.VersionMatches(finding.InstalledVersion, p.Params["from_version"]) {
			return false, time.Time{}, ReasonExternalChange
		}
	}
	if step.Action != "config.restore" {
		return false, time.Time{}, ""
	}
	if !finding.OK || len(finding.Config) == 0 {
		return false, time.Time{}, ReasonRollbackManual
	}
	source, backup := rollbackRestoreSource(run, step)
	if reason := restorePointReason(backup, now); reason != "" {
		return false, time.Time{}, reason
	}
	allBefore, allAfter := true, true
	for _, file := range backup.Files {
		after := source.Receipt.After.Config[file.Path]
		if after == "" || finding.Config[file.Path] == "" {
			return false, time.Time{}, ReasonBackupMismatch
		}
		allBefore = allBefore && finding.Config[file.Path] == file.SHA256
		allAfter = allAfter && finding.Config[file.Path] == after
	}
	if allBefore || allAfter {
		return allBefore, backup.ExpiresAt, ""
	}
	return false, time.Time{}, ReasonExternalChange
}

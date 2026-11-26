package changerun

import (
	"context"
	"errors"

	"picus/internal/auth"
)

// PlanRollback builds the rollback of a failed, unknown (after Resolve) or cancelled run, or of a
// succeeded run an operator wants undone, and moves the run to rolling_back. Nothing runs until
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
//	                           reload/restart again (a step with Action) or nothing (Manual)
//	config.backup           -> nothing (it changed nothing)
//	Manual rollback         -> the run goes manual for that step: ReasonRollbackManual
//
// Refused before anything is filed (run manual, ReasonRollbackManual / ReasonExternalChange): a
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
	// TODO(codex): requester, the approver of any of its steps, or an admin; run in failed,
	// unknown-resolved, paused, cancelled or succeeded; as documented. Audit "change_run.rollback_plan"
	// with every planned step (device, action, params digest, backup id).
	return Run{}, errors.New("TODO(codex): PlanRollback")
}

// RollbackFor returns the PlannedRollback of a forward step on its device (from RunPlan.Rollback)
// with the runtime values bound from that step's receipt, or a reason it cannot be rolled back.
func RollbackFor(plan RunPlan, step StepRecord) (PlannedRollback, string) {
	// TODO(codex): find by ForSeq == step.Seq; config.restore: backup_id from step.Params["backup_id"]
	// (the apply's), expect from step.Receipt.After.Config[path]; missing -> ReasonRollbackManual.
	return PlannedRollback{}, "TODO(codex)"
}

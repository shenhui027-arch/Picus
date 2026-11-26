package edge

import (
	"context"
	"io"

	"picus/internal/edgeproto"
)

// service.reload: "systemctl reload -- <unit>" then wait for the unit to be active, exactly like
// service.restart, through the same paths: the polkit rule for the unit allowlist, or the restart
// helper on old systemd (restarthelper.go gains the verb "reload", same allowlist). It needs no
// change helper. The unit allowlist is --action-units, shared with restart.

func precheckReload(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding {
	// TODO(codex): UnitActive = systemctl is-active -- unit; with RestartHelper, checkViaHelper(unit)
	// false -> Reason unit_not_authorized.
	return edgeproto.ChangeActionFinding{Reason: "TODO(codex)"}
}

func checkReload(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	// TODO(codex): before.UnitActive; checkExpect (unit must be loaded: is-active answers anything but
	// "unknown"/inactive-not-found).
	return edgeproto.ChangeState{}, "TODO(codex)"
}

func runReload(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
	// TODO(codex): steps, _ := actioncatalog.ChangeSteps("service.reload", params); x.runSteps(ctx,
	// steps, action.Timeout) - runSteps already special-cases "systemctl restart --" for the restart
	// helper; extend that check to "reload" (and restartViaHelper to send the verb).
	return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: "TODO(codex)"}, nil, nil
}

func afterReload(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	// TODO(codex): UnitActive, At = now.
	return edgeproto.ChangeState{}
}

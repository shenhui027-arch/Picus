package edge

import (
	"context"
	"io"
	"strings"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// Both service changes reuse their catalog steps and the same unit authorization as action.run.
func serviceChangeHandler(id string) changeHandler {
	return changeHandler{
		precheck: precheckService,
		check:    checkService,
		after:    afterService,
		run: func(ctx context.Context, x *ChangeExecutor, params map[string]string, _ string, _ int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt) {
			a, _ := actioncatalog.Lookup(id)
			steps, _ := actioncatalog.ChangeSteps(id, params)
			result := x.runSteps(ctx, steps, a.Timeout)
			_, _ = io.WriteString(out, result.Output)
			return result, nil, nil
		},
	}
}

func precheckService(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding {
	unit, _ := actioncatalog.NormalizeUnit(params["unit"])
	f := edgeproto.ChangeActionFinding{UnitActive: x.changeUnitState(ctx, unit)}
	if f.UnitActive == "" {
		f.Reason = "precondition:" + edgeproto.ChangePreconditionUnit
	} else if x.RestartHelper != "" {
		ok, err := checkViaHelper(ctx, x.RestartHelper, unit)
		if err != nil || !ok {
			f.Reason = edgeproto.ActionReasonUnitNotAuthorized
		}
	}
	f.OK = f.Reason == ""
	return f
}

func checkService(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (edgeproto.ChangeState, string) {
	unit, _ := actioncatalog.NormalizeUnit(params["unit"])
	before := afterService(ctx, x, params)
	approvedUnit, valid := actioncatalog.NormalizeUnit(expect.Unit)
	if expect.Unit != "" && (!valid || approvedUnit != unit) || before.UnitActive == "" {
		return before, "precondition:" + edgeproto.ChangePreconditionUnit
	}
	if reason := checkExpect(before, expect); reason != "" {
		return before, "precondition:" + reason
	}
	return before, ""
}

func afterService(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState {
	unit, _ := actioncatalog.NormalizeUnit(params["unit"])
	return edgeproto.ChangeState{At: x.clock(), UnitActive: x.changeUnitState(ctx, unit)}
}

func (x *ChangeExecutor) changeUnitState(ctx context.Context, unit string) string {
	if unit == "" {
		return ""
	}
	if x.unitState != nil {
		state, err := x.unitState(ctx, unit)
		if err == nil && state != "unknown" {
			return state
		}
		return ""
	}
	out := &cappedBuffer{limit: 4096}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	code, _ := runOne(ctx, []string{"systemctl", "is-active", "--", unit}, out)
	output, _ := out.result()
	state := strings.TrimSpace(output)
	if code != 0 && code != 3 {
		return ""
	}
	switch state {
	case "active", "activating", "deactivating", "inactive", "failed", "reloading", "maintenance":
		return state
	}
	return ""
}

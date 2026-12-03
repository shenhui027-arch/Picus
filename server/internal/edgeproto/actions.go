package edgeproto

import "picus/internal/actioncatalog"

// MethodActionRun runs one action of package actioncatalog on the host. The Edge validates the
// action id and its parameters against its own copy of the catalog, builds the steps itself and
// checks them against the scope its owner configured; the steps the server sends are only what
// the approver saw, and an Edge whose catalog builds something else (a different version) refuses
// to run. An Edge started without --allow-actions answers every call with "actions_disabled".
//
// A refusal comes back as the response's error, one of these stable codes: actions_disabled,
// unknown_action, change_only (a ChangeOnly action: only change.run runs it), invalid_params:<name>, catalog_mismatch, unit_not_allowed, dir_not_allowed,
// private_tmp, unsupported_platform, invalid_request, busy.
// unit_not_allowed means the unit is absent from this Edge's restart allowlist (--action-units at
// installation, reported in facts). The server rejects it at proposal time without creating an approval.
const MethodActionRun = "action.run"

type ActionRunParams struct {
	Action string            `json:"action"`
	Params map[string]string `json:"params"`
	// Steps is what the approver saw. The Edge never runs it: it compares.
	Steps []actioncatalog.Step `json:"steps"`
	// OpID names this approved run. An Edge that advertises FeatureActionOp records the run
	// before executing it and returns the recorded result on a repeat. Empty from older platforms.
	OpID string `json:"op_id,omitempty"`
}

type ActionResult struct {
	ExitCode   int    `json:"exit_code"`   // of the step that ended the run; 0 when all succeeded
	Output     string `json:"output"`      // combined output of all steps, each preceded by a "$ ..." line; capped
	Truncated  bool   `json:"truncated"`   // Output was cut at the cap
	TimedOut   bool   `json:"timed_out"`   // the run hit the action's timeout
	DurationMS int64  `json:"duration_ms"` // of the whole run
	// Reason says why the run failed when the Edge can tell more than the exit code: ActionReason*.
	Reason string `json:"reason,omitempty"`
	// Replayed says this is the recorded result of an earlier run of the same OpID.
	Replayed bool `json:"replayed,omitempty"`
}

// ActionReasonUnitNotAuthorized: the unit is in this Edge's restart allowlist, but the host does not
// let the Edge restart it (the polkit rule or restart helper refuses). Only the Edge reports this
// reason, at execution time.
const ActionReasonUnitNotAuthorized = "unit_not_authorized"

const (
	ActionReasonOpInterrupted       = "op_interrupted"
	ActionReasonOpConflict          = "op_conflict"
	ActionReasonOpLedgerUnavailable = "op_ledger_unavailable"
)

// MethodActionOp asks what the Edge knows about one OpID without running anything.
const MethodActionOp = "action.op"

const (
	ActionOpNotSeen  = "not_seen"
	ActionOpRunning  = "running"
	ActionOpFinished = "finished"
)

type ActionOpParams struct {
	OpID string `json:"op_id"`
}

type ActionOpResult struct {
	// Running means it began but has no result yet, including when the Edge died mid-run.
	State  string        `json:"state"`
	Result *ActionResult `json:"result,omitempty"` // when finished
}

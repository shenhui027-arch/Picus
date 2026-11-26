package actions

import (
	"context"
	"errors"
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
	// TODO(codex): Lookup(p.Action) must be ChangeOnly; ChangeSteps(p.Action, p.Params) must equal
	// p.Steps (refuse "invalid_params" otherwise - the run computed them, a mismatch is a bug).
	// insertRequest with source/origin_kind SourceChangeRun, origin_id View.RunID, requested_by* of
	// p.Requester, risk of the action, expires_at = min(now+requestTTL, p.ExpiresAt), and the change
	// column = p.View. Audit "action.request" (detail: auditDetail + run_id, step_id, attempt,
	// classes) in tx. No findPending reuse: every attempt has its own request.
	return Request{}, errors.New("TODO(codex): FileChangeStep")
}

// FileChangeGroup files the pending group request of a run in tx.
func (m *Module) FileChangeGroup(ctx context.Context, tx pgx.Tx, p ChangeGroupProposal) (Request, error) {
	// TODO(codex): action ActionChangeGroup, device_id 0, device_name "", params {"run_id", "steps"
	// (count)}, steps [] , risk "high", change column = p.View. Audit "action.request".
	return Request{}, errors.New("TODO(codex): FileChangeGroup")
}

// ClaimChangeStep moves an approved change request to running under the device lock that
// executeWorker uses, in tx: the run's dispatch calls it right before sending change.run. It
// refuses (no change) with: errNotFound, errNotPending (not approved), errExpired (execute_by
// passed: the request is also marked expired, audited), errDeviceBusy (another action runs on the
// device, or a terminal window with write access is open there: ErrTerminalOpen).
func ClaimChangeStep(ctx context.Context, tx pgx.Tx, requestID int64) (Request, error) {
	// TODO(codex): getRequest(lock), Source must be SourceChangeRun and Action != ActionChangeGroup;
	// the same pg_advisory_xact_lock('picus.action.device', device_id) and running check as claim();
	// an approved terminal.open of that device with execute_by > now() -> ErrTerminalOpen;
	// status running, started_at now(), audit "action.dispatch" with run_id/step_id.
	return Request{}, errors.New("TODO(codex): ClaimChangeStep")
}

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
	// TODO(codex): reuse finish()/recordIn for running -> outcome; for unknown -> resolved, a
	// dedicated UPDATE ... WHERE status = 'unknown' and audit "action.resolve" {resolver, status}.
	return errors.New("TODO(codex): FinishChangeStep")
}

// EndChangeGroup ends a run's group request in tx when the run ends: approved -> succeeded, pending -> cancelled.
func EndChangeGroup(ctx context.Context, tx pgx.Tx, requestID int64, actor, reason string) error {
	// TODO(codex): like finishElapsedTerminals for one row, audit "action.cancel" or "action.result".
	return errors.New("TODO(codex): EndChangeGroup")
}

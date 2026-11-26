package changerun

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
)

// Run is a run as the console shows it.
type Run struct {
	ID          int64             `json:"id"`
	RevisionID  int64             `json:"revision_id"`
	SkillName   string            `json:"skill_name"`
	Revision    int               `json:"revision"`
	Digest      string            `json:"content_digest"`
	Component   string            `json:"component"`
	FromVersion string            `json:"from_version"`
	ToVersion   string            `json:"to_version"`
	Environment string            `json:"environment"`
	Params      map[string]string `json:"params"`
	Mode        string            `json:"mode"`
	Status      string            `json:"status"`
	Reason      string            `json:"reason,omitempty"`
	RequestedBy string            `json:"requested_by"`
	RequestedID int64             `json:"-"`
	Note        string            `json:"note,omitempty"`
	ExpiresAt   time.Time         `json:"expires_at"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	FinishedAt  *time.Time        `json:"finished_at,omitempty"`
	Plan        RunPlan           `json:"plan"`
	PlanDigest  string            `json:"plan_digest"`
	ScopeKey    string            `json:"-"`
	Precheck    []HostPrecheck    `json:"precheck,omitempty"`
	PrecheckAt  *time.Time        `json:"precheck_at,omitempty"`
	Steps       []StepRecord      `json:"steps,omitempty"`
	// GroupRequestID is the run's group approval request, if one was filed.
	GroupRequestID *int64 `json:"group_request_id,omitempty"`
	// Eligibility is the scope's count when the run is read (for the page's group button).
	Eligibility Eligibility `json:"eligibility"`
	// What the asking user may do.
	CanStart        bool `json:"can_start"`
	CanCancel       bool `json:"can_cancel"`
	CanRollback     bool `json:"can_rollback"`
	CanRequestGroup bool `json:"can_request_group"`
}

// Summary is a run as lists show it.
type Summary struct {
	ID          int64      `json:"id"`
	RevisionID  int64      `json:"revision_id"`
	SkillName   string     `json:"skill_name"`
	Revision    int        `json:"revision"`
	Component   string     `json:"component"`
	FromVersion string     `json:"from_version"`
	ToVersion   string     `json:"to_version"`
	Hosts       int        `json:"hosts"`
	Mode        string     `json:"mode"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"`
	RequestedBy string     `json:"requested_by"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	// Waiting is how many of its steps wait for an approval now.
	Waiting int `json:"waiting"`
}

// Start creates a run of the published revision for user and queues its precheck. Nothing is
// written to any host and nothing is filed for approval until every host's precheck passed.
// Refusals: ErrNotPublished, ErrNotExecutable, ErrDigestChanged, ErrBadVersionPair,
// ErrBadBinding, ErrBadParams.
func (m *Module) Start(ctx context.Context, user auth.User, revisionID int64, req StartRequest) (Run, error) {
	// TODO(codex): in one transaction: changeskill.ReadPublished(tx, revisionID) (ErrNotPublished ->
	// ErrNotPublished; Digest != req.Digest -> ErrDigestChanged); entry := changeskill.Current()
	// .Component(Published.Component); devices from m.devs.Devices; BuildPlan; ScopeKey; insert
	// change_runs (status prechecking, expires_at now+RunTTL) and one change_run_steps row per
	// PlannedStep (direction forward, attempt 1, status waiting, params as planned); audit
	// "change_run.create" target "change_run:<id>" with revision, digest, versions, bindings,
	// plan_digest; queue precheckArgs{RunID} with InsertTx. Return m.Get.
	return Run{}, errors.New("TODO(codex): Start")
}

// Get returns one run with its steps, precheck and the user's permissions.
func (m *Module) Get(ctx context.Context, user auth.User, id int64) (Run, error) {
	// TODO(codex): read run + steps ordered (direction forward first, seq, attempt); Eligibility of
	// its ScopeKey; Can* by user and status (CanRequestGroup: status ready, mode stepwise,
	// eligible, some ApprovalGroupable write step, user is the requester).
	return Run{}, errors.New("TODO(codex): Get")
}

// List returns runs, newest first; status and revisionID filter when set.
func (m *Module) List(ctx context.Context, status string, revisionID int64) ([]Summary, error) {
	// TODO(codex): at most 200 rows.
	return nil, errors.New("TODO(codex): List")
}

// Cancel stops the run: no further step is filed or dispatched; pending step and group requests
// are withdrawn (actions.WithdrawByOrigin, origin change_run); a dispatched step's outcome is
// still recorded when it comes. The requester or an admin may cancel. Audit "change_run.cancel".
func (m *Module) Cancel(ctx context.Context, user auth.User, id int64, note string) (Run, error) {
	// TODO(codex): lock run; terminal statuses -> ErrState; steps waiting/awaiting_approval/approved
	// -> cancelled; run -> cancelled (or stays unknown until a dispatched step resolves: then
	// cancelled after it). EndChangeGroup for the group request.
	return Run{}, errors.New("TODO(codex): Cancel")
}

// Refresh runs the precheck again (status ready, paused, failed before any write, or
// precheck_failed): a new precheck replaces the old one; a refused host keeps the run from going on.
func (m *Module) Refresh(ctx context.Context, user auth.User, id int64) (Run, error) {
	// TODO(codex): set status prechecking, queue precheckArgs. Audit "change_run.precheck".
	return Run{}, errors.New("TODO(codex): Refresh")
}

// Resume moves a ready or paused run on: the next step is filed for approval (advance).
// Starting a ready run is "开始执行"; a paused one resumes with a new attempt of the paused step
// when the reason allows it (ReasonRejected, ReasonApprovalExpired, ReasonApprovalCancelled,
// ReasonEdgeRefused, ReasonTerminalOpen, ReasonPrecheckStale): never after a write that failed or
// is unknown (that is Retry after a precheck, or Resolve).
func (m *Module) Resume(ctx context.Context, user auth.User, id int64) (Run, error) {
	// TODO(codex): requester or admin; status ready -> running; paused -> running with the paused
	// step superseded by a new attempt (new op id, status waiting); queue advanceArgs. Audit.
	return Run{}, errors.New("TODO(codex): Resume")
}

// Retry makes a new attempt of a failed step on its host after a fresh precheck of that host has
// passed: same frozen plan, new attempt number, new op id, new approval. Only for steps whose
// action is re-entrant against the precheck: package.switch_version (installed is from or to
// version; at to -> AlreadyAt), config.backup, config.apply when the file's digest is the
// baseline again, service.reload. A run that has a step failed after writing does not count toward
// group approval any more (it was already reset when it failed).
func (m *Module) Retry(ctx context.Context, user auth.User, runID, stepID int64) (Run, error) {
	// TODO(codex): step status failed or refused, run failed/paused; precheck of that host newer
	// than the failure and OK; supersede, insert attempt+1 waiting; run running; advance.
	return Run{}, errors.New("TODO(codex): Retry")
}

// Resolution settles an unknown step.
type Resolution struct {
	// Outcome: "succeeded" (the effect is there and verified), "failed" (it is not, or partly),
	// "not_run" (the Edge never started it).
	Outcome string `json:"outcome"`
	Note    string `json:"note"` // required, <= 500 chars
}

// Resolve settles an unknown step for an operator (not the requester). It first asks the Edge
// (change.op): a finished ledger entry decides the outcome itself and Resolution must not
// contradict it (ErrResolution); "not_run" needs the ledger to say not_seen; "succeeded" needs the
// step's verify probes to pass now. The step's request is resolved too (actions.FinishChangeStep).
// The run's eligibility scope was already reset when the step became unknown and stays reset.
func (m *Module) Resolve(ctx context.Context, user auth.User, runID, stepID int64, r Resolution) (Run, error) {
	// TODO(codex): as documented; run -> paused (not_run: may Resume with a new attempt), running
	// (succeeded: advance), failed (failed). Audit "change_run.resolve" with ledger status and outcome.
	return Run{}, errors.New("TODO(codex): Resolve")
}

// OpStatus asks the step's Edge for its ledger entry now (change.op), for the unknown dialog.
func (m *Module) OpStatus(ctx context.Context, user auth.User, runID, stepID int64) (any, error) {
	// TODO(codex): step must have an op_id; m.devs.Call(device, MethodChangeOp, ChangeOpParams).
	return nil, errors.New("TODO(codex): OpStatus")
}

// onApproved is the approval hook (actions.OnChangeApproved), in the approving transaction.
// A step request: its step must be awaiting_approval with request_id = req.ID, and req must still
// bind the step (device, action, ParamsDigest(req.Action, req.Params) == step.params_digest, run);
// mark the step approved and queue dispatchArgs{StepID}. A group request: the run must be ready
// or running in stepwise mode with this group_request_id; set mode group (audit
// "change_run.group_approved"), queue advanceArgs. Anything else is an error (the approval rolls back).
func (m *Module) onApproved(ctx context.Context, tx pgx.Tx, req actions.Request) error {
	// TODO(codex): as documented. The approver is not the requester (actions.barred guarantees it;
	// check again: req.DecidedByID != run.requested_by_id, else error).
	return errors.New("TODO(codex): onApproved")
}

// onEnded is told (after commit) of a change request rejected, expired or cancelled before it was
// claimed: the step becomes cancelled / expired, the run paused with ReasonRejected,
// ReasonApprovalExpired or ReasonApprovalCancelled. Eligibility is untouched (design §4: a
// refusal before dispatch, a rejection or an expiry keep the count). A group request ending this
// way only clears group_request_id.
func (m *Module) onEnded(ctx context.Context, req actions.Request) {
	// TODO(codex): its own transaction; log errors.
}

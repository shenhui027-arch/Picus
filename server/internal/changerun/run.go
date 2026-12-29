package changerun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/edgeproto"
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
	delegate    auth.User
	Note        string         `json:"note,omitempty"`
	ExpiresAt   time.Time      `json:"expires_at"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	FinishedAt  *time.Time     `json:"finished_at,omitempty"`
	Plan        RunPlan        `json:"plan"`
	PlanDigest  string         `json:"plan_digest"`
	ScopeKey    string         `json:"-"`
	Precheck    []HostPrecheck `json:"precheck,omitempty"`
	PrecheckAt  *time.Time     `json:"precheck_at,omitempty"`
	Steps       []StepRecord   `json:"steps,omitempty"`

	// RollbackExpiresAt is the deadline of a rollback plan, when one has been created.
	RollbackExpiresAt *time.Time `json:"rollback_expires_at,omitempty"`
	// GroupRequestID is the run's group approval request, if one was filed.
	GroupRequestID *int64 `json:"group_request_id,omitempty"`
	// Eligibility is the scope's count when the run is read (for the page's group button).
	Eligibility Eligibility `json:"eligibility"`
	// What the asking user may do.
	CanStart        bool `json:"can_start"`
	CanCancel       bool `json:"can_cancel"`
	CanRollback     bool `json:"can_rollback"`
	CanRequestGroup bool `json:"can_request_group"`

	// RollbackUnavailableReason reports a blocker known from the stored forward evidence.
	RollbackUnavailableReason string `json:"rollback_unavailable_reason,omitempty"`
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
	var runID int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		pub, err := changeskill.ReadPublished(ctx, tx, revisionID)
		if errors.Is(err, changeskill.ErrNotPublished) {
			return ErrNotPublished
		}
		if err != nil {
			return err
		}
		if pub.Digest != req.Digest {
			return ErrDigestChanged
		}
		entry, ok := changeskill.Current().Component(pub.Component)
		if !ok {
			return ErrNotExecutable
		}
		devices, err := m.devs.Devices(ctx)
		if err != nil {
			return err
		}
		plan, err := BuildPlan(BuildInput{Published: pub, Entry: entry, Request: req, Devices: devices})
		if err != nil {
			return err
		}
		forms := make(map[string]bool)
		for _, ids := range req.Bindings {
			for _, id := range ids {
				for _, d := range devices {
					if d.ID == id {
						form := d.EdgeRuntime
						if form == "" {
							form = "host"
						}
						forms[form] = true
						break
					}
				}
			}
		}
		var formNames []string
		for form := range forms {
			formNames = append(formNames, form)
		}
		slices.Sort(formNames)
		deployForm := strings.Join(formNames, "+")
		digest := PlanDigest(plan)
		params := make(map[string]string)
		for _, p := range pub.Plan.Params {
			value, supplied := req.Params[p.Name]
			if !supplied {
				value = p.Default
			}
			if p.Kind == changeskill.ParamVersion {
				switch p.Name {
				case "from_version":
					if plan.FromVersion != "" {
						value = plan.FromVersion
					}
				case "to_version":
					if plan.ToVersion != "" {
						value = plan.ToVersion
					}
				}
			}
			if value != "" || supplied {
				params[p.Name] = value
			}
		}
		if err := checkActor(ctx, tx, user); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO change_runs (revision_id, skill_name, revision, content_digest, component,
			from_version, to_version, environment, deploy_form, bindings, params, plan, plan_digest, scope_key,
			requested_by_id, requested_by, note, expires_at, delegation_epoch) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
			RETURNING id`, pub.ID, pub.SkillName, pub.Revision, pub.Digest, pub.Component, plan.FromVersion, plan.ToVersion,
			req.Environment, deployForm, req.Bindings, params, plan, digest, ScopeKey(plan, req.Environment, deployForm),
			user.ID, user.Username, req.Note, m.now().Add(m.opts.RunTTL), user.DelegationEpoch).Scan(&runID)
		if err != nil {
			return err
		}
		for _, s := range plan.Steps {
			if err := insertPlannedStep(ctx, tx, runID, DirectionForward, s, StepWaiting); err != nil {
				return err
			}
		}
		if err := auditRun(ctx, tx, user.Username, "create", runID, map[string]any{"revision_id": pub.ID,
			"content_digest": pub.Digest, "from_version": plan.FromVersion, "to_version": plan.ToVersion,
			"bindings": req.Bindings, "plan_digest": digest}); err != nil {
			return err
		}
		return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: runID}, nil)
	})
	if err != nil {
		return Run{}, err
	}
	return m.Get(ctx, user, runID)
}

// Get returns one run with its steps, precheck and the user's permissions.
func (m *Module) Get(ctx context.Context, user auth.User, id int64) (Run, error) {
	var run Run
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var err error
		run, err = loadRun(ctx, tx, id, false)
		if err != nil {
			return err
		}
		run.Eligibility, err = ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return err
		}
		now := m.now()
		if mayManage(run, user) {
			run.CanStart = now.Before(run.executionDeadline()) && (run.Status == RunReady || run.Status == RunPaused && resumable(run.Reason))
			run.CanCancel = !terminalRun(run.Status) && !(run.Status == RunUnknown && run.Reason == ReasonApprovalCancelled)
		}
		if canPlanRollback(run) {
			allowed, err := mayRollback(ctx, tx, run, user)
			if err != nil {
				return err
			}
			if allowed {
				steps, _, _, reason := planRollback(run, now)
				run.CanRollback = len(steps) > 0 && reason == ""
				run.RollbackUnavailableReason = reason
				if reason == "" && len(steps) == 0 {
					run.RollbackUnavailableReason = ReasonNothingWritten
				}
			}
		}
		run.CanRequestGroup = run.Status == RunReady && run.Mode == ModeStepwise && run.GroupRequestID == nil &&
			now.Before(run.ExpiresAt) && run.Eligibility.Eligible && user.Can("operator") && user.ID == run.RequestedID &&
			user.ID == run.delegate.ID && user.DelegationEpoch == run.delegate.DelegationEpoch &&
			slices.ContainsFunc(run.Steps, func(s StepRecord) bool { return s.Action != "" && s.Approval == ApprovalGroupable })
		return nil
	})
	return run, err
}

// List returns runs, newest first; status and revisionID filter when set.
func (m *Module) List(ctx context.Context, status string, revisionID int64) ([]Summary, error) {
	rows, err := m.pool.Query(ctx, `SELECT r.id, r.revision_id, r.skill_name, r.revision, r.component,
		r.from_version, r.to_version, (SELECT count(DISTINCT s.device_id) FROM change_run_steps s
		WHERE s.run_id = r.id AND s.device_id > 0), r.mode, r.status, r.reason, r.requested_by, r.created_at, r.finished_at,
		(SELECT count(*) FROM change_run_steps s WHERE s.run_id = r.id AND s.status = 'awaiting_approval')
		FROM change_runs r WHERE ($1 = '' OR r.status = $1) AND ($2::bigint = 0 OR r.revision_id = $2)
		ORDER BY r.created_at DESC, r.id DESC LIMIT 200`, status, revisionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Summary, error) {
		var s Summary
		err := row.Scan(&s.ID, &s.RevisionID, &s.SkillName, &s.Revision, &s.Component, &s.FromVersion, &s.ToVersion,
			&s.Hosts, &s.Mode, &s.Status, &s.Reason, &s.RequestedBy, &s.CreatedAt, &s.FinishedAt, &s.Waiting)
		return s, err
	})
}

// Cancel stops the run: no further step is filed or dispatched; pending step and group requests
// are withdrawn (actions.WithdrawByOrigin, origin change_run); a dispatched step's outcome is
// still recorded when it comes. The requester or an admin may cancel. Audit "change_run.cancel".
func (m *Module) Cancel(ctx context.Context, user auth.User, id int64, note string) (Run, error) {
	return m.mutateRun(ctx, user, id, func(tx pgx.Tx, run Run) error {
		if !mayManage(run, user) {
			return ErrNotRequester
		}
		if terminalRun(run.Status) || run.Status == RunUnknown && run.Reason == ReasonApprovalCancelled {
			return ErrState
		}
		if err := closePending(ctx, tx, run, user.Username, StepCancelled, ReasonApprovalCancelled); err != nil {
			return err
		}
		status := RunCancelled
		if run.Status == RunUnknown {
			status = RunUnknown
		}
		inFlight := slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
			return s.Phase == changeskill.PhaseChange && (s.Status == StepUnknown || s.Status == StepDispatched)
		})
		if err := setRunStatus(ctx, tx, run.ID, status, ReasonApprovalCancelled, user.Username, !inFlight); err != nil {
			return err
		}
		return auditRun(ctx, tx, user.Username, "cancel", id, map[string]any{"note": note})
	})
}

// Refresh runs the precheck again (status ready, paused, failed before any write, or
// precheck_failed): a new precheck replaces the old one; a refused host keeps the run from going on.
func (m *Module) Refresh(ctx context.Context, user auth.User, id int64) (Run, error) {
	return m.mutateRun(ctx, user, id, func(tx pgx.Tx, run Run) error {
		if !mayManage(run, user) {
			return ErrNotRequester
		}
		if !m.now().Before(run.executionDeadline()) {
			return ErrState
		}
		switch run.Status {
		case RunReady, RunPrecheckFailed:
		case RunPaused, RunRollbackFailed:
			if step, ok := interruptedStep(run); ok && step.DeviceID > 0 {
				// Keep the paused or failed step addressable for Retry/Resume.
				return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: id, DeviceID: step.DeviceID}, nil)
			}
			return ErrState
		case RunFailed:
			if step, ok := interruptedStep(run); ok {
				if hasWritten(run) && step.DeviceID > 0 {
					return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: id, DeviceID: step.DeviceID}, nil)
				}
				if hasWritten(run) {
					return ErrState
				}
				if err := m.newAttempt(ctx, tx, run, step, user.Username); err != nil {
					return err
				}
			}
		default:
			return ErrState
		}
		if err := setRunStatus(ctx, tx, id, RunPrechecking, "", user.Username, false); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, user.Username, "precheck", id, nil); err != nil {
			return err
		}
		return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: id}, nil)
	})
}

// Resume moves a ready or paused run on: the next step is filed for approval (advance).
// Starting a ready run is "开始执行"; a paused one resumes with a new attempt of the paused step
// when the reason allows it (ReasonRejected, ReasonApprovalExpired, ReasonApprovalCancelled,
// ReasonEdgeRefused, ReasonTerminalOpen, ReasonPrecheckStale): never after a write that failed or
// is unknown (that is Retry after a precheck, or Resolve).
func (m *Module) Resume(ctx context.Context, user auth.User, id int64) (Run, error) {
	return m.mutateRun(ctx, user, id, func(tx pgx.Tx, run Run) error {
		if !mayManage(run, user) {
			return ErrNotRequester
		}
		if !m.now().Before(run.executionDeadline()) {
			return ErrState
		}
		if err := renewDelegation(ctx, tx, run, user); err != nil {
			return err
		}
		if run.Status == RunPaused && resumable(run.Reason) {
			step, ok := interruptedStep(run)
			if !ok {
				return ErrState
			}
			if err := m.newAttempt(ctx, tx, run, step, user.Username); err != nil {
				return err
			}
			// The old request's precheck cannot authorize this newly approved attempt.
			checks := invalidatePrechecks(run.Precheck, step.DeviceID)
			if _, err := tx.Exec(ctx, `UPDATE change_runs SET precheck=$2 WHERE id=$1`, id, checks); err != nil {
				return err
			}
			if err := setRunStatus(ctx, tx, id, activeDirection(run), "", user.Username, false); err != nil {
				return err
			}
			if err := auditRun(ctx, tx, user.Username, "resume", id, map[string]any{"step_id": step.ID}); err != nil {
				return err
			}
			return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: id, DeviceID: step.DeviceID}, nil)
		} else if run.Status != RunReady {
			return ErrState
		}
		return m.resumeIn(ctx, tx, run, user.Username, "resume")
	})
}

// Retry makes a new attempt of a failed step on its host after a fresh precheck of that host has
// passed: same frozen plan, new attempt number, new op id, new approval. Only for steps whose
// action is re-entrant against the precheck: package.switch_version (installed is from or to
// version; at to -> AlreadyAt), config.backup, config.apply when the file's digest is the
// baseline again, service.reload and service.restart. A run that has a step failed after writing does not count toward
// group approval any more (it was already reset when it failed).
func (m *Module) Retry(ctx context.Context, user auth.User, runID, stepID int64) (Run, error) {
	return m.mutateRun(ctx, user, runID, func(tx pgx.Tx, run Run) error {
		if !mayManage(run, user) {
			return ErrNotRequester
		}
		step, ok := interruptedStep(run)
		if !ok || step.ID != stepID || !m.now().Before(run.executionDeadline()) ||
			(run.Status != RunFailed && run.Status != RunPaused && run.Status != RunRollbackFailed) ||
			(step.Status != StepFailed && step.Status != StepRefused) || step.FinishedAt == nil {
			return ErrState
		}
		switch step.Action {
		case "package.switch_version", "config.backup", "config.apply", "service.reload", "service.restart":
		default:
			return ErrState
		}
		pre := hostCheck(run, step.DeviceID)
		if !pre.OK || !pre.At.After(*step.FinishedAt) || m.now().Sub(pre.At) > m.opts.PrecheckMaxAge {
			return ErrState
		}
		if step.Action == "config.apply" && (pre.Result == nil || step.Params["baseline"] == "" ||
			!slices.ContainsFunc(pre.Result.Actions, func(f edgeproto.ChangeActionFinding) bool {
				return f.Key == strconv.Itoa(step.Seq) && f.Config[configPath(step)] == step.Params["baseline"]
			})) {
			return ErrState
		}
		if err := m.newAttempt(ctx, tx, run, step, user.Username); err != nil {
			return err
		}
		if err := renewDelegation(ctx, tx, run, user); err != nil {
			return err
		}
		return m.resumeIn(ctx, tx, run, user.Username, "retry")
	})
}

// Resolution settles an unknown step.
type Resolution struct {
	// Empty settles only a refusal confirmed by a fresh ledger read and needs no note.
	// Explicit outcomes are "succeeded", "failed", and "not_run".
	Outcome string `json:"outcome"`
	Note    string `json:"note"` // required for a manual outcome, <= 500 chars
}

// Resolve settles an unknown step for an operator (not the requester). It first asks the Edge
// (change.op): a finished ledger entry constrains the outcome (ErrResolution). A refusal can be
// settled immediately. For not_seen, "not_run" must wait until the dispatch expires; "succeeded"
// still requires current verification. The step request is settled too (actions.FinishChangeStep).
// The run's eligibility scope was already reset when the step became unknown and stays reset.
func (m *Module) Resolve(ctx context.Context, user auth.User, runID, stepID int64, r Resolution) (Run, error) {
	if !user.Can("operator") {
		return Run{}, ErrNotRequester
	}
	r.Note = strings.TrimSpace(r.Note)
	if (r.Outcome != "" && r.Note == "") || strings.ContainsRune(r.Note, 0) || utf8.RuneCountInString(r.Note) > 500 {
		return Run{}, ErrResolution
	}
	return m.mutateRun(ctx, user, runID, func(tx pgx.Tx, run Run) error {
		if user.ID == run.RequestedID || user.Username == run.RequestedBy || user.ID == run.delegate.ID {
			return errSelfResolve
		}
		step, ok := interruptedStep(run)
		if !ok || run.Status != RunUnknown || step.ID != stepID || step.Status != StepUnknown {
			return ErrState
		}
		ledger, err := m.readOp(ctx, step)
		if err != nil {
			return err
		}
		switch ledger.Status {
		case edgeproto.ChangeSucceeded, edgeproto.ChangeFailed:
			if r.Outcome != ledger.Status {
				return ErrResolution
			}
		case edgeproto.ChangeRefused:
			if r.Outcome != "" && r.Outcome != "not_run" {
				return ErrResolution
			}
		case edgeproto.ChangeNotSeen:
			if r.Outcome != "not_run" {
				return ErrResolution
			}
		case edgeproto.ChangeUnknown:
			if r.Outcome != "succeeded" && r.Outcome != "failed" {
				return ErrResolution
			}
		default:
			return ErrResolution
		}
		status, reason, runStatus := StepFailed, ReasonStepFailed, RunFailed
		if step.Direction == DirectionRollback {
			runStatus = RunRollbackFailed
		}
		detail := ledger.Reason
		if ledger.Status == edgeproto.ChangeRefused {
			status, reason, detail = changeReceiptOutcome(ledger)
			r.Outcome, runStatus = "not_run", RunPaused
		} else if r.Outcome == "not_run" {
			// A call whose answer was lost can still reach the Edge before its deadline.
			var deadline *time.Time
			if step.RequestID != nil {
				if err := tx.QueryRow(ctx, `SELECT LEAST(execute_by, expires_at, $2) FROM action_requests WHERE id = $1`,
					*step.RequestID, run.executionDeadline()).Scan(&deadline); err != nil {
					return err
				}
			}
			if deadline != nil && m.now().Before(deadline.Add(edgeproto.ChangeClockSkew)) {
				return ErrResolution
			}
			status, reason, runStatus = StepRefused, ReasonEdgeRefused, RunPaused
		} else if r.Outcome == "succeeded" {
			if !satisfiesWrite(run, step, ledger) || !m.verifyStep(ctx, run, step) {
				return ErrResolution
			}
			status, reason, runStatus = StepSucceeded, "", activeDirection(run)
		}
		if run.Reason == ReasonApprovalCancelled {
			runStatus = RunCancelled
		}
		if err := storeChangeResult(ctx, tx, step, ledger, status, reason, detail, user.Username, r.Outcome); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, user.Username, "resolve", runID, map[string]any{
			"step_id": step.ID, "op_id": step.OpID, "ledger_status": ledger.Status, "outcome": r.Outcome, "note": r.Note}); err != nil {
			return err
		}
		if ledger.Status == edgeproto.ChangeRefused && runStatus == RunPaused && step.Direction == DirectionRollback {
			if manual := rollbackRefusalReason(detail); manual != "" {
				return stopRollback(ctx, tx, run, step, manual, detail)
			}
		}
		if err := setRunStatus(ctx, tx, runID, runStatus, reason, user.Username, terminalRun(runStatus)); err != nil {
			return err
		}
		if runStatus == RunRunning || runStatus == RunRollingBack {
			return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: runID}, nil)
		}
		return nil
	})
}

// OpStatus asks the step's Edge for its ledger entry now (change.op), for the unknown dialog.
func (m *Module) OpStatus(ctx context.Context, user auth.User, runID, stepID int64) (any, error) {
	if !user.Can("operator") {
		return nil, ErrNotRequester
	}
	run, err := m.readRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	for _, step := range run.Steps {
		if step.ID == stepID {
			return m.readOp(ctx, step)
		}
	}
	return nil, ErrNotFound
}

// onApproved is the approval hook (actions.OnChangeApproved), in the approving transaction.
// A step request: its step must be awaiting_approval with request_id = req.ID, and req must still
// bind the step (device, action, ParamsDigest(req.Action, req.Params) == step.params_digest, run);
// mark the step approved and queue dispatchArgs{StepID}. A group request: the run must be ready
// or running in stepwise mode with this group_request_id; set mode group (audit
// "change_run.group_approved"), queue advanceArgs. Anything else is an error (the approval rolls back).
func (m *Module) onApproved(ctx context.Context, tx pgx.Tx, req actions.Request) error {
	if req.Change == nil || req.OriginID == nil || req.Change.RunID != *req.OriginID || req.DecidedByID == nil {
		return ErrState
	}
	run, err := loadRun(ctx, tx, req.Change.RunID, true)
	if err != nil {
		return err
	}
	if *req.DecidedByID == run.RequestedID || req.DecidedBy == run.RequestedBy || *req.DecidedByID == run.delegate.ID {
		return ErrNotRequester
	}
	allowed, err := run.delegate.CanDelegate(ctx, tx, "operator")
	if err != nil {
		return err
	}
	if !allowed || !approvalForRun(run, req) {
		return ErrNotRequester
	}
	now := m.now()
	if !now.Before(run.executionDeadline()) || !now.Before(req.ExpiresAt) || req.Change.Digest != run.Digest {
		return ErrState
	}
	if req.Action == actions.ActionChangeGroup {
		if (run.Status != RunReady && run.Status != RunRunning) || run.Mode != ModeStepwise ||
			run.GroupRequestID == nil || *run.GroupRequestID != req.ID {
			return ErrState
		}
		eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return err
		}
		if !eligibility.Eligible {
			return ErrNotEligible
		}
		if _, err := tx.Exec(ctx, `UPDATE change_runs SET mode = 'group', updated_at = now() WHERE id = $1`, run.ID); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, req.DecidedBy, "group_approved", run.ID, map[string]any{"request_id": req.ID}); err != nil {
			return err
		}
		return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: run.ID}, nil)
	}
	if run.Status != RunRunning && run.Status != RunRollingBack {
		return ErrState
	}
	for _, step := range run.Steps {
		if step.ID != req.Change.StepID {
			continue
		}
		if (step.Direction == DirectionRollback) != (run.Status == RunRollingBack) ||
			step.Status != StepAwaitingApproval || step.RequestID == nil || *step.RequestID != req.ID || !stepBound(run, step, req) {
			return ErrState
		}
		if err := setStepStatus(ctx, tx, step, StepApproved, "", req.DecidedBy, ""); err != nil {
			return err
		}
		return m.queue.InsertTx(ctx, tx, dispatchArgs{StepID: step.ID}, dispatchOpts)
	}
	return ErrNotFound
}

// onEnded is told (after commit) of a change request rejected, expired or cancelled before it was
// claimed: the step becomes cancelled / expired, the run paused with ReasonRejected,
// ReasonApprovalExpired or ReasonApprovalCancelled. Eligibility is untouched (design §4: a
// refusal before dispatch, a rejection or an expiry keep the count). A group request ending this
// way only clears group_request_id.
func (m *Module) onEnded(ctx context.Context, req actions.Request) {
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		return endApprovalIn(ctx, tx, req, m.now())
	})
	if err != nil {
		m.log.Error("record ended change approval", "request_id", req.ID, "error", err)
	}
}

// EndRevokedApproval is also used by the offline CLI. The caller already owns
// the run and request locks and the cancellation must commit with its effects.
func EndRevokedApproval(ctx context.Context, tx pgx.Tx, req actions.Request) error {
	return endApprovalIn(ctx, tx, req, time.Now())
}

func endApprovalIn(ctx context.Context, tx pgx.Tx, req actions.Request, now time.Time) error {
	if req.OriginID == nil || req.Source != actions.SourceChangeRun {
		return nil
	}
	status, reason := StepCancelled, ReasonApprovalCancelled
	switch req.Status {
	case actions.StatusRejected:
		reason = ReasonRejected
	case actions.StatusExpired:
		status, reason = StepExpired, ReasonApprovalExpired
	case actions.StatusCancelled:
	default:
		return nil
	}
	run, err := loadRun(ctx, tx, *req.OriginID, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if req.Action == actions.ActionChangeGroup {
		if run.GroupRequestID == nil || *run.GroupRequestID != req.ID {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE change_runs SET group_request_id = NULL, mode='stepwise', updated_at = now() WHERE id = $1`, run.ID); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, "system", "group_ended", run.ID, map[string]any{"request_id": req.ID, "reason": reason}); err != nil {
			return err
		}
	}
	if run.Status != RunRunning && run.Status != RunRollingBack {
		return nil
	}
	for _, step := range run.Steps {
		if step.RequestID != nil && *step.RequestID == req.ID && (step.Status == StepAwaitingApproval || step.Status == StepApproved) {
			if req.Status == actions.StatusExpired && step.Direction == DirectionRollback && step.Action == "config.restore" {
				_, backup := rollbackRestoreSource(run, step)
				if reason := restorePointReason(backup, now); reason != "" {
					return stopRollback(ctx, tx, run, step, reason, "")
				}
			}
			if err := setStepStatus(ctx, tx, step, status, reason, "system", ""); err != nil {
				return err
			}
			return setRunStatus(ctx, tx, run.ID, RunPaused, reason, "system", false)
		}
	}
	return nil
}

const runColumns = `id, revision_id, skill_name, revision, content_digest, component, from_version, to_version,
	environment, params, mode, status, reason, requested_by, requested_by_id, note, expires_at, created_at, updated_at,
	finished_at, plan, plan_digest, scope_key, precheck, precheck_at, group_request_id, rollback_expires_at,
	COALESCE(delegate_id, requested_by_id), COALESCE(delegate_name, requested_by), delegation_epoch`

const stepColumns = `id, run_id, seq, direction, attempt, plan_step, role, device_id, device_name, phase,
	action, params, params_digest, approval, request_id, COALESCE(op_id, ''), status, reason, pre, post, receipt, backup, already_at,
	resolved_by, resolution, created_at, dispatched_at, finished_at`

func loadRun(ctx context.Context, tx pgx.Tx, id int64, lock bool) (Run, error) {
	var r Run
	query := `SELECT ` + runColumns + ` FROM change_runs WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, query, id).Scan(&r.ID, &r.RevisionID, &r.SkillName, &r.Revision, &r.Digest, &r.Component,
		&r.FromVersion, &r.ToVersion, &r.Environment, &r.Params, &r.Mode, &r.Status, &r.Reason, &r.RequestedBy,
		&r.RequestedID, &r.Note, &r.ExpiresAt, &r.CreatedAt, &r.UpdatedAt, &r.FinishedAt, &r.Plan, &r.PlanDigest,
		&r.ScopeKey, &r.Precheck, &r.PrecheckAt, &r.GroupRequestID, &r.RollbackExpiresAt,
		&r.delegate.ID, &r.delegate.Username, &r.delegate.DelegationEpoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	rows, err := tx.Query(ctx, `SELECT `+stepColumns+` FROM change_run_steps WHERE run_id = $1 ORDER BY direction, seq, attempt`, id)
	if err != nil {
		return Run{}, err
	}
	r.Steps, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (StepRecord, error) {
		var s StepRecord
		err := row.Scan(&s.ID, &s.RunID, &s.Seq, &s.Direction, &s.Attempt, &s.PlanStep, &s.Role, &s.DeviceID, &s.DeviceName, &s.Phase,
			&s.Action, &s.Params, &s.ParamsDigest, &s.Approval, &s.RequestID, &s.OpID, &s.Status, &s.Reason, &s.Pre, &s.Post,
			&s.Receipt, &s.Backup, &s.AlreadyAt, &s.ResolvedBy, &s.Resolution, &s.CreatedAt, &s.DispatchedAt, &s.FinishedAt)
		return s, err
	})
	return r, err
}

func (m *Module) readRun(ctx context.Context, id int64) (Run, error) {
	var r Run
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var err error
		r, err = loadRun(ctx, tx, id, false)
		return err
	})
	return r, err
}

func (m *Module) mutateRun(ctx context.Context, user auth.User, id int64, f func(pgx.Tx, Run) error) (Run, error) {
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		run, err := loadRun(ctx, tx, id, true)
		if err != nil {
			return err
		}
		return f(tx, run)
	})
	if err != nil {
		return Run{}, err
	}
	return m.Get(ctx, user, id)
}

func checkActor(ctx context.Context, tx pgx.Tx, user auth.User) error {
	allowed, err := user.CanDelegate(ctx, tx, user.Role)
	if err != nil {
		return err
	}
	if !allowed || !user.Can("operator") {
		return ErrNotRequester
	}
	return nil
}

// Only an explicit, authorized resume/retry/rollback may replace a lost
// delegation. Keep the original requester and the existing self-approval bar.
func renewDelegation(ctx context.Context, tx pgx.Tx, run Run, user auth.User) error {
	if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE id IN ($1, $2)
		ORDER BY (role='admin') DESC, id FOR SHARE NOWAIT`, run.delegate.ID, user.ID); err != nil {
		return err
	}
	if err := checkActor(ctx, tx, user); err != nil {
		return err
	}
	allowed, err := run.delegate.CanDelegate(ctx, tx, "operator")
	if err != nil || allowed {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE change_runs SET delegate_id=$2, delegate_name=$3, delegation_epoch=$4 WHERE id=$1`,
		run.ID, user.ID, user.Username, user.DelegationEpoch); err != nil {
		return err
	}
	return auditRun(ctx, tx, user.Username, "delegate", run.ID, map[string]any{"previous_delegate": run.delegate.Username})
}

func changeRunTarget(id int64) string { return "change_run:" + strconv.FormatInt(id, 10) }

func auditRun(ctx context.Context, tx pgx.Tx, actor, event string, id int64, detail map[string]any) error {
	return auth.AuditDetailIn(ctx, tx, actor, "change_run."+strings.TrimPrefix(event, "change_run."), changeRunTarget(id), detail)
}

func setRunStatus(ctx context.Context, tx pgx.Tx, id int64, status, reason, actor string, finished bool) error {
	if _, err := tx.Exec(ctx, `UPDATE change_runs SET status=$2, reason=$3, updated_at=now(),
		finished_at=CASE WHEN $4 THEN now() ELSE NULL END WHERE id=$1`, id, status, reason, finished); err != nil {
		return err
	}
	return auditRun(ctx, tx, actor, "status", id, map[string]any{"status": status, "reason": reason})
}

func mayManage(run Run, user auth.User) bool {
	return user.Can("operator") && (user.ID == run.RequestedID || user.Can("admin"))
}

func mayRollback(ctx context.Context, tx pgx.Tx, run Run, user auth.User) (bool, error) {
	if mayManage(run, user) || !user.Can("operator") {
		return mayManage(run, user), nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM change_run_steps s JOIN action_requests a ON a.id=s.request_id
		WHERE s.run_id=$1 AND a.decided_by_id=$2 AND a.execute_by IS NOT NULL AND a.status NOT IN ('rejected','cancelled'))`, run.ID, user.ID).Scan(&ok)
	return ok, err
}

func terminalRun(status string) bool {
	switch status {
	case RunFailed, RunSucceeded, RunCancelled, RunExpired, RunRolledBack, RunRollbackFailed, RunManual:
		return true
	}
	return false
}

func canPlanRollback(run Run) bool {
	switch run.Status {
	case RunFailed, RunPaused, RunCancelled, RunSucceeded, RunExpired:
		return activeDirection(run) == RunRunning && !changesInFlight(run)
	}
	return false
}

func (run Run) executionDeadline() time.Time {
	if run.RollbackExpiresAt != nil {
		return *run.RollbackExpiresAt
	}
	// Existing rollback plans keep the deadline under which they were filed.
	return run.ExpiresAt
}

func resumable(reason string) bool {
	switch reason {
	case ReasonRejected, ReasonApprovalExpired, ReasonApprovalCancelled, ReasonEdgeRefused, ReasonTerminalOpen, ReasonPrecheckStale:
		return true
	}
	return false
}

func interruptedStep(run Run) (StepRecord, bool) {
	direction := DirectionForward
	if activeDirection(run) == RunRollingBack {
		direction = DirectionRollback
	}
	for _, step := range currentSteps(run, direction) {
		switch step.Status {
		case StepRefused, StepCancelled, StepExpired, StepFailed, StepUnknown:
			return step, true
		}
	}
	return StepRecord{}, false
}

func hasWritten(run Run) bool {
	return slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
		return s.Action != "" && s.DispatchedAt != nil && s.Status != StepRefused && s.Status != StepExpired && !s.AlreadyAt
	})
}

func activeDirection(run Run) string {
	if slices.ContainsFunc(run.Steps, func(s StepRecord) bool { return s.Direction == DirectionRollback }) {
		return RunRollingBack
	}
	return RunRunning
}

func currentSteps(run Run, direction string) []StepRecord {
	var out []StepRecord
	for _, step := range run.Steps {
		if step.Direction != direction {
			continue
		}
		if len(out) > 0 && out[len(out)-1].Seq == step.Seq {
			out[len(out)-1] = step
		} else {
			out = append(out, step)
		}
	}
	return out
}

func hostCheck(run Run, deviceID int64) HostPrecheck {
	for _, p := range run.Precheck {
		if p.DeviceID == deviceID {
			return p
		}
	}
	return HostPrecheck{}
}

// invalidatePrechecks discards write bindings while retaining before-change probe evidence.
// A deviceID of zero invalidates all hosts.
func invalidatePrechecks(checks []HostPrecheck, deviceID int64) []HostPrecheck {
	var remaining []HostPrecheck
	for _, check := range checks {
		if deviceID != 0 && check.DeviceID != deviceID {
			remaining = append(remaining, check)
		} else if len(check.VerifyBaseline) != 0 {
			remaining = append(remaining, HostPrecheck{DeviceID: check.DeviceID, Device: check.Device, VerifyBaseline: check.VerifyBaseline})
		}
	}
	return remaining
}

func configPath(step StepRecord) string { return path.Join(step.Params["root"], step.Params["file"]) }

func insertPlannedStep(ctx context.Context, tx pgx.Tx, id int64, direction string, step PlannedStep, status string) error {
	if step.SkipReason != "" {
		status = StepSkipped
	}
	if step.Params == nil {
		step.Params = map[string]string{}
	}
	if step.Probes == nil {
		step.Probes = []ResolvedProbe{}
	}
	var stepID int64
	if err := tx.QueryRow(ctx, `INSERT INTO change_run_steps (run_id, seq, direction, plan_step, role, device_id, device_name,
		phase, action, params, probes, approval, status, reason, finished_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,
		CASE WHEN $13='skipped' THEN now() END) RETURNING id`, id, step.Seq, direction, step.PlanStep, step.Role, step.DeviceID,
		step.Device, step.Phase, step.Action, step.Params, step.Probes, step.Approval, status, step.SkipReason).Scan(&stepID); err != nil {
		return err
	}
	return auditStep(ctx, tx, StepRecord{ID: stepID, RunID: id, Seq: step.Seq, DeviceID: step.DeviceID, Direction: direction, Attempt: 1}, status, step.SkipReason, "system", "")
}

func (m *Module) newAttempt(ctx context.Context, tx pgx.Tx, run Run, old StepRecord, actor string) error {
	p, err := plannedStep(ctx, tx, run, old)
	if err != nil {
		return err
	}
	if err := setStepStatus(ctx, tx, old, StepSuperseded, old.Reason, actor, ""); err != nil {
		return err
	}
	if p.Params == nil {
		p.Params = map[string]string{}
	}
	if p.Probes == nil {
		p.Probes = []ResolvedProbe{}
	}
	var id int64
	var opID *string
	if old.Action != "" {
		value := m.newOpID()
		opID = &value
	}
	if err := tx.QueryRow(ctx, `INSERT INTO change_run_steps (run_id, seq, direction, attempt, plan_step, role,
		device_id, device_name, phase, action, params, probes, approval, op_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id`,
		old.RunID, old.Seq, old.Direction, old.Attempt+1, old.PlanStep, old.Role, old.DeviceID, old.DeviceName, old.Phase,
		old.Action, p.Params, p.Probes, old.Approval, opID).Scan(&id); err != nil {
		return err
	}
	old.ID, old.Attempt, old.OpID, old.RequestID = id, old.Attempt+1, "", nil
	if opID != nil {
		old.OpID = *opID
	}
	return auditStep(ctx, tx, old, StepWaiting, "", actor, "")
}

func (m *Module) resumeIn(ctx context.Context, tx pgx.Tx, run Run, actor, event string) error {
	if err := setRunStatus(ctx, tx, run.ID, activeDirection(run), "", actor, false); err != nil {
		return err
	}
	if err := auditRun(ctx, tx, actor, event, run.ID, nil); err != nil {
		return err
	}
	return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: run.ID}, nil)
}

func closePending(ctx context.Context, tx pgx.Tx, run Run, actor, status, reason string) error {
	if run.GroupRequestID != nil {
		if err := actions.EndChangeGroup(ctx, tx, *run.GroupRequestID, actor, reason); err != nil {
			return err
		}
	}
	if err := actions.WithdrawByOrigin(ctx, tx, actor, actions.OriginChangeRun, run.ID, reason); err != nil {
		return err
	}
	for _, s := range run.Steps {
		if s.Status == StepWaiting || s.Status == StepAwaitingApproval || s.Status == StepApproved ||
			s.Phase == PhaseObserve && s.Status == StepDispatched {
			if s.Status == StepApproved && s.RequestID != nil {
				tag, err := tx.Exec(ctx, `UPDATE action_requests SET status='cancelled', error_code=$2, finished_at=now()
					WHERE id=$1 AND source='change_run' AND origin_id=$3 AND status='approved'`, *s.RequestID, reason, run.ID)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 0 {
					if err := auth.AuditDetailIn(ctx, tx, actor, "action.cancel", "action_request:"+strconv.FormatInt(*s.RequestID, 10),
						map[string]any{"run_id": run.ID, "step_id": s.ID, "reason": reason}); err != nil {
						return err
					}
				}
			}
			if err := setStepStatus(ctx, tx, s, status, reason, actor, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Module) readOp(ctx context.Context, step StepRecord) (*edgeproto.ChangeReceipt, error) {
	if step.OpID == "" {
		return nil, ErrState
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := m.devs.Call(callCtx, step.DeviceID, edgeproto.MethodChangeOp, edgeproto.ChangeOpParams{OpID: step.OpID})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errEdgeUnreachable, err)
	}
	var receipt edgeproto.ChangeReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt.OpID != step.OpID {
		return nil, errEdgeUnreachable
	}
	receipt.Result.Output, receipt.Result.Truncated = cleanChangeOutput(receipt.Result.Output, 32<<10, receipt.Result.Truncated)
	receipt.Reason, _ = cleanChangeOutput(receipt.Reason, 300, false)
	return &receipt, nil
}

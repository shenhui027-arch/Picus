package changerun

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

// Jobs. Every worker is idempotent: it reads the persisted state under the run's row lock and
// does what that state calls for, so a repeated job never writes twice (the Edge ledger is the
// second guard).
type (
	precheckArgs struct {
		RunID int64 `json:"run_id"`
		// DeviceID 0 prechecks every host; else one host (Retry).
		DeviceID int64 `json:"device_id,omitempty"`
	}
	dispatchArgs struct {
		StepID int64 `json:"step_id"`
	}
	advanceArgs struct {
		RunID int64 `json:"run_id"`
	}
	sweepArgs struct{}
)

func (precheckArgs) Kind() string { return "change_run_precheck" }
func (dispatchArgs) Kind() string { return "change_run_dispatch" }
func (advanceArgs) Kind() string  { return "change_run_advance" }
func (sweepArgs) Kind() string    { return "change_run_sweep" }

type precheckWorker struct{ m *Module }
type dispatchWorker struct{ m *Module }
type advanceWorker struct{ m *Module }
type sweepWorker struct{ m *Module }

func (w precheckWorker) Work(ctx context.Context, job *jobs.Job[precheckArgs]) error {
	return w.m.precheck(ctx, job.Args.RunID, job.Args.DeviceID)
}
func (w dispatchWorker) Work(ctx context.Context, job *jobs.Job[dispatchArgs]) error {
	return w.m.dispatch(ctx, job.Args.StepID)
}
func (w advanceWorker) Work(ctx context.Context, job *jobs.Job[advanceArgs]) error {
	return w.m.advanceJob(ctx, job.Args.RunID)
}
func (w sweepWorker) Work(ctx context.Context, _ *jobs.Job[sweepArgs]) error {
	return w.m.sweep(ctx, w.m.now())
}

// dispatchOpts: a dispatch attempt that dies is retried only to find the step dispatched and turn
// it into unknown - never to send it again (the claim moved it out of approved).
var dispatchOpts = &jobs.InsertOpts{MaxAttempts: 3}

// edgeCallTimeout outlasts the Edge's own change attempt bound (10 minutes + checks).
const edgeCallTimeout = 12 * time.Minute

// precheck asks every bound host (or one) for change.precheck and records the result. The run
// goes on (ready) only when every host is OK; otherwise precheck_failed and nothing is filed
// anywhere (design §6: 前提不满足时两台均无写入).
//
// Per host, in order, stopping at the first refusal of that host:
//
//	device exists (ReasonDeviceMissing), Edge connected (ReasonDeviceOffline), link declares
//	edgeproto.FeatureChange (ReasonEdgeOutdated), Facts.Scope.Actions (ReasonActionsDisabled),
//	Facts.Scope.Check of every write step's action and params (ReasonNotAllowed, Detail = reason),
//	then change.precheck: every action finding OK (its Reason mapped: precondition:source_version ->
//	ReasonSourceVersion, artifact_* -> ReasonArtifact, transaction_scope, backup_space, ...),
//	version_check probes report FromVersion (ReasonSourceVersion), precheck probes pass
//	(ReasonProbeFailed), TerminalOpen false (ReasonTerminalOpen). skill_op probes run through the
//	server's skill operation path (internal/skillops) with the device's connection.
//
// A host already at to_version on every package step is reported (AlreadyAt) but not refused;
// such a run never counts toward group approval.
func (m *Module) precheck(ctx context.Context, runID, deviceID int64) error {
	// TODO(codex): read run (status prechecking, else return nil); call hosts in parallel (at most 8,
	// 60s each); one transaction: store precheck + precheck_at, status ready or precheck_failed
	// (reason: the first host's first reason), audit "change_run.precheck" {ok, hosts: [...reasons]}.
	// One-host mode (Retry): replace that host's entry only and leave status to the caller's flow
	// (paused -> paused with a fresh precheck).
	return errors.New("TODO(codex): precheck")
}

// advanceJob runs advance in its own transaction.
func (m *Module) advanceJob(ctx context.Context, runID int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return m.advance(ctx, tx, runID) })
}

// advance moves a running run forward from its persisted state, under the run's row lock. It does
// at most one thing per call and queues the next call when that thing finished synchronously:
//
//  1. run not running/rolling_back, or past expires_at (-> expired, steps skipped, pending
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
//     run.expires_at), View with precheck facts, classes and the rollback line), status
//     awaiting_approval. Rollback direction: always FileChangeStep.
//
// Every status change is audited ("change_run.step" {step, seq, device, status, reason}) in tx.
func (m *Module) advance(ctx context.Context, tx pgx.Tx, runID int64) error {
	// TODO(codex): as documented.
	return errors.New("TODO(codex): advance")
}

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
	// TODO(codex): as documented. Mask receipt output with redact.String before storing.
	return errors.New("TODO(codex): dispatch")
}

// classifyChange turns the Edge's answer into the step outcome (status, reason, detail).
func classifyChange(raw []byte, callErr error) (status, reason, detail string, receipt *edgeproto.ChangeReceipt) {
	// TODO(codex): like actions.classify: devices.ErrNotConnected / ErrEdgeOutdated /
	// ErrServerOutdated / ErrRequestNotSent -> StepRefused; *devices.EdgeError (a refusal code) ->
	// StepRefused with detail = its message code; other callErr -> StepUnknown ReasonNoAnswer;
	// parse ChangeReceipt: Status succeeded/failed/refused/unknown -> the same step status;
	// a receipt whose OpID is not ours -> StepUnknown.
	return StepUnknown, ReasonNoAnswer, "", nil
}

// sweep expires runs past their deadline and purges what is past retention (retention.go).
func (m *Module) sweep(ctx context.Context, now time.Time) error {
	// TODO(codex): expire: runs not finished with expires_at <= now and no dispatched/unknown step
	// -> expired (steps skipped, requests withdrawn, audit). Then m.Purge(ctx, now).
	return errors.New("TODO(codex): sweep")
}

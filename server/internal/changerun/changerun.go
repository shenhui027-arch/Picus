// Package changerun runs a published change skill on bound hosts (docs/设计/变更沉淀成技能.md §4
// and §5, milestone PR 3 "能按批准计划执行").
//
// A run is fixed when it is created: one published revision (by content digest, read from the
// database only), one version pair, one binding of roles to devices, the parameter values, and
// the ordered steps they make (RunPlan). Changing any of them is a new run.
//
// The state machine, one step on one host at a time, in the plan's order (canary hosts first):
//
//	prechecking --all hosts ok--> ready --start--> running --every step verified--> succeeded
//	     |                                  |  ^
//	     +--any host refused--> precheck_failed (nothing written on any host)
//	                                        |  +--resume (new approval / new attempt)--+
//	                                        v                                          |
//	        paused (rejected, approval expired, edge refused before writing, cancelled approval)
//	        failed (a step failed or its verify failed)  -> rollback or manual
//	        unknown (no answer after dispatch)           -> resolve (change.op + operator), then resume/rollback
//	        cancelled, expired (run deadline)
//	        rolling_back --every rollback step verified--> rolled_back | rollback_failed | manual
//
// A write step is approved through package actions (FileChangeStep): one request per host, step
// and attempt, decided by an operator other than the run's requester (no self-approval switch).
// Steps of an approval class (root, restart, config, package) and every rollback step always
// have their own request. Only a run whose eligibility scope has 3 counted successes may ask one
// group request (RequestGroup) for its other write steps. Before a step is sent the dispatch
// re-checks in one transaction: run and step state, the approval's binding (run, device, action,
// params digest, execute_by), the revision digest, the device's reported scope; then the Edge
// checks again (catalog, scope, expectations, its one-time ledger). A failure, an unknown result
// or a revoked approval freezes everything after it; a follower host gets nothing before every
// canary host is verified and its observation window has passed.
package changerun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/devices"
	"picus/internal/jobs"
)

// Run statuses (change_runs.status).
const (
	RunPrechecking    = "prechecking"
	RunPrecheckFailed = "precheck_failed"
	RunReady          = "ready"
	RunRunning        = "running"
	RunPaused         = "paused"
	RunUnknown        = "unknown"
	RunFailed         = "failed"
	RunSucceeded      = "succeeded"
	RunCancelled      = "cancelled"
	RunExpired        = "expired"
	RunRollingBack    = "rolling_back"
	RunRolledBack     = "rolled_back"
	RunRollbackFailed = "rollback_failed"
	RunManual         = "manual" // stopped for a person: rollback impossible, external change, ...
)

// Step statuses (change_run_steps.status).
const (
	StepWaiting          = "waiting"
	StepAwaitingApproval = "awaiting_approval"
	StepApproved         = "approved"
	StepDispatched       = "dispatched"
	StepSucceeded        = "succeeded"
	StepFailed           = "failed"
	StepUnknown          = "unknown"
	StepRefused          = "refused" // the Edge or the dispatch re-check refused before writing
	StepSkipped          = "skipped" // omitted by the plan or the run ended before it
	StepCancelled        = "cancelled"
	StepExpired          = "expired"
	StepSuperseded       = "superseded" // replaced by a new attempt
)

// Step directions and approval kinds.
const (
	DirectionForward  = "forward"
	DirectionRollback = "rollback"

	ApprovalPerStep   = "per_step"
	ApprovalGroupable = "groupable"
	ApprovalNone      = "none"
)

// PhaseObserve is the canary's health observation window, a step of its own (no action, no
// approval): HandlingPlan.ObserveSeconds after the last verify of a role before the next role.
const PhaseObserve = "observe"

// Run modes.
const (
	ModeStepwise = "stepwise"
	ModeGroup    = "group"
)

// GroupThreshold is how many counted successes of one scope open group approval (design §8 decision 4).
const GroupThreshold = 3

// Reasons (change_runs.reason, change_run_steps.reason, API refusals). Stable codes; the console
// translates them (changeRuns.reasons.*).
const (
	ReasonDeviceMissing     = "device_missing"     // a bound device does not exist
	ReasonDeviceOffline     = "device_offline"     // its Edge is not connected
	ReasonEdgeOutdated      = "edge_outdated"      // its Edge does not declare FeatureChange
	ReasonActionsDisabled   = "actions_disabled"   // --allow-actions is off there
	ReasonNotAllowed        = "not_allowed"        // the host's scope refuses an action of the plan (Detail: scope reason)
	ReasonSourceVersion     = "source_version"     // installed version is not from_version
	ReasonVersionUnchecked  = "version_unchecked"  // the host has no usable probe for the declared version
	ReasonConfigBaseline    = "config_baseline"    // a config digest changed since the precheck
	ReasonArtifact          = "artifact"           // no / wrong pre-placed package
	ReasonTransactionScope  = "transaction_scope"  // the package transaction touches more than the package
	ReasonBackupSpace       = "backup_space"       // no room for a restore point
	ReasonProbeFailed       = "probe_failed"       // a precheck / verify probe failed
	ReasonTerminalOpen      = "terminal_open"      // a terminal with write access is open on the host
	ReasonPrecheckStale     = "precheck_stale"     // the precheck is older than PrecheckMaxAge
	ReasonRejected          = "rejected"           // an approver rejected the step
	ReasonApprovalExpired   = "approval_expired"   // the step's approval expired before dispatch
	ReasonApprovalCancelled = "approval_cancelled" // withdrawn
	ReasonBindingMismatch   = "binding_mismatch"   // the approval is not for this run/device/action/params
	ReasonDigestChanged     = "digest_changed"     // the revision's digest is not the run's
	ReasonEdgeRefused       = "edge_refused"       // the Edge refused before writing (Detail: its code)
	ReasonStepFailed        = "step_failed"        // ran and failed
	ReasonVerifyFailed      = "verify_failed"      // ran, but the post-check is not met
	ReasonNoAnswer          = "no_answer"          // dispatched, no answer: unknown
	ReasonRunExpired        = "run_expired"        // the run's deadline passed
	ReasonRollbackManual    = "rollback_manual"    // a step has no allowlisted undo
	ReasonBackupMissing     = "backup_missing"     // the restore point is missing
	ReasonBackupExpired     = "backup_expired"     // the restore point's retention period ended
	ReasonBackupMismatch    = "backup_mismatch"    // the restore point does not match the saved evidence
	ReasonExternalChange    = "external_change"    // state on the host is neither the before nor the after
	ReasonSelfApproval      = "self_approval"      // the requester tried to decide (API refusal)
	ReasonNotEligible       = "not_eligible"       // group approval asked before 3 counted successes
	ReasonNothingToGroup    = "nothing_to_group"   // every write step needs its own approval
	ReasonNothingWritten    = "nothing_written"    // no forward step may have changed a host: nothing to undo
)

// ReasonCodes lists the run and step reasons displayed by the console.
func ReasonCodes() []string {
	return []string{
		ReasonDeviceMissing, ReasonDeviceOffline, ReasonEdgeOutdated, ReasonActionsDisabled, ReasonNotAllowed,
		ReasonSourceVersion, ReasonVersionUnchecked, ReasonConfigBaseline, ReasonArtifact, ReasonTransactionScope, ReasonBackupSpace,
		ReasonProbeFailed, ReasonTerminalOpen, ReasonPrecheckStale, ReasonRejected, ReasonApprovalExpired,
		ReasonApprovalCancelled, ReasonBindingMismatch, ReasonDigestChanged, ReasonEdgeRefused, ReasonStepFailed,
		ReasonVerifyFailed, ReasonNoAnswer, ReasonRunExpired, ReasonRollbackManual,
		ReasonBackupMissing, ReasonBackupExpired, ReasonBackupMismatch, ReasonExternalChange,
		ReasonSelfApproval, ReasonNotEligible, ReasonNothingToGroup, ReasonNothingWritten,
	}
}

// Options configure the module (application.yaml changes.*).
type Options struct {
	// AuditRetentionDays: finished runs and steps are kept this long (>= 365).
	AuditRetentionDays int
	// BackupRetentionDays: sent to the Edge with every step that makes a restore point (default 7).
	BackupRetentionDays int
	// RunTTL bounds forward execution from run creation and rollback from its own plan creation; default 24h.
	RunTTL time.Duration
	// StepApprovalTTL bounds one step's approval request; default 2h (and never past the run's deadline).
	StepApprovalTTL time.Duration
	// PrecheckMaxAge: a step is not filed for approval on a precheck older than this; the host is
	// prechecked again first. Default 15 minutes.
	PrecheckMaxAge time.Duration
}

// Devices is what the module needs of package devices (*devices.Module).
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Approvals is what the module needs of package actions (*actions.Module).
type Approvals interface {
	FileChangeStep(ctx context.Context, tx pgx.Tx, p actions.ChangeStepProposal) (actions.Request, error)
	FileChangeGroup(ctx context.Context, tx pgx.Tx, p actions.ChangeGroupProposal) (actions.Request, error)
	OnChangeApproved(hook actions.ChangeApprovedHook)
	OnChangeEnded(hook func(ctx context.Context, req actions.Request))
}

// Module owns change runs. Construct with New; register routes with Register.
type Module struct {
	pool      *pgxpool.Pool
	queue     *jobs.Queue
	devs      Devices
	approvals Approvals
	log       *slog.Logger
	opts      Options
	now       func() time.Time
	// newOpID makes an operation id (edgeproto.OpIDPattern) from crypto/rand; a test seam.
	newOpID func() string
}

// New returns the module with defaults for zero Options, registers its job workers and the
// approval hooks.
func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, approvals Approvals, log *slog.Logger, opts Options) *Module {
	if opts.AuditRetentionDays < 365 {
		opts.AuditRetentionDays = 365
	}
	if opts.BackupRetentionDays <= 0 {
		opts.BackupRetentionDays = 7
	}
	if opts.RunTTL <= 0 {
		opts.RunTTL = 24 * time.Hour
	}
	if opts.StepApprovalTTL <= 0 {
		opts.StepApprovalTTL = 2 * time.Hour
	}
	if opts.PrecheckMaxAge <= 0 {
		opts.PrecheckMaxAge = 15 * time.Minute
	}
	m := &Module{pool: pool, queue: queue, devs: devs, approvals: approvals, log: log, opts: opts, now: time.Now, newOpID: randomOpID}
	jobs.AddWorker[precheckArgs](queue, precheckWorker{m: m})
	jobs.AddWorker[dispatchArgs](queue, dispatchWorker{m: m})
	jobs.AddWorker[advanceArgs](queue, advanceWorker{m: m})
	jobs.AddWorker[sweepArgs](queue, sweepWorker{m: m})
	queue.AddPeriodic(time.Minute, sweepArgs{})
	approvals.OnChangeApproved(m.onApproved)
	approvals.OnChangeEnded(m.onEnded)
	return m
}

var (
	ErrNotFound       = errors.New("change run not found")
	ErrNotPublished   = errors.New("the revision is not published")
	ErrNotExecutable  = errors.New("the revision is not executable")
	ErrDigestChanged  = errors.New("the revision changed since it was shown")
	ErrBadBinding     = errors.New("the role binding does not satisfy the plan")
	ErrBadParams      = errors.New("a parameter value is outside the plan")
	ErrBadVersionPair = errors.New("the version pair is not one of the plan's")
	ErrState          = errors.New("the run or step is not in a state that allows this")
	ErrNotEligible    = errors.New("group approval is not open for this scope")
	ErrNothingToGroup = errors.New("every write step of this run needs its own approval")
	ErrNothingWritten = errors.New("no step of this run changed a host, so there is nothing to roll back")
	ErrNotRequester   = errors.New("only the requester, an admin or the approver may do this")
	ErrResolution     = errors.New("the resolution contradicts the Edge's record")
)

func randomOpID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return "op-" + hex.EncodeToString(id[:])
}

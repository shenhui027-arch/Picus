package edge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// Change runs on the Edge (edgeproto/change.go; docs/设计/变更沉淀成技能.md §4, §5).
//
// The Edge runs as its own unprivileged user. Everything a change action writes that needs root
// (the package manager, root-owned configuration files, the restore points) is done by the change
// helper (change_helper.go): a root process systemd starts per connection on a socket only the
// picus-edge user may open, whose own allowlist sits in its root-owned unit. So a change is checked
// three times: by the platform before filing the approval and again before dispatch, by the Edge
// here (catalog, scope, expectations, ledger), and by the helper against its own allowlist.
//
// Order of ChangeExecutor.Run, every refusal before the ledger entry writes nothing:
//  1. decode; OpID matches OpIDPattern else op_invalid
//  2. Scope.Actions else actions_disabled; Lookup + ChangeOnly else unknown_action / change_only
//  3. actioncatalog.ChangeSteps(Action, Params) (invalid_params:<name>), compare with p.Steps
//     (catalog_mismatch), Scope.Check (its reason)
//  4. ledger.Begin(OpID, fingerprint): a known OpID with the same fingerprint returns its receipt
//     with Replayed (nothing runs); another fingerprint -> op_conflict
//  5. NotAfter + ChangeClockSkew passed -> approval_expired (ledger: refused)
//  6. one change at a time (Executor.running, shared with action.run) else busy (ledger entry removed:
//     a busy refusal may be retried with the same OpID)
//  7. handler.check: re-read the state, compare with Expect -> precondition:<name> (ledger: refused)
//  8. handler.run, then handler.after re-reads the state; ledger.Finish with the receipt
//
// The ledger entry is written (fsync) before step 7 touches anything, so an Edge that dies at any
// point after it leaves an entry change.op reports as unknown.

// changeTimeout bounds one change attempt; the action's own Timeout is inside it.
const changeAttemptTimeout = 11 * time.Minute

// ChangeExecutor answers change.precheck, change.run and change.op.
type ChangeExecutor struct {
	// Executor carries the scope, the restart helper, the one-at-a-time flag and the test seams.
	*Executor
	// Helper is the change helper's socket; "" when the Edge itself runs as root (then the
	// handlers run in-process with the same code) or when no change grant is set.
	Helper string
	Ledger *ChangeLedger

	// Test seams; nil selects the production default.
	now          func() time.Time
	terminalOpen func() bool
}

// changeHandler is one change action's implementation. Every method is bounded by ctx and writes
// at most what its doc says; out collects the output kept in the receipt (cappedBuffer).
type changeHandler struct {
	// precheck reads what change.precheck reports for this action (no writes): installed version,
	// pre-placed artifact and dry run, config digests, unit state, AlreadyAt.
	precheck func(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeActionFinding
	// check re-reads the state just before writing and compares it with expect; it returns the
	// state read, and a precondition name ("" = fine) or a refusal code (artifact_missing, ...).
	check func(ctx context.Context, x *ChangeExecutor, params map[string]string, expect edgeproto.ChangeExpect) (before edgeproto.ChangeState, refusal string)
	// run writes. It returns the result and what it made (backup, package receipt).
	run func(ctx context.Context, x *ChangeExecutor, params map[string]string, opID string, retentionDays int, out io.Writer) (edgeproto.ActionResult, *edgeproto.BackupReceipt, *edgeproto.PackageReceipt)
	// after re-reads the state once run returned (also after a failure).
	after func(ctx context.Context, x *ChangeExecutor, params map[string]string) edgeproto.ChangeState
	// Undo names the action that reverses this one; the platform builds rollback steps from it
	// (changerun.RollbackFor), the Edge never undoes on its own.
	undo string
}

// changeHandlers are the handlers by action id. Rollbacks:
//
//	package.switch_version -> package.switch_version with from/to swapped (the old file must be pre-placed too)
//	config.apply           -> config.restore of the apply's backup_id, expect = the digest after the apply
//	config.restore         -> none (a failed restore stops for a person)
//	config.backup          -> none (writes only the restore point)
//	service.reload         -> none (config.restore then service.reload again)
var changeHandlers = map[string]changeHandler{
	"package.switch_version": {precheck: precheckPackage, check: checkPackage, run: runPackage, after: afterPackage, undo: "package.switch_version"},
	"config.backup":          {precheck: precheckConfig, check: checkConfigBackup, run: runConfigBackup, after: afterConfig},
	"config.apply":           {precheck: precheckConfig, check: checkConfigApply, run: runConfigApply, after: afterConfig, undo: "config.restore"},
	"config.restore":         {precheck: precheckConfig, check: checkConfigRestore, run: runConfigRestore, after: afterConfig},
	"service.reload":         {precheck: precheckReload, check: checkReload, run: runReload, after: afterReload},
}

// Precheck answers change.precheck: read-only, every item answered (never an error for one item).
func (x *ChangeExecutor) Precheck(ctx context.Context, raw json.RawMessage) (any, error) {
	// TODO(codex): decode edgeproto.ChangePrecheckParams (invalid_request on failure, at most 64
	// actions and 64 probes). !Scope.Actions -> reasonError{ReasonNotGranted, actions_disabled}.
	// For each action: Lookup must be ChangeOnly; actioncatalog.Steps(action, params) (plan params,
	// runtime ones absent) else finding {OK:false, Reason:"invalid_params:<p>"}; Scope.Check reason;
	// then changeHandlers[action].precheck. For each probe: runChangeProbe. TerminalOpen from
	// x.terminalOpen (production: the terminal manager reports an open session; wire through Agent),
	// PackageManager from detectPackageManager, BackupFreeMB from statfs of Scope.BackupDir.
	// The whole call is bounded by 60s; outputs capped at 4 KiB each.
	return nil, errors.New("TODO(codex): change.precheck")
}

// Run answers change.run (the order is in the comment at the top of this file).
func (x *ChangeExecutor) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	// TODO(codex): implement steps 1-8 above. Refusals before the ledger: errors.New(code) or
	// reasonError like Executor.RunAction does. After ledger.Begin every outcome is a receipt
	// (status refused / failed / succeeded) returned as the result, not as an error, so the
	// platform gets the Before state too. Log one "change run" line with op_id, run_id, step_id,
	// action, params (never field values of config.apply: log only field names), status, reason.
	// Bound everything with changeAttemptTimeout; a cancelled ctx after run started still calls
	// after and Finish (use context.WithoutCancel for those two, 30s).
	return nil, errors.New("TODO(codex): change.run")
}

// Op answers change.op from the ledger.
func (x *ChangeExecutor) Op(ctx context.Context, raw json.RawMessage) (any, error) {
	// TODO(codex): decode ChangeOpParams, OpIDPattern else op_invalid. ledger.Get: none ->
	// ChangeReceipt{OpID, Status: ChangeNotSeen}; finished -> the stored receipt with Replayed;
	// started, not finished: x.running set and the running OpID equals it -> ChangeInProgress;
	// otherwise ChangeUnknown with After re-read through the handler's after (Before from the entry).
	return nil, errors.New("TODO(codex): change.op")
}

// fingerprint is the sha256 (hex) of the canonical JSON of action, params and steps: what a
// replayed OpID must match.
func changeFingerprint(p edgeproto.ChangeRunParams) string {
	// TODO(codex): json.Marshal of struct{Action; Params; Steps} (maps marshal sorted), sha256 hex.
	return ""
}

// runChangeProbe runs one fixed read-only probe (edgeproto.ChangeProbe).
func (x *ChangeExecutor) runChangeProbe(ctx context.Context, p edgeproto.ChangeProbe) edgeproto.ChangeProbeResult {
	// TODO(codex): kinds:
	//   package:     packageVersion(ctx, p.Package) (rpm -q --qf '%{EPOCH}:%{VERSION}-%{RELEASE}' /
	//                dpkg-query -W -f='${Version}'), KindPackage-validated name.
	//   unit_active: actioncatalog.ServiceUnit(p.Unit) then runOne(systemctl is-active -- unit).
	//   binary:      only when binaryProbes contains exactly (p.Path, p.Args); runOne with the
	//                absolute path (lookProgram refuses "/": add a runAbsolute helper that only
	//                accepts paths from binaryProbes), 10s timeout, output capped at 4 KiB.
	//   release_dir: Root clean absolute, Glob a plain file-name glob (no "/"), read names only.
	// Version: regexp p.Pattern (compiled with a 256-byte limit; invalid -> reason "pattern").
	// Unknown kind -> {OK:false, Reason:"unsupported"}.
	return edgeproto.ChangeProbeResult{Key: p.Key, Reason: "TODO(codex)"}
}

// binaryProbes are the only (path, args) pairs a binary probe may run: the version and syntax
// checks of the components the change skill catalog knows. Adding a component's binary probe
// means adding it here (an Edge release), never through the platform.
var binaryProbes = []struct {
	Path string
	Args []string
}{
	{"/usr/sbin/nginx", []string{"-v"}},
	{"/usr/sbin/nginx", []string{"-V"}},
	{"/usr/sbin/nginx", []string{"-t"}},
	{"/usr/bin/redis-server", []string{"--version"}},
	{"/usr/bin/redis-cli", []string{"--version"}},
	// TODO(codex): add the kafka probes the built-in catalog (changeskill/catalog/kafka.yaml)
	// names, exactly as written there; a catalog probe missing here is answered "unsupported".
}

// checkExpect compares the state read with the approved expectations: "" or a ChangePrecondition*.
func checkExpect(before edgeproto.ChangeState, expect edgeproto.ChangeExpect) string {
	// TODO(codex): FromVersion != "" && before.InstalledVersion != FromVersion -> ChangePreconditionVersion;
	// each Expect.Config path: before.Config[path] != digest -> ChangePreconditionBaseline;
	// Unit != "" && before.UnitActive == "" (not loaded) -> ChangePreconditionUnit.
	return "TODO(codex)"
}

// newChangeOutput is the capped output buffer of one attempt.
func newChangeOutput() *cappedBuffer { return &cappedBuffer{limit: maxActionOutput} }

var _ = actioncatalog.ChangeSteps // the Run order above uses it

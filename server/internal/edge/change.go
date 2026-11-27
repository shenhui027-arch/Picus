package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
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
//  2. Scope.Actions else actions_disabled; catalog and handler must both support change runs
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
	packageTest  *packageOps

	activeMu sync.Mutex
	activeOp string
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
//	service.reload/restart -> none (restore the configuration first if planned)
var changeHandlers = map[string]changeHandler{
	"package.switch_version": {precheck: precheckPackage, check: checkPackage, run: runPackage, after: afterPackage, undo: "package.switch_version"},
	"config.backup":          {precheck: precheckConfig, check: checkConfigBackup, run: runConfigBackup, after: afterConfig},
	"config.apply":           {precheck: precheckConfig, check: checkConfigApply, run: runConfigApply, after: afterConfig, undo: "config.restore"},
	"config.restore":         {precheck: precheckConfig, check: checkConfigRestore, run: runConfigRestore, after: afterConfig},
	"service.reload":         serviceChangeHandler("service.reload"),
	"service.restart":        serviceChangeHandler("service.restart"),
}

// Precheck answers change.precheck: read-only, every item answered (never an error for one item).
func (x *ChangeExecutor) Precheck(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.ChangePrecheckParams
	if json.Unmarshal(raw, &p) != nil || p == nil || len(p.Actions) > 64 || len(p.Probes) > 64 {
		return nil, errors.New("invalid_request")
	}
	if !x.Scope.Actions {
		return nil, reasonError{edgeproto.ReasonNotGranted, actioncatalog.ReasonActionsDisabled}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	result := edgeproto.ChangePrecheckResult{
		At: x.clock(), TerminalOpen: x.terminalOpen != nil && x.terminalOpen(),
		PackageManager: detectPackageManager(), BackupFreeMB: changeDiskFree(x.Scope.BackupDir) >> 20,
		Actions: make([]edgeproto.ChangeActionFinding, 0, len(p.Actions)), Probes: make([]edgeproto.ChangeProbeResult, 0, len(p.Probes)),
	}
	for _, item := range p.Actions {
		var f edgeproto.ChangeActionFinding
		action, ok := actioncatalog.Lookup(item.Action)
		h, handled := changeHandlers[item.Action]
		switch {
		case ctx.Err() != nil:
			f.Reason = "timeout"
		case !ok || !action.SupportsChange() || !handled:
			f.Reason = "unknown_action"
		default:
			_, err := actioncatalog.Steps(item.Action, item.Params)
			if err != nil {
				f.Reason = changeParamReason(err)
			} else if reason := x.Scope.Check(item.Action, item.Params); reason != "" {
				f.Reason = reason
			} else {
				f = h.precheck(ctx, x, item.Params)
			}
		}
		f.Key = item.Key
		result.Actions = append(result.Actions, f)
	}
	for _, probe := range p.Probes {
		result.Probes = append(result.Probes, x.runChangeProbe(ctx, probe))
	}
	return result, nil
}

// Run answers change.run (the order is in the comment at the top of this file).
func (x *ChangeExecutor) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.ChangeRunParams
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return nil, errors.New("invalid_request")
	}
	if !changeOpID.MatchString(p.OpID) {
		return nil, errors.New("op_invalid")
	}
	if !x.Scope.Actions {
		return nil, reasonError{edgeproto.ReasonNotGranted, actioncatalog.ReasonActionsDisabled}
	}
	action, ok := actioncatalog.Lookup(p.Action)
	h, handled := changeHandlers[p.Action]
	if !ok || !action.SupportsChange() || !handled {
		return nil, errors.New("unknown_action")
	}
	steps, err := actioncatalog.ChangeSteps(p.Action, p.Params)
	if err != nil {
		return nil, errors.New(changeParamReason(err))
	}
	if !reflect.DeepEqual(steps, p.Steps) {
		return nil, errors.New("catalog_mismatch")
	}
	if reason := x.Scope.Check(p.Action, p.Params); reason != "" {
		return nil, reasonError{edgeproto.ReasonNotGranted, reason}
	}
	if p.BackupRetentionDays < 0 || p.BackupRetentionDays > 365 {
		return nil, errors.New("invalid_request")
	}
	ctx, cancel := context.WithTimeout(ctx, changeAttemptTimeout)
	defer cancel()

	x.activeMu.Lock()
	entry, known, err := x.Ledger.Begin(p.OpID, changeFingerprint(*p), p.Action, p.Params)
	if err != nil {
		x.activeMu.Unlock()
		if errors.Is(err, ErrOpConflict) {
			return nil, err
		}
		return nil, errors.New("ledger_unavailable")
	}
	if known {
		active := x.activeOp == p.OpID
		x.activeMu.Unlock()
		if active && entry.Receipt == nil {
			return nil, errors.New("busy")
		}
		return x.changeReceipt(ctx, entry, active), nil
	}
	receipt := edgeproto.ChangeReceipt{OpID: p.OpID, StartedAt: &entry.StartedAt}
	finish := func(reason string) (any, error) {
		if reason != "" {
			receipt.Status, receipt.Reason = edgeproto.ChangeRefused, reason
		}
		finished := x.clock()
		receipt.FinishedAt = &finished
		log := x.Log
		if log == nil {
			log = slog.Default()
		}
		if receipt.Status != edgeproto.ChangeUnknown {
			if err := x.Ledger.Finish(p.OpID, receipt); err != nil {
				log.Error("finishing change ledger failed", "op_id", p.OpID, "error", err)
				receipt.Status, receipt.Reason = edgeproto.ChangeUnknown, "ledger_unavailable"
				receipt.FinishedAt = nil
			}
		}
		log.Info("change run", "op_id", p.OpID, "run_id", p.RunID, "step_id", p.StepID, "action", p.Action,
			"params", changeSafeParams(p.Action, p.Params), "status", receipt.Status, "reason", receipt.Reason)
		return receipt, nil
	}
	if p.NotAfter.IsZero() || x.clock().After(p.NotAfter.Add(edgeproto.ChangeClockSkew)) {
		result, err := finish("approval_expired")
		x.activeMu.Unlock()
		return result, err
	}
	if !x.running.CompareAndSwap(false, true) {
		err := x.Ledger.Forget(p.OpID)
		x.activeMu.Unlock()
		if err != nil {
			return nil, errors.New("ledger_unavailable")
		}
		return nil, errors.New("busy")
	}
	x.activeOp = p.OpID
	terminalOpen := x.terminalOpen != nil && x.terminalOpen()
	x.activeMu.Unlock()
	defer func() {
		x.activeMu.Lock()
		x.activeOp = ""
		x.running.Store(false)
		x.activeMu.Unlock()
	}()
	if terminalOpen {
		return finish("precondition:" + edgeproto.ChangePreconditionTerminal)
	}
	before, refusal := h.check(ctx, x, p.Params, p.Expect)
	receipt.Before = &before
	if refusal != "" {
		return finish(refusal)
	}
	if p.Action == "package.switch_version" && edgeproto.VersionMatches(before.InstalledVersion, p.Params["to_version"]) {
		receipt.Status, receipt.AlreadyAt, receipt.After = edgeproto.ChangeSucceeded, true, &before
		return finish("")
	}
	if x.clock().After(p.NotAfter.Add(edgeproto.ChangeClockSkew)) {
		return finish("approval_expired")
	}
	if ctx.Err() != nil {
		return finish("timeout")
	}
	if err := x.Ledger.SetBefore(p.OpID, before); err != nil {
		return finish("ledger_unavailable")
	}
	runParams := p.Params
	if isConfigChange(p.Action) {
		runParams = configExpectedParams(p.Params, p.Expect.Config)
	}
	out := newChangeOutput()
	started := time.Now()
	receipt.Result, receipt.Backup, receipt.Package = h.run(ctx, x, runParams, p.OpID, p.BackupRetentionDays, out)
	output, truncated := out.result()
	receipt.Result.Output = output
	receipt.Result.Truncated = receipt.Result.Truncated || truncated
	receipt.Result.DurationMS = time.Since(started).Milliseconds()
	afterCtx, stopAfter := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stopAfter()
	after := h.after(afterCtx, x, p.Params)
	receipt.After = &after
	switch {
	case receipt.Result.Reason == "helper_result_unknown":
		receipt.Status, receipt.Reason = edgeproto.ChangeUnknown, receipt.Result.Reason
	case receipt.Result.ExitCode == changeExitRefused:
		return finish(receipt.Result.Reason)
	case receipt.Result.ExitCode != 0 || receipt.Result.TimedOut:
		receipt.Status, receipt.Reason = edgeproto.ChangeFailed, receipt.Result.Reason
		if receipt.Reason == "" && receipt.Result.TimedOut {
			receipt.Reason = "timeout"
		}
	default:
		receipt.Status = edgeproto.ChangeSucceeded
		if p.Action == actioncatalog.BuiltinConfigApply && len(before.Config) != 0 {
			receipt.AlreadyAt = reflect.DeepEqual(before.Config, after.Config)
		}
	}
	return finish("")
}

// Op answers change.op from the ledger.
func (x *ChangeExecutor) Op(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.ChangeOpParams
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return nil, errors.New("invalid_request")
	}
	if !changeOpID.MatchString(p.OpID) {
		return nil, errors.New("op_invalid")
	}
	x.activeMu.Lock()
	entry, found, err := x.Ledger.Get(p.OpID)
	active := x.activeOp == p.OpID
	x.activeMu.Unlock()
	if err != nil {
		return nil, errors.New("ledger_unavailable")
	}
	if !found {
		return edgeproto.ChangeReceipt{OpID: p.OpID, Status: edgeproto.ChangeNotSeen}, nil
	}
	if !active && entry.Receipt == nil && entry.Before != nil && (isConfigChange(entry.Action) || entry.Action == "package.switch_version") {
		probeCtx, stop := context.WithTimeout(ctx, HelperRequestWait)
		defer stop()
		response, err := callChangeHelper(probeCtx, x, changeHelperRequest{Op: "check", Args: map[string]string{"action": entry.Action}}, nil)
		if err != nil || response.Denied || json.Unmarshal(response.Result, &active) != nil {
			return nil, errors.New("helper_unavailable")
		}
	}
	return x.changeReceipt(ctx, entry, active), nil
}

func (x *ChangeExecutor) changeReceipt(ctx context.Context, entry LedgerEntry, active bool) edgeproto.ChangeReceipt {
	if entry.Receipt != nil {
		receipt := *entry.Receipt
		receipt.Replayed = true
		return receipt
	}
	receipt := edgeproto.ChangeReceipt{OpID: entry.OpID, Status: edgeproto.ChangeUnknown, StartedAt: &entry.StartedAt, Before: entry.Before}
	if active {
		receipt.Status = edgeproto.ChangeInProgress
	} else if h, ok := changeHandlers[entry.Action]; ok {
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		after := h.after(ctx, x, entry.Params)
		receipt.After = &after
	}
	return receipt
}

func (x *ChangeExecutor) clock() time.Time {
	if x.now != nil {
		return x.now().UTC()
	}
	return time.Now().UTC()
}

func changeParamReason(err error) string {
	var pe *actioncatalog.ParamError
	if errors.As(err, &pe) {
		return "invalid_params:" + pe.Param
	}
	return "invalid_request"
}

// fingerprint is the sha256 (hex) of the canonical JSON of action, params and steps: what a
// replayed OpID must match.
func changeFingerprint(p edgeproto.ChangeRunParams) string {
	raw, _ := json.Marshal(struct {
		Action string
		Params map[string]string
		Steps  []actioncatalog.Step
	}{p.Action, p.Params, p.Steps})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

const changeProbeTimeout = 10 * time.Second
const changeProbeOutputLimit = 4 << 10

// runChangeProbe runs one fixed read-only probe (edgeproto.ChangeProbe).
func (x *ChangeExecutor) runChangeProbe(ctx context.Context, p edgeproto.ChangeProbe) edgeproto.ChangeProbeResult {
	r := edgeproto.ChangeProbeResult{Key: p.Key}
	if ctx.Err() != nil {
		r.Reason = "timeout"
		return r
	}
	var pattern *regexp.Regexp
	if p.Pattern != "" {
		var err error
		if len(p.Pattern) > 256 {
			r.Reason = "pattern"
			return r
		}
		pattern, err = regexp.Compile(p.Pattern)
		if err != nil {
			r.Reason = "pattern"
			return r
		}
	}
	ctx, cancel := context.WithTimeout(ctx, changeProbeTimeout)
	defer cancel()
	out := &cappedBuffer{limit: changeProbeOutputLimit}
	switch p.Kind {
	case "package":
		// The package parameter is checked with the same kind as the fixed package action.
		_, err := actioncatalog.Steps("package.switch_version", map[string]string{"package": p.Package, "from_version": "0", "to_version": "1"})
		if err != nil {
			r.Reason = "invalid_params:package"
			return r
		}
		version, err := x.readPackageVersion(ctx, p.Package)
		if err == nil && version != "" {
			r.OK, r.Version = true, version
		} else {
			r.Reason = "probe_failed"
		}
	case "unit_active":
		unit, ok := actioncatalog.ServiceUnit(p.Unit)
		if !ok {
			r.Reason = "invalid_params:unit"
			return r
		}
		state := x.changeUnitState(ctx, unit)
		r.Output, r.OK = state, state == "active"
	case "binary":
		if x.Helper != "" {
			args, _ := json.Marshal(p.Args)
			response, err := callChangeHelper(ctx, x, changeHelperRequest{Op: changeHelperBinaryProbe, Args: map[string]string{
				"path": p.Path, "args": string(args),
			}}, out)
			if reason := helperReadRefusal(response, err); reason != "" {
				r.Reason = reason
				return r
			}
			r.OK = response.ExitCode == 0 && !response.TimedOut
		} else {
			code, supported := runChangeBinary(ctx, p.Path, p.Args, out)
			if !supported {
				r.Reason = "unsupported"
				return r
			}
			r.OK = code == 0
		}
		r.Output, _ = out.result()
	case "release_dir":
		dir, glob := p.Root, p.Glob
		if !strings.HasPrefix(dir, "/") || path.Clean(dir) != dir || dir == "/" {
			r.Reason = "unsupported"
			return r
		}
		if glob == "" || strings.ContainsAny(glob, "/\\") {
			r.Reason = "unsupported"
			return r
		}
		if _, err := path.Match(glob, ""); err != nil {
			r.Reason = "unsupported"
			return r
		}
		f, err := openChangeDir(dir, false)
		if err != nil {
			r.Reason = "probe_failed"
			return r
		}
		names, err := f.Readdirnames(257)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) || len(names) > 256 {
			r.Reason = "probe_failed"
			return r
		}
		slices.Sort(names)
		count := 0
		for _, name := range names {
			if matches, _ := path.Match(glob, name); matches {
				fmt.Fprintln(out, name)
				count++
			}
		}
		r.Output, _ = out.result()
		r.OK = count == 1
	default:
		r.Reason = "unsupported"
		return r
	}
	if pattern != nil && r.OK {
		value := r.Output
		if value == "" {
			value = r.Version
		}
		m := pattern.FindStringSubmatch(strings.TrimSpace(value))
		r.OK = len(m) > 1 && m[1] != ""
		if r.OK {
			r.Version = m[1]
		}
	}
	if !r.OK && r.Reason == "" {
		r.Reason = "probe_failed"
	}
	return r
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
	// Kafka's catalog uses package, release_dir and skill_op probes.
}

func runChangeBinary(ctx context.Context, program string, args []string, out *cappedBuffer) (int, bool) {
	for _, allowed := range binaryProbes {
		if program != allowed.Path || !slices.Equal(args, allowed.Args) {
			continue
		}
		cmd := exec.CommandContext(ctx, allowed.Path, allowed.Args...)
		cmd.Dir, cmd.Env = "/", []string{"PATH=" + actionPath, "LANG=C"}
		cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, out, actionWaitDelay
		killGroupOnCancel(cmd)
		if err := cmd.Run(); err != nil {
			var failed *exec.ExitError
			if errors.As(err, &failed) {
				return failed.ExitCode(), true
			}
			return exitCannotRun, true
		}
		return 0, true
	}
	return exitCannotRun, false
}

// checkExpect compares the state read with the approved expectations: "" or a ChangePrecondition*.
func checkExpect(before edgeproto.ChangeState, expect edgeproto.ChangeExpect) string {
	if expect.FromVersion != "" && !edgeproto.VersionMatches(before.InstalledVersion, expect.FromVersion) {
		return edgeproto.ChangePreconditionVersion
	}
	for file, digest := range expect.Config {
		got, found := before.Config[file]
		if !found || got != digest {
			return edgeproto.ChangePreconditionBaseline
		}
	}
	if expect.Unit != "" && before.UnitActive == "" {
		return edgeproto.ChangePreconditionUnit
	}
	return ""
}

// newChangeOutput is the capped output buffer of one attempt.
func newChangeOutput() *cappedBuffer { return &cappedBuffer{limit: maxActionOutput} }

func hasChangeGrants(s actioncatalog.Scope) bool {
	return s.Actions && (len(s.Packages) != 0 || len(s.ConfigFiles) != 0 || len(s.Units) != 0)
}

func isConfigChange(action string) bool {
	return action == actioncatalog.BuiltinConfigBackup || action == actioncatalog.BuiltinConfigApply || action == actioncatalog.BuiltinConfigRestore
}

package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
	"picus/internal/redact"
)

const (
	// actionPath is the only search path for an action's programs and the only PATH they see.
	actionPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// maxActionOutput caps the output kept for one run.
	maxActionOutput = 64 << 10
	// actionWaitDelay is how long a killed command's pipes stay open for children that inherited them.
	actionWaitDelay = 2 * time.Second
	// exitNotFound and exitCannotRun are the codes a shell gives for these failures.
	exitNotFound  = 127
	exitCannotRun = 126
)

// Executor answers action.run and inspect.run within the scope the machine's owner configured.
type Executor struct {
	Scope actioncatalog.Scope
	// RestartHelper is the restart helper's socket (restarthelper.go) on a machine whose systemd cannot
	// tell polkit which unit is meant; "" runs systemctl itself.
	RestartHelper string
	Log           *slog.Logger
	ActionLedger  *ActionLedger

	running atomic.Bool

	// Test seams; nil or zero selects the production default.
	now       func() time.Time
	unitState func(ctx context.Context, unit string) (string, error)
	pollEvery time.Duration
}

// RunAction validates the request against the local catalog and scope before running any step.
func (e *Executor) RunAction(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.ActionRunParams
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return nil, errors.New("invalid_request")
	}
	if p.OpID == "" {
		result, err := e.runAction(ctx, p)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	if !changeOpID.MatchString(p.OpID) {
		return nil, errors.New("op_invalid")
	}
	log := e.Log
	if log == nil {
		log = slog.Default()
	}
	refuse := func(reason string) edgeproto.ActionResult {
		return edgeproto.ActionResult{ExitCode: exitCannotRun, Reason: reason}
	}
	ledger := e.ActionLedger
	if ledger == nil {
		return refuse(edgeproto.ActionReasonOpLedgerUnavailable), nil
	}
	existing, err := ledger.Begin(p.OpID, actionFingerprint(*p))
	if errors.Is(err, ErrOpConflict) {
		return refuse(edgeproto.ActionReasonOpConflict), nil
	}
	if err != nil {
		log.Warn("recording action start failed", "op_id", p.OpID, "error", err)
		return refuse(edgeproto.ActionReasonOpLedgerUnavailable), nil
	}
	if existing != nil {
		if existing.Result == nil {
			return refuse(edgeproto.ActionReasonOpInterrupted), nil
		}
		result := *existing.Result
		result.Replayed = true
		return result, nil
	}

	result, err := e.runAction(ctx, p)
	if err != nil {
		if forgetErr := ledger.forget(p.OpID); forgetErr != nil {
			log.Warn("removing refused action from ledger failed", "op_id", p.OpID, "error", forgetErr)
		}
		return nil, err
	}
	// The platform masks output before storing it. Apply the same mask to the on-host record.
	masked, _ := redact.String(result.Output)
	out := &cappedBuffer{limit: maxActionOutput}
	_, _ = out.Write([]byte(masked))
	var cut bool
	result.Output, cut = out.result()
	result.Truncated = result.Truncated || cut
	if err := ledger.Finish(p.OpID, result); err != nil {
		log.Warn("recording action result failed", "op_id", p.OpID, "error", err)
		return refuse(edgeproto.ActionReasonOpInterrupted), nil
	}
	return result, nil
}

// ActionOp reads a durable receipt, even if the owner changed the current action grant.
func (e *Executor) ActionOp(_ context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.ActionOpParams
	if json.Unmarshal(raw, &p) != nil || !changeOpID.MatchString(p.OpID) {
		return nil, errors.New("invalid_request")
	}
	if e.ActionLedger == nil {
		return nil, reasonError{edgeproto.ActionReasonOpLedgerUnavailable, edgeproto.ActionReasonOpLedgerUnavailable}
	}
	entry, found, err := e.ActionLedger.Get(p.OpID)
	if err != nil {
		return nil, reasonError{edgeproto.ActionReasonOpLedgerUnavailable, edgeproto.ActionReasonOpLedgerUnavailable}
	}
	switch {
	case !found:
		return edgeproto.ActionOpResult{State: edgeproto.ActionOpNotSeen}, nil
	case entry.Result == nil:
		return edgeproto.ActionOpResult{State: edgeproto.ActionOpRunning}, nil
	default:
		return edgeproto.ActionOpResult{State: edgeproto.ActionOpFinished, Result: entry.Result}, nil
	}
}

func (e *Executor) runAction(ctx context.Context, p *edgeproto.ActionRunParams) (edgeproto.ActionResult, error) {
	var empty edgeproto.ActionResult
	if !e.Scope.Actions {
		return empty, reasonError{edgeproto.ReasonNotGranted, actioncatalog.ReasonActionsDisabled}
	}
	action, ok := actioncatalog.Lookup(p.Action)
	if !ok {
		return empty, errors.New("unknown_action")
	}
	if action.ChangeOnly {
		// Only change.run, with its operation id and expectations, may run these.
		return empty, errors.New("change_only")
	}
	steps, err := actioncatalog.Steps(p.Action, p.Params)
	if err != nil {
		if errors.Is(err, actioncatalog.ErrUnknownAction) {
			return empty, errors.New("unknown_action")
		}
		var pe *actioncatalog.ParamError
		if errors.As(err, &pe) {
			return empty, errors.New("invalid_params:" + pe.Param)
		}
		return empty, errors.New("invalid_request")
	}
	if reason := e.Scope.Check(p.Action, p.Params); reason != "" {
		return empty, reasonError{edgeproto.ReasonNotGranted, reason}
	}
	if !reflect.DeepEqual(steps, p.Steps) {
		// Never run something other than what was approved.
		return empty, errors.New("catalog_mismatch")
	}
	for _, step := range steps {
		if step.Builtin == actioncatalog.BuiltinCleanup {
			if !cleanupSupported {
				return empty, reasonError{edgeproto.ReasonNotApplicable, "unsupported_platform"}
			}
			if inPrivateTmp(step.Args["dir"]) {
				return empty, reasonError{edgeproto.ReasonPermissionDenied, "private_tmp"}
			}
		}
	}
	if !e.running.CompareAndSwap(false, true) {
		return empty, errors.New("busy")
	}
	defer e.running.Store(false)

	result := e.runSteps(ctx, steps, action.Timeout)
	log := e.Log
	if log == nil {
		log = slog.Default()
	}
	log.Info("action run", "action", p.Action, "params", p.Params,
		"exit_code", result.ExitCode, "timed_out", result.TimedOut, "duration_ms", result.DurationMS)
	return result, nil
}

// runSteps runs the catalog's steps in order, stopping at the first failure, all within timeout.
func (e *Executor) runSteps(ctx context.Context, steps []actioncatalog.Step, timeout time.Duration) edgeproto.ActionResult {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := &cappedBuffer{limit: maxActionOutput}
	var result edgeproto.ActionResult
	for _, step := range steps {
		if len(step.Exec) > 0 {
			fmt.Fprintf(out, "$ %s\n", strings.Join(step.Exec, " "))
		} else {
			fmt.Fprintf(out, "$ %s", step.Builtin)
			keys := make([]string, 0, len(step.Args))
			for key := range step.Args {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				fmt.Fprintf(out, " %s=%s", key, step.Args[key])
			}
			fmt.Fprintln(out)
		}
		if ctx.Err() == nil {
			if len(step.Exec) > 0 {
				manageUnit := len(step.Exec) == 4 && step.Exec[0] == "systemctl" &&
					(step.Exec[1] == "restart" || step.Exec[1] == "reload") && step.Exec[2] == "--"
				outputStart := len(out.buf)
				if manageUnit && e.RestartHelper != "" {
					var err error
					result.ExitCode, err = restartViaHelper(ctx, e.RestartHelper, step.Exec[1], step.Exec[3], out)
					if err != nil {
						fmt.Fprintln(out, err)
					}
				} else {
					result.ExitCode, result.TimedOut = runOne(ctx, step.Exec, out)
				}
				if manageUnit && result.ExitCode != 0 && ((e.RestartHelper != "" && result.ExitCode == exitNotAuthorized) || notAuthorized(string(out.buf[outputStart:]))) {
					result.Reason = edgeproto.ActionReasonUnitNotAuthorized
				}
			} else {
				switch step.Builtin {
				case actioncatalog.BuiltinWaitActive:
					result.ExitCode = e.waitActive(ctx, step.Args, out)
				case actioncatalog.BuiltinProcesses:
					result.ExitCode = listProcesses(ctx, out)
				case actioncatalog.BuiltinCleanup:
					root, _ := e.Scope.CleanRoot(step.Args["dir"])
					days, _ := strconv.Atoi(step.Args["older_than_days"])
					now := time.Now()
					if e.now != nil {
						now = e.now()
					}
					result.ExitCode = cleanupFiles(ctx, root, step.Args["dir"], time.Duration(days)*24*time.Hour, now, out)
				default:
					fmt.Fprintf(out, "unknown builtin: %s\n", step.Builtin)
					result.ExitCode = exitCannotRun
				}
			}
		}
		if ctx.Err() != nil {
			result.ExitCode = -1
			result.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		}
		if result.TimedOut {
			fmt.Fprintln(out, "timed out, killed")
		}
		if result.ExitCode != 0 || result.TimedOut {
			break
		}
	}
	result.Output, result.Truncated = out.result()
	result.DurationMS = time.Since(started).Milliseconds()
	return result
}

// runOne runs one argv without a shell and returns its exit code, or -1 when it was killed.
func runOne(ctx context.Context, argv []string, out *cappedBuffer) (int, bool) {
	program, err := lookProgram(argv[0])
	if err != nil {
		fmt.Fprintf(out, "program not found: %s\n", argv[0])
		return exitNotFound, false
	}
	cmd := exec.CommandContext(ctx, program, argv[1:]...)
	cmd.Args[0] = argv[0]
	cmd.Env = []string{"PATH=" + actionPath, "LANG=C"}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = actionWaitDelay
	killGroupOnCancel(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		return -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, false
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), false
	default:
		fmt.Fprintf(out, "cannot run %s: %v\n", argv[0], err)
		return exitCannotRun, false
	}
}

// lookProgram finds name in actionPath only, whatever the Edge's own PATH is.
func lookProgram(name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(actionPath) {
		if found, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return found, nil
		}
	}
	return "", exec.ErrNotFound
}

// cappedBuffer keeps the first limit bytes written and drops the rest. Writes always succeed, so a
// command producing more output is not killed by a broken pipe.
type cappedBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       []byte
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.limit - len(b.buf)
	if len(p) > room {
		b.buf = append(b.buf, p[:max(room, 0)]...)
		b.truncated = true
	} else {
		b.buf = append(b.buf, p...)
	}
	return len(p), nil
}

// result is the kept output as valid UTF-8; a character cut at the cap is dropped.
func (b *cappedBuffer) result() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.buf
	for i := 0; b.truncated && i < utf8.UTFMax-1 && len(kept) > 0; i++ {
		if r, size := utf8.DecodeLastRune(kept); r != utf8.RuneError || size != 1 {
			break
		}
		kept = kept[:len(kept)-1]
	}
	return strings.ToValidUTF8(string(kept), "�"), b.truncated
}

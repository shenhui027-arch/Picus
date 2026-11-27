package changerun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changeskill"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/redact"
	"picus/internal/skillops"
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
func (dispatchWorker) Timeout() time.Duration { return edgeCallTimeout + time.Minute }
func (precheckWorker) Timeout() time.Duration { return 12 * time.Minute }
func (advanceWorker) Timeout() time.Duration  { return 2 * time.Minute }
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
	run, err := m.readRun(ctx, runID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if deviceID == 0 && run.Status != RunPrechecking || deviceID != 0 && !checkOneHost(run.Status) {
		return nil
	}
	var targets []BoundDevice
	for _, role := range run.Plan.Roles {
		for _, d := range role.Devices {
			if deviceID == 0 || d.ID == deviceID {
				targets = append(targets, d)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	hosts, err := m.devs.Devices(ctx)
	if err != nil {
		return err
	}
	byID := make(map[int64]devices.Device, len(hosts))
	for _, device := range hosts {
		byID[device.ID] = device
	}
	plannedByHost := make(map[int64][]PlannedStep)
	if deviceID == 0 {
		for _, step := range run.Plan.Steps {
			plannedByHost[step.DeviceID] = append(plannedByHost[step.DeviceID], step)
		}
	} else {
		var targetSteps []PlannedStep
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			direction := DirectionForward
			if activeDirection(run) == RunRollingBack {
				direction = DirectionRollback
			}
			for _, record := range currentSteps(run, direction) {
				if record.DeviceID != deviceID || record.Action == "" || record.Status == StepSucceeded || record.Status == StepSkipped {
					continue
				}
				step, err := plannedStep(ctx, tx, run, record)
				if err != nil {
					return err
				}
				targetSteps = append(targetSteps, step)
			}
			return nil
		}); err != nil {
			return err
		}
		plannedByHost[deviceID] = targetSteps
	}
	results := make([]HostPrecheck, len(targets))
	var workers sync.WaitGroup
	for i := range min(len(targets), 8) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := i; j < len(targets); j += 8 {
				target := targets[j]
				results[j] = m.checkHost(ctx, run, target, byID[target.ID], plannedByHost[target.ID])
			}
		}()
	}
	workers.Wait()
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		current, err := m.loadRun(ctx, tx, run.ID, true)
		if err != nil {
			return err
		}
		// A request to check the old state must not overwrite a check after a transition.
		if deviceID == 0 {
			if !current.UpdatedAt.Equal(run.UpdatedAt) || current.Status != RunPrechecking {
				return nil
			}
		} else {
			if current.Status != run.Status || hostCheck(current, deviceID).At.After(results[0].At) {
				return nil
			}
			for _, s := range current.Steps {
				if s.DeviceID == deviceID && s.Action != "" && !slices.ContainsFunc(run.Steps, func(prior StepRecord) bool {
					return prior.ID == s.ID && prior.Status == s.Status
				}) {
					return nil
				}
			}
		}
		checks := results
		if deviceID != 0 {
			checks = current.Precheck
			i := slices.IndexFunc(checks, func(p HostPrecheck) bool { return p.DeviceID == deviceID })
			if i >= 0 {
				results[0].VerifyBaseline = checks[i].VerifyBaseline
				checks[i] = results[0]
			} else {
				checks = append(checks, results[0])
			}
		}
		now := m.now()
		if _, err := tx.Exec(ctx, `UPDATE change_runs SET precheck=$2, precheck_at=$3, updated_at=now() WHERE id=$1`, runID, checks, now); err != nil {
			return err
		}
		ok := true
		reason := ""
		for _, checked := range results {
			if !checked.OK {
				ok, reason = false, checked.Reasons[0].Reason
				break
			}
		}
		if err := auditRun(ctx, tx, "system", "precheck", runID, map[string]any{"ok": ok, "hosts": results}); err != nil {
			return err
		}
		if deviceID == 0 {
			status := RunReady
			if !ok {
				status = RunPrecheckFailed
			}
			return setRunStatus(ctx, tx, runID, status, reason, "system", false)
		}
		if current.Status == RunRunning || current.Status == RunRollingBack {
			return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: runID}, nil)
		}
		return nil
	})
}

func checkOneHost(status string) bool {
	switch status {
	case RunPaused, RunFailed, RunRunning, RunRollingBack, RunRollbackFailed:
		return true
	}
	return false
}

func (m *Module) checkHost(ctx context.Context, run Run, target BoundDevice, device devices.Device, steps []PlannedStep) HostPrecheck {
	checked := HostPrecheck{DeviceID: target.ID, Device: target.Name, At: m.now()}
	refuse := func(reason string, seq int, detail string) HostPrecheck {
		checked.Reasons = []HostReason{{Reason: reason, Seq: seq, Detail: detail}}
		return checked
	}
	if reason := deviceChangeReason(device); reason != "" {
		return refuse(reason, 0, "")
	}
	for _, step := range steps {
		if step.Action == "" {
			continue
		}
		params := step.Params
		if step.Action == "config.restore" {
			params = maps.Clone(params)
			delete(params, "file") // only used to construct the expected digest map
		}
		if reason := device.Facts.Scope.Check(step.Action, params); reason != "" {
			return refuse(ReasonNotAllowed, step.Seq, reason)
		}
	}
	if devicePlanScope(run, device) != target.ScopeDigest {
		return refuse(ReasonNotAllowed, 0, ReasonBindingMismatch)
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var req edgeproto.ChangePrecheckParams
	var probes, verifyProbes []ResolvedProbe
	baselineSeq := make(map[string]int)
	for _, step := range steps {
		if step.Action != "" {
			params := step.Params
			if step.Action == "config.restore" {
				params = maps.Clone(params)
				delete(params, "file")
			}
			req.Actions = append(req.Actions, edgeproto.ChangeActionCheck{Key: strconv.Itoa(step.Seq), Action: step.Action, Params: params})
		}
		if step.Phase == changeskill.PhasePrecheck || step.Phase == changeskill.PhaseVersionCheck {
			probes = append(probes, step.Probes...)
		}
		if run.Status == RunPrechecking && step.Phase == changeskill.PhaseVerify {
			for _, probe := range step.Probes {
				if _, seen := baselineSeq[probe.ID]; !seen {
					verifyProbes = append(verifyProbes, probe)
					baselineSeq[probe.ID] = step.Seq
				}
			}
		}
	}
	req.Probes = edgeProbes(append(probes, verifyProbes...))
	result, err := m.readPrecheck(callCtx, device.ID, req)
	if err != nil {
		_, reason, detail, _ := classifyChange(nil, err)
		return refuse(precheckReason(detail, reason), 0, detail)
	}
	checked.Result = result
	alreadyAt := false
	for _, action := range req.Actions {
		i := slices.IndexFunc(result.Actions, func(f edgeproto.ChangeActionFinding) bool { return f.Key == action.Key })
		seq, _ := strconv.Atoi(action.Key)
		if i < 0 {
			return refuse(ReasonProbeFailed, seq, "")
		}
		finding := result.Actions[i]
		if !finding.OK {
			return refuse(precheckReason(finding.Reason, ReasonNotAllowed), seq, finding.Reason)
		}
		if action.Action == "package.switch_version" && finding.AlreadyAt && edgeproto.VersionMatches(finding.InstalledVersion, run.ToVersion) {
			alreadyAt = true
		}
	}
	readings := make(map[string]edgeproto.ChangeProbeResult)
	check := func(probe ResolvedProbe) edgeproto.ChangeProbeResult {
		finding, found := readings[probe.ID]
		if !found {
			finding = m.readProbe(callCtx, device.ID, run.Component, probe, result.Probes)
			readings[probe.ID] = finding
		}
		if alreadyAt && probe.ExpectVersion == run.FromVersion {
			probe.ExpectVersion = run.ToVersion
		}
		return checkProbeVersion(finding, probe.ExpectVersion)
	}
	var failedVersion ResolvedProbe
	for _, probe := range verifyProbes {
		if probe.ExpectVersion != "" {
			probe.ExpectVersion = run.FromVersion
		}
		finding := check(probe)
		checked.VerifyBaseline = append(checked.VerifyBaseline, finding)
		if !finding.OK && (probe.VersionProbe || probe.ExpectVersion != "") && failedVersion.ID == "" {
			failedVersion = probe
		}
	}
	for _, probe := range probes {
		finding := check(probe)
		if probe.Probe.Kind == changeskill.ProbeSkillOp {
			checked.SkillOps = append(checked.SkillOps, finding)
		}
		if !finding.OK {
			reason := ReasonProbeFailed
			if probe.ExpectVersion != "" && finding.Version != "" {
				reason = ReasonSourceVersion
			}
			return refuse(reason, 0, probe.ID)
		}
	}
	if failedVersion.ID != "" {
		reason := ReasonProbeFailed
		if failedVersion.ExpectVersion != "" && readings[failedVersion.ID].Version != "" {
			reason = ReasonSourceVersion
		}
		return refuse(reason, baselineSeq[failedVersion.ID], failedVersion.ID)
	}
	if result.TerminalOpen && len(req.Actions) > 0 {
		return refuse(ReasonTerminalOpen, 0, "")
	}
	checked.OK = true
	return checked
}

func devicePlanScope(run Run, device devices.Device) string {
	var relevant []PlannedStep
	for _, step := range run.Plan.Steps {
		if step.DeviceID == device.ID {
			relevant = append(relevant, step)
		}
	}
	return ScopeDigest(device.Facts.Scope, relevant)
}

func deviceChangeReason(device devices.Device) string {
	switch {
	case device.ID == 0:
		return ReasonDeviceMissing
	case device.Status != "online":
		return ReasonDeviceOffline
	case device.EdgeLink == nil || !slices.Contains(device.EdgeLink.Features, edgeproto.FeatureChange):
		return ReasonEdgeOutdated
	case device.Facts.Scope == nil || !device.Facts.Scope.Actions:
		return ReasonActionsDisabled
	}
	return ""
}

func precheckReason(code, fallback string) string {
	code = strings.TrimPrefix(code, "precondition:")
	switch code {
	case ReasonSourceVersion, ReasonConfigBaseline, ReasonTransactionScope, ReasonBackupSpace,
		ReasonTerminalOpen, ReasonActionsDisabled, ReasonEdgeOutdated, ReasonDeviceOffline:
		return code
	case "artifact_missing", "artifact_mismatch", "artifact_ambiguous":
		return ReasonArtifact
	case ReasonBackupMissing, ReasonBackupExpired, ReasonBackupMismatch:
		return code
	default:
		return fallback
	}
}

// advanceJob runs advance in its own transaction.
func (m *Module) advanceJob(ctx context.Context, runID int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return m.advance(ctx, tx, runID) })
}

func (m *Module) readPrecheck(ctx context.Context, deviceID int64, req edgeproto.ChangePrecheckParams) (*edgeproto.ChangePrecheckResult, error) {
	raw, err := m.devs.Call(ctx, deviceID, edgeproto.MethodChangePrecheck, req)
	if err != nil {
		return nil, err
	}
	var result *edgeproto.ChangePrecheckResult
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		return nil, errors.New("invalid change.precheck answer")
	}
	for i := range result.Probes {
		result.Probes[i].Output, _ = cleanChangeOutput(result.Probes[i].Output, 4<<10, false)
	}
	return result, nil
}

func edgeProbes(probes []ResolvedProbe) []edgeproto.ChangeProbe {
	var out []edgeproto.ChangeProbe
	seen := make(map[string]bool)
	for _, p := range probes {
		if p.Probe.Kind == changeskill.ProbeSkillOp || seen[p.Probe.Key] {
			continue
		}
		seen[p.Probe.Key] = true
		out = append(out, p.Probe)
	}
	return out
}

const reasonProbeResultMissing = "probe_result_missing"

func (m *Module) readProbe(ctx context.Context, deviceID int64, component string, p ResolvedProbe, findings []edgeproto.ChangeProbeResult) edgeproto.ChangeProbeResult {
	result := edgeproto.ChangeProbeResult{Key: p.Probe.Key, Reason: reasonProbeResultMissing}
	if p.Probe.Kind == changeskill.ProbeSkillOp {
		for _, operation := range skillops.Ops(component) {
			if operation.ID != p.Op {
				continue
			}
			tool := operation.Tool()
			args := make(map[string]any, len(p.OpParams))
			for key, value := range p.OpParams {
				args[key] = value
			}
			raw, err := m.devs.Call(ctx, deviceID, edgeproto.MethodSkillToolRun, edgeproto.SkillToolRunParams{
				Skill: component, Tool: tool, Hash: tool.Hash(nil), Args: args,
			})
			var answer *edgeproto.SkillToolResult
			if err != nil || json.Unmarshal(raw, &answer) != nil || answer == nil {
				return result
			}
			result.Reason = ReasonProbeFailed
			exit := 0
			if p.ExpectExit != nil {
				exit = *p.ExpectExit
			}
			result.OK = !answer.TimedOut && answer.Unavailable == "" && answer.ExitCode == exit &&
				(!p.ExpectEmpty || !answer.Truncated && strings.TrimSpace(answer.Output) == "")
			if p.Field != "" {
				for line := range strings.SplitSeq(answer.Output, "\n") {
					if field, value, ok := strings.Cut(line, ":"); ok && field == p.Field {
						result.Version = strings.TrimSpace(value)
						break
					}
				}
			}
			result.Output, _ = cleanChangeOutput(answer.Output, 4<<10, answer.Truncated)
			break
		}
	} else {
		for _, f := range findings {
			if f.Key == p.Probe.Key {
				result = f
				break
			}
		}
	}
	return result
}

func checkProbeVersion(result edgeproto.ChangeProbeResult, expected string) edgeproto.ChangeProbeResult {
	if result.OK && expected != "" {
		result.OK = edgeproto.VersionMatches(result.Version, expected)
	}
	if result.OK {
		result.Reason = ""
	} else if result.Reason == "" {
		result.Reason = ReasonProbeFailed
	}
	return result
}

func (m *Module) evalProbes(ctx context.Context, run Run, step PlannedStep) ([]ProbeFinding, bool) {
	if len(step.Probes) == 0 {
		return nil, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	request := edgeproto.ChangePrecheckParams{Probes: edgeProbes(step.Probes)}
	var findings []edgeproto.ChangeProbeResult
	if len(request.Probes) != 0 {
		answer, err := m.readPrecheck(probeCtx, step.DeviceID, request)
		if err != nil {
			return nil, false
		}
		findings = answer.Probes
	}
	pre := hostCheck(run, step.DeviceID)
	results := make([]ProbeFinding, 0, len(step.Probes))
	ok := true
	for _, p := range step.Probes {
		if step.Phase == changeskill.PhaseVersionCheck && p.ExpectVersion == run.FromVersion {
			if pre.Result != nil && slices.ContainsFunc(pre.Result.Actions, func(f edgeproto.ChangeActionFinding) bool {
				return f.AlreadyAt && edgeproto.VersionMatches(f.InstalledVersion, run.ToVersion)
			}) {
				p.ExpectVersion = run.ToVersion
			}
		}
		reading := m.readProbe(probeCtx, step.DeviceID, run.Component, p, findings)
		finding := ProbeFinding{ChangeProbeResult: checkProbeVersion(reading, p.ExpectVersion)}
		// A probe that did not answer before the change either (a skill op this host has no
		// connection for: probe_result_missing both times) cannot run here; one that answered before
		// and not now is still a failure, so an Edge that went away is never waved through.
		if step.Phase == changeskill.PhaseVerify && !p.VersionProbe && p.ExpectVersion == "" && !finding.OK {
			finding.Unavailable = slices.ContainsFunc(pre.VerifyBaseline, func(before edgeproto.ChangeProbeResult) bool {
				return before.Key == finding.Key && !before.OK &&
					(finding.Reason != reasonProbeResultMissing || before.Reason == reasonProbeResultMissing)
			})
		}
		ok = ok && (finding.OK || finding.Unavailable)
		results = append(results, finding)
	}
	return results, ok
}

func (m *Module) verifyStep(ctx context.Context, run Run, step StepRecord) bool {
	checks := 0
	for _, p := range run.Plan.Steps {
		if p.DeviceID != step.DeviceID || p.Phase != changeskill.PhaseVerify {
			continue
		}
		if step.Direction == DirectionRollback {
			p.Probes = rollbackProbes(p.Probes, run)
		}
		checks += len(p.Probes)
		if _, ok := m.evalProbes(ctx, run, p); !ok {
			return false
		}
	}
	return checks > 0
}

// advance moves a running run forward from its persisted state, under the run's row lock. It does
// at most one thing per call and queues the next call when that thing finished synchronously:
//
//  1. run not running/rolling_back, or past its execution deadline (-> expired, steps skipped, pending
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
//     execution deadline, also capped by the restore point's expiry for config.restore), View with
//     precheck facts, classes and the rollback line), status
//     awaiting_approval. Rollback direction: always FileChangeStep.
//
// Every status change is audited ("change_run.step" {step, seq, device, status, reason}) in tx.
func (m *Module) advance(ctx context.Context, tx pgx.Tx, runID int64) error {
	run, err := m.loadRun(ctx, tx, runID, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.Status != RunRunning && run.Status != RunRollingBack {
		return nil
	}
	if changesInFlight(run) {
		return nil
	}
	now := m.now()
	if !now.Before(run.executionDeadline()) {
		return expireRun(ctx, tx, run)
	}
	direction := DirectionForward
	if run.Status == RunRollingBack {
		direction = DirectionRollback
	}
	steps := currentSteps(run, direction)
	if direction == DirectionRollback && !slices.ContainsFunc(steps, func(s StepRecord) bool {
		return s.Status == StepSucceeded || s.Status == StepSkipped || s.Status == StepAwaitingApproval || s.Status == StepApproved
	}) {
		// Every rollback host must be known safe before any host receives its first approval.
		var toSkip []StepRecord
		for _, s := range steps {
			if s.Action == "" {
				continue
			}
			pre := hostCheck(run, s.DeviceID)
			if pre.At.IsZero() {
				return nil
			}
			p, err := plannedStep(ctx, tx, run, s)
			if err != nil {
				return err
			}
			skip, _, reason := checkRollbackStep(run, s, p, pre, now)
			if reason != "" {
				return m.stopRollback(ctx, tx, run, s, reason, "")
			}
			if skip {
				toSkip = append(toSkip, s)
			}
		}
		for _, s := range toSkip {
			if err := setStepStatus(ctx, tx, s, StepSkipped, "", "system", "already_restored"); err != nil {
				return err
			}
		}
		if len(toSkip) > 0 {
			return m.queueAdvance(ctx, tx, run.ID, time.Time{})
		}
	}
	complete := make(map[int]bool)
	for _, step := range steps {
		if step.Status == StepSucceeded || step.Status == StepSkipped {
			complete[step.Seq] = true
			continue
		}
		if step.Status != StepWaiting && !(step.Phase == PhaseObserve && step.Status == StepDispatched) {
			return nil
		}
		p, err := plannedStep(ctx, tx, run, step)
		if err != nil {
			return err
		}
		for _, dependency := range p.DependsOn {
			if !complete[dependency] {
				return nil
			}
		}
		if step.DeviceID != 0 {
			busy, err := activeElsewhere(ctx, tx, run.ID, step.DeviceID)
			if err != nil {
				return err
			}
			if busy {
				return m.queueAdvance(ctx, tx, run.ID, m.now().Add(10*time.Second))
			}
		}
		switch {
		case step.Phase == PhaseObserve:
			return m.observe(ctx, tx, run, step)
		case step.Action == "":
			findings, ok := m.evalProbes(ctx, run, p)
			return m.recordProbe(ctx, tx, run, step, findings, ok)
		default:
			return m.fileStep(ctx, tx, run, step, p)
		}
	}
	status := RunSucceeded
	if direction == DirectionRollback {
		status = RunRolledBack
	}
	if err := setRunStatus(ctx, tx, run.ID, status, "", "system", true); err != nil {
		return err
	}
	if run.GroupRequestID != nil {
		if err := actions.EndChangeGroup(ctx, tx, *run.GroupRequestID, "system", status); err != nil {
			return err
		}
	}
	if status == RunSucceeded {
		run.Status = status
		_, err := CountSuccess(ctx, tx, run)
		return err
	}
	return nil
}

func plannedStep(ctx context.Context, tx pgx.Tx, run Run, record StepRecord) (PlannedStep, error) {
	if record.Direction == DirectionForward {
		for _, step := range run.Plan.Steps {
			if step.Seq == record.Seq {
				return step, nil
			}
		}
		return PlannedStep{}, ErrState
	}
	step := PlannedStep{Seq: record.Seq, PlanStep: record.PlanStep, Role: record.Role, DeviceID: record.DeviceID,
		Device: record.DeviceName, Phase: record.Phase, Action: record.Action, Params: maps.Clone(record.Params), Approval: record.Approval}
	if a, ok := actioncatalog.Lookup(step.Action); ok {
		step.Classes = a.Classes
	}
	if step.Action == "config.restore" && step.Params["file"] == "" {
		for _, s := range slices.Backward(run.Steps) {
			if s.Direction == DirectionForward && s.Action == "config.apply" && s.DeviceID == step.DeviceID &&
				s.PlanStep == step.PlanStep && s.Params["backup_id"] == step.Params["backup_id"] && s.Receipt != nil &&
				s.Receipt.After != nil && s.Receipt.After.Config[configPath(s)] == step.Params["expect"] {
				step.Params["file"] = s.Params["file"]
				break
			}
		}
	}
	err := tx.QueryRow(ctx, `SELECT probes FROM change_run_steps WHERE id=$1`, record.ID).Scan(&step.Probes)
	return step, err
}

func changesInFlight(run Run) bool {
	return slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
		return s.Action != "" && (s.Status == StepDispatched || s.Status == StepUnknown)
	})
}

func activeElsewhere(ctx context.Context, tx pgx.Tx, runID, deviceID int64) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM change_run_steps
		WHERE run_id <> $1 AND device_id=$2 AND phase='change' AND status IN ('dispatched','unknown'))`, runID, deviceID).Scan(&busy)
	return busy, err
}

func (m *Module) queueAdvance(ctx context.Context, tx pgx.Tx, id int64, when time.Time) error {
	return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, &jobs.InsertOpts{ScheduledAt: when})
}

func (m *Module) observe(ctx context.Context, tx pgx.Tx, run Run, step StepRecord) error {
	now := m.now()
	if step.DispatchedAt == nil {
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET status='dispatched', dispatched_at=$2 WHERE id=$1`, step.ID, now); err != nil {
			return err
		}
		if err := auditStep(ctx, tx, step, StepDispatched, "", "system", ""); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, now.Add(time.Duration(run.Plan.ObserveSeconds)*time.Second))
	}
	end := step.DispatchedAt.Add(time.Duration(run.Plan.ObserveSeconds) * time.Second)
	if now.Before(end) {
		return m.queueAdvance(ctx, tx, run.ID, end)
	}
	var findings []ProbeFinding
	ok := true
	for _, p := range run.Plan.Steps {
		if p.Seq >= step.Seq || p.Role != step.Role || p.Phase != changeskill.PhaseVerify {
			continue
		}
		result, passed := m.evalProbes(ctx, run, p)
		findings = append(findings, result...)
		ok = ok && passed
		if !ok {
			break
		}
	}
	return m.recordProbe(ctx, tx, run, step, findings, ok)
}

func (m *Module) recordProbe(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, findings []ProbeFinding, ok bool) error {
	column := "pre"
	if step.Phase == PhaseObserve || step.Phase == changeskill.PhaseVerify {
		column = "post"
	}
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET `+column+`=$2 WHERE id=$1`, step.ID, findings); err != nil {
		return err
	}
	if ok {
		if err := setStepStatus(ctx, tx, step, StepSucceeded, "", "system", ""); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	}
	reason := ReasonProbeFailed
	if column == "post" {
		reason = ReasonVerifyFailed
		if hasWritten(run) {
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
		}
	}
	if err := setStepStatus(ctx, tx, step, StepFailed, reason, "system", ""); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, failedDirection(step), reason, "system", true)
}

func (m *Module) fileStep(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, p PlannedStep) error {
	pre := hostCheck(run, step.DeviceID)
	now := m.now()
	if pre.At.IsZero() || now.Sub(pre.At) > m.opts.PrecheckMaxAge {
		return m.queue.InsertTx(ctx, tx, precheckArgs{RunID: run.ID, DeviceID: step.DeviceID}, nil)
	}
	if !pre.OK {
		detail := ""
		if len(pre.Reasons) > 0 {
			detail = pre.Reasons[0].Reason
		}
		if step.Direction == DirectionRollback {
			return m.stopRollback(ctx, tx, run, step, rollbackReason(pre), detail)
		}
		return refuseStep(ctx, tx, run, step, StepRefused, ReasonPrecheckStale, detail)
	}
	expiresAt := earlierTime(now.Add(m.opts.StepApprovalTTL), run.executionDeadline())
	if step.Direction == DirectionRollback {
		skip, backupExpiry, reason := checkRollbackStep(run, step, p, pre, now)
		if reason != "" {
			return m.stopRollback(ctx, tx, run, step, reason, "")
		}
		if skip {
			if err := setStepStatus(ctx, tx, step, StepSkipped, "", "system", "already_restored"); err != nil {
				return err
			}
			return m.queueAdvance(ctx, tx, run.ID, time.Time{})
		}
		if !backupExpiry.IsZero() {
			expiresAt = earlierTime(expiresAt, backupExpiry)
		}
	}
	if step.Direction == DirectionForward && step.Action == "package.switch_version" && pre.Result != nil &&
		slices.ContainsFunc(pre.Result.Actions, func(f edgeproto.ChangeActionFinding) bool {
			return f.Key == strconv.Itoa(step.Seq) && f.OK && f.AlreadyAt && edgeproto.VersionMatches(f.InstalledVersion, p.Params["to_version"])
		}) {
		// A host already at the target has no artifact to approve. Recheck that
		// fact at this step and still run the frozen post-change verification.
		probe := ResolvedProbe{ID: "already_target", ExpectVersion: p.Params["to_version"], Probe: edgeproto.ChangeProbe{
			Key: "already_target", Kind: changeskill.ProbePackage, Package: p.Params["package"],
		}}
		findings, ok := m.evalProbes(ctx, run, PlannedStep{DeviceID: step.DeviceID, Probes: []ResolvedProbe{probe}})
		if !ok {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonPrecheckStale, ReasonSourceVersion)
		}
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET already_at=TRUE, post=$2 WHERE id=$1`, step.ID, findings); err != nil {
			return err
		}
		if err := setStepStatus(ctx, tx, step, StepSucceeded, "", "system", "already_target"); err != nil {
			return err
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	}
	params, expect, reason := BindRuntime(p, pre, run.Steps)
	if reason != "" {
		return refuseStep(ctx, tx, run, step, StepRefused, reason, "")
	}
	commands, err := actioncatalog.ChangeSteps(step.Action, params)
	if err != nil {
		return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, "invalid_params")
	}
	if params == nil {
		params = map[string]string{}
	}
	step.Params, step.ParamsDigest = params, ParamsDigest(step.Action, params)
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET params=$2, params_digest=$3, pre=$4 WHERE id=$1`, step.ID, params, step.ParamsDigest, expect); err != nil {
		return err
	}
	if run.Mode == ModeGroup && run.GroupRequestID != nil && groupableStep(step) {
		eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return err
		}
		group, err := readChangeApproval(ctx, tx, *run.GroupRequestID)
		if err != nil {
			return err
		}
		if eligibility.Eligible && groupBound(run, step, group) && approvalInTime(run, group, m.now()) {
			step.RequestID = &group.ID
			if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET request_id=$2 WHERE id=$1`, step.ID, group.ID); err != nil {
				return err
			}
			if err := setStepStatus(ctx, tx, step, StepApproved, "", "system", ""); err != nil {
				return err
			}
			return m.queue.InsertTx(ctx, tx, dispatchArgs{StepID: step.ID}, dispatchOpts)
		}
	}
	var rollback string
	for _, r := range run.Plan.Rollback {
		if step.Direction == DirectionForward && r.ForSeq == step.Seq {
			rollback = cmp.Or(r.Manual, r.Action)
			break
		}
	}
	if step.Direction == DirectionRollback {
		rollback = step.Action
	}
	registered, _ := actioncatalog.Lookup(step.Action)
	view := actions.ChangeView{RunID: run.ID, StepID: step.ID, SkillName: run.SkillName, Revision: run.Revision,
		Digest: run.Digest, Role: step.Role, Seq: step.Seq, Direction: step.Direction, Attempt: step.Attempt,
		FromVersion: run.FromVersion, ToVersion: run.ToVersion, Classes: registered.Classes, Rollback: rollback,
		Precheck: map[string]any{"at": pre.At, "ok": pre.OK, "result": pre.Result, "skill_ops": pre.SkillOps}}
	request, err := m.approvals.FileChangeStep(ctx, tx, actions.ChangeStepProposal{
		Requester: auth.User{ID: run.RequestedID, Username: run.RequestedBy}, DeviceID: step.DeviceID, DeviceName: step.DeviceName,
		Action: step.Action, Params: params, Steps: commands, Reason: run.SkillName,
		ExpiresAt: expiresAt, View: view,
	})
	if err != nil {
		return err
	}
	step.RequestID = &request.ID
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET request_id=$2 WHERE id=$1`, step.ID, request.ID); err != nil {
		return err
	}
	return setStepStatus(ctx, tx, step, StepAwaitingApproval, "", "system", "")
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func setStepStatus(ctx context.Context, tx pgx.Tx, step StepRecord, status, reason, actor, detail string) error {
	_, err := tx.Exec(ctx, `UPDATE change_run_steps SET status=$2, reason=$3,
		finished_at=CASE WHEN $2 IN ('waiting','awaiting_approval','approved','dispatched') THEN NULL ELSE COALESCE(finished_at,now()) END WHERE id=$1`,
		step.ID, status, reason)
	if err != nil {
		return err
	}
	return auditStep(ctx, tx, step, status, reason, actor, detail)
}

func auditStep(ctx context.Context, tx pgx.Tx, step StepRecord, status, reason, actor, detail string) error {
	return auditRun(ctx, tx, actor, "step", step.RunID, map[string]any{"step_id": step.ID, "seq": step.Seq,
		"direction": step.Direction, "attempt": step.Attempt, "device_id": step.DeviceID, "status": status, "reason": reason,
		"detail": detail, "request_id": step.RequestID, "op_id": step.OpID, "action": step.Action, "params_digest": step.ParamsDigest})
}

func refuseStep(ctx context.Context, tx pgx.Tx, run Run, step StepRecord, status, reason, detail string) error {
	if err := setStepStatus(ctx, tx, step, status, reason, "system", detail); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, RunPaused, reason, "system", false)
}

func failedDirection(step StepRecord) string {
	if step.Direction == DirectionRollback {
		return RunRollbackFailed
	}
	return RunFailed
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
	var step StepRecord
	var request edgeproto.ChangeRunParams
	recovering := false
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var runID int64
		if err := tx.QueryRow(ctx, `SELECT run_id FROM change_run_steps WHERE id=$1`, stepID).Scan(&runID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		run, err := m.loadRun(ctx, tx, runID, true)
		if err != nil {
			return err
		}
		for _, s := range run.Steps {
			if s.ID == stepID {
				step = s
				break
			}
		}
		if step.Action == "" {
			return nil
		}
		if step.Status == StepDispatched {
			recovering = true
			return nil
		}
		if step.Status != StepApproved || (run.Status != RunRunning && run.Status != RunRollingBack) ||
			changesInFlight(run) {
			return nil
		}
		direction := DirectionForward
		if run.Status == RunRollingBack {
			direction = DirectionRollback
		}
		for _, s := range currentSteps(run, direction) {
			if s.Status == StepSucceeded || s.Status == StepSkipped {
				continue
			}
			if s.ID != step.ID {
				return nil
			}
			break
		}
		if step.Direction != direction {
			return nil
		}
		now := m.now()
		if !now.Before(run.executionDeadline()) {
			return expireRun(ctx, tx, run)
		}
		if step.Direction == DirectionRollback && step.Action == "config.restore" {
			_, backup := rollbackRestoreSource(run, step)
			if reason := restorePointReason(backup, now); reason != "" {
				return m.stopRollback(ctx, tx, run, step, reason, "")
			}
		}
		if step.RequestID == nil || step.ParamsDigest == "" || step.ParamsDigest != ParamsDigest(step.Action, step.Params) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		approval, err := readChangeApproval(ctx, tx, *step.RequestID)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if err != nil {
			return err
		}
		group := approval.Action == actions.ActionChangeGroup
		bound := stepBound(run, step, approval)
		if group {
			bound = groupBound(run, step, approval) && stepMatchesPlan(run, step)
		}
		if !bound || approval.DecidedByID == nil || *approval.DecidedByID == run.RequestedID {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if approval.Status == actions.StatusCancelled || approval.Status == actions.StatusRejected {
			reason := ReasonApprovalCancelled
			if approval.Status == actions.StatusRejected {
				reason = ReasonRejected
			}
			return refuseStep(ctx, tx, run, step, StepCancelled, reason, "")
		}
		if approval.Status == actions.StatusExpired || approval.Status == actions.StatusApproved && !approvalInTime(run, approval, m.now()) {
			if approval.Status == actions.StatusApproved {
				if err := expireApproval(ctx, tx, approval); err != nil {
					return err
				}
			}
			return refuseStep(ctx, tx, run, step, StepExpired, ReasonApprovalExpired, "")
		}
		if approval.Status != actions.StatusApproved {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		if group {
			eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
			if err != nil {
				return err
			}
			if !eligibility.Eligible {
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonApprovalCancelled, ReasonNotEligible)
			}
		}
		digest, _, err := changeskill.ReadRevisionDigest(ctx, tx, run.RevisionID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if digest != run.Digest || PlanDigest(run.Plan) != run.PlanDigest {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonDigestChanged, "")
		}
		hosts, err := m.devs.Devices(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(hosts, func(d devices.Device) bool { return d.ID == step.DeviceID })
		if i < 0 {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, ReasonDeviceMissing)
		}
		d := hosts[i]
		if detail := deviceChangeReason(d); detail != "" {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, detail)
		}
		if detail := d.Facts.Scope.Check(step.Action, step.Params); detail != "" {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, detail)
		}
		scopeDigest := devicePlanScope(run, d)
		if !slices.ContainsFunc(run.Plan.Roles, func(role RoleBinding) bool {
			return role.Role == step.Role && slices.ContainsFunc(role.Devices, func(bound BoundDevice) bool {
				return bound.ID == step.DeviceID && bound.ScopeDigest == scopeDigest
			})
		}) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonNotAllowed, ReasonBindingMismatch)
		}
		commands, err := actioncatalog.ChangeSteps(step.Action, step.Params)
		if err != nil || !group && !reflect.DeepEqual(commands, approval.Steps) {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, "")
		}
		var expect edgeproto.ChangeExpect
		if len(step.Pre) == 0 || json.Unmarshal(step.Pre, &expect) != nil {
			return refuseStep(ctx, tx, run, step, StepRefused, ReasonBindingMismatch, ReasonPrecheckStale)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('picus.action.device',$1))`, step.DeviceID); err != nil {
			return err
		}
		busy, err := activeElsewhere(ctx, tx, run.ID, step.DeviceID)
		if err != nil {
			return err
		}
		if busy {
			return m.retryDispatch(ctx, tx, step, 3*time.Second)
		}
		if group {
			var terminal bool
			if err := tx.QueryRow(ctx, `SELECT COALESCE(bool_or(status='running'),FALSE),
				COALESCE(bool_or(action=$2 AND status='approved' AND execute_by>clock_timestamp()),FALSE)
				FROM action_requests WHERE device_id=$1`, step.DeviceID, actions.ActionTerminal).Scan(&busy, &terminal); err != nil {
				return err
			}
			if terminal {
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonTerminalOpen, "")
			}
			if busy {
				return m.retryDispatch(ctx, tx, step, 3*time.Second)
			}
		} else {
			_, err := actions.ClaimChangeStep(ctx, tx, approval.ID)
			var refusal *actions.Error
			switch {
			case actions.IsChangeDeviceBusy(err):
				return m.retryDispatch(ctx, tx, step, 3*time.Second)
			case errors.Is(err, actions.ErrTerminalOpen):
				return refuseStep(ctx, tx, run, step, StepRefused, ReasonTerminalOpen, "")
			case errors.As(err, &refusal) && refusal.Code == "expired":
				return refuseStep(ctx, tx, run, step, StepExpired, ReasonApprovalExpired, "")
			case err != nil:
				return err
			}
		}
		if step.Direction == DirectionRollback && !slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
			return s.Direction == DirectionRollback && s.Action != "" && s.DispatchedAt != nil
		}) {
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, "rollback"); err != nil {
				return err
			}
		}
		if step.OpID == "" {
			step.OpID = m.newOpID()
		}
		if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET op_id=$2, dispatched_at=clock_timestamp() WHERE id=$1`, step.ID, step.OpID); err != nil {
			return err
		}
		if err := setStepStatus(ctx, tx, step, StepDispatched, "", "system", ""); err != nil {
			return err
		}
		request = edgeproto.ChangeRunParams{OpID: step.OpID, RunID: run.ID, StepID: step.ID, Attempt: step.Attempt,
			Action: step.Action, Params: step.Params, Steps: commands, Expect: expect,
			NotAfter: approvalDeadline(run, approval), BackupRetentionDays: m.opts.BackupRetentionDays}
		return nil
	})
	if err != nil || !recovering && request.OpID == "" {
		return err
	}
	var status, reason, detail string
	var receipt *edgeproto.ChangeReceipt
	if recovering {
		ledger, callErr := m.readOp(ctx, step)
		status, reason = StepUnknown, ReasonNoAnswer
		if callErr == nil {
			switch ledger.Status {
			case edgeproto.ChangeInProgress:
				return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return m.retryDispatch(ctx, tx, step, 10*time.Second) })
			case edgeproto.ChangeSucceeded, edgeproto.ChangeFailed, edgeproto.ChangeRefused:
				status, reason, detail = changeReceiptOutcome(ledger)
				receipt = ledger
			case edgeproto.ChangeUnknown:
				receipt = ledger
			}
		}
	} else {
		callCtx, cancel := context.WithTimeout(ctx, edgeCallTimeout)
		var raw json.RawMessage
		var callErr error
		if !m.now().Before(request.NotAfter) {
			callErr = &devices.EdgeError{Message: ReasonApprovalExpired}
		} else {
			raw, callErr = m.devs.Call(callCtx, step.DeviceID, edgeproto.MethodChangeRun, request)
		}
		cancel()
		status, reason, detail, receipt = classifyChangeForOp(step.OpID, raw, callErr)
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return m.recordDispatch(recordCtx, step, receipt, status, reason, detail)
}

// classifyChange turns the Edge's answer into the step outcome (status, reason, detail).
func classifyChange(raw []byte, callErr error) (status, reason, detail string, receipt *edgeproto.ChangeReceipt) {
	var refusal *devices.EdgeError
	switch {
	case errors.Is(callErr, devices.ErrNotConnected):
		return StepRefused, ReasonEdgeRefused, ReasonDeviceOffline, nil
	case errors.Is(callErr, devices.ErrEdgeOutdated), errors.Is(callErr, devices.ErrServerOutdated):
		return StepRefused, ReasonEdgeRefused, ReasonEdgeOutdated, nil
	case errors.Is(callErr, devices.ErrRequestNotSent):
		return StepRefused, ReasonEdgeRefused, "request_not_sent", nil
	case errors.As(callErr, &refusal):
		return StepRefused, ReasonEdgeRefused, cmp.Or(refusal.Message, refusal.Code), nil
	case callErr != nil:
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt == nil || !changeOpIDPattern.MatchString(receipt.OpID) {
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	status, reason, detail = changeReceiptOutcome(receipt)
	return status, reason, detail, receipt
}

var changeOpIDPattern = regexp.MustCompile(edgeproto.OpIDPattern)

func classifyChangeForOp(opID string, raw []byte, callErr error) (string, string, string, *edgeproto.ChangeReceipt) {
	status, reason, detail, receipt := classifyChange(raw, callErr)
	if receipt != nil && receipt.OpID != opID {
		return StepUnknown, ReasonNoAnswer, "", nil
	}
	return status, reason, detail, receipt
}

func changeReceiptOutcome(receipt *edgeproto.ChangeReceipt) (string, string, string) {
	switch receipt.Status {
	case edgeproto.ChangeSucceeded:
		if receipt.Result.ExitCode == 0 && !receipt.Result.TimedOut {
			return StepSucceeded, "", ""
		}
	case edgeproto.ChangeFailed:
		return StepFailed, ReasonStepFailed, receipt.Reason
	case edgeproto.ChangeRefused:
		return StepRefused, ReasonEdgeRefused, receipt.Reason
	}
	return StepUnknown, ReasonNoAnswer, ""
}

func readChangeApproval(ctx context.Context, tx pgx.Tx, id int64) (actions.Request, error) {
	var req actions.Request
	err := tx.QueryRow(ctx, `SELECT id, source, origin_kind, origin_id, device_id, action, params, steps, status,
		requested_by_id, decided_by_id, execute_by, expires_at, change FROM action_requests WHERE id=$1 FOR UPDATE`, id).Scan(
		&req.ID, &req.Source, &req.OriginKind, &req.OriginID, &req.DeviceID, &req.Action, &req.Params, &req.Steps, &req.Status,
		&req.RequestedByID, &req.DecidedByID, &req.ExecuteBy, &req.ExpiresAt, &req.Change)
	return req, err
}

func groupableStep(step StepRecord) bool {
	action, ok := actioncatalog.Lookup(step.Action)
	return ok && action.SupportsChange() && !action.PerHostAlways() && step.Approval == ApprovalGroupable && step.Direction == DirectionForward
}

func approvalForRun(run Run, req actions.Request) bool {
	return req.Source == actions.SourceChangeRun && req.OriginKind == actions.OriginChangeRun &&
		req.OriginID != nil && *req.OriginID == run.ID && req.RequestedByID != nil && *req.RequestedByID == run.RequestedID &&
		req.Change != nil && req.Change.RunID == run.ID && req.Change.Digest == run.Digest
}

func stepBound(run Run, step StepRecord, req actions.Request) bool {
	return approvalForRun(run, req) && req.Change.StepID == step.ID && req.Change.Seq == step.Seq &&
		req.Change.Direction == step.Direction && req.Change.Attempt == step.Attempt && req.DeviceID == step.DeviceID &&
		req.Action == step.Action && ParamsDigest(req.Action, req.Params) == step.ParamsDigest
}

func groupBound(run Run, step StepRecord, req actions.Request) bool {
	return run.Mode == ModeGroup && run.GroupRequestID != nil && *run.GroupRequestID == req.ID && groupableStep(step) &&
		step.Attempt == 1 && approvalForRun(run, req) && req.Action == actions.ActionChangeGroup && req.DeviceID == 0 &&
		slices.ContainsFunc(req.Change.Group, func(item actions.ChangeGroupItem) bool {
			return item.StepID == step.ID && item.DeviceID == step.DeviceID && item.Seq == step.Seq && item.Action == step.Action
		})
}

func stepMatchesPlan(run Run, step StepRecord) bool {
	for _, planned := range run.Plan.Steps {
		if planned.Seq == step.Seq {
			return planned.Action == step.Action && planned.DeviceID == step.DeviceID && planned.Approval == ApprovalGroupable &&
				len(planned.Classes) == 0 && maps.Equal(planned.Params, step.Params)
		}
	}
	return false
}

func approvalDeadline(run Run, req actions.Request) time.Time {
	if req.ExecuteBy == nil {
		return time.Time{}
	}
	return earlierTime(run.executionDeadline(), earlierTime(req.ExpiresAt, *req.ExecuteBy))
}

func approvalInTime(run Run, req actions.Request, now time.Time) bool {
	return req.Status == actions.StatusApproved && now.Before(approvalDeadline(run, req))
}

func expireApproval(ctx context.Context, tx pgx.Tx, req actions.Request) error {
	if _, err := tx.Exec(ctx, `UPDATE action_requests SET status='expired', error_code=$2, finished_at=now() WHERE id=$1`,
		req.ID, ReasonApprovalExpired); err != nil {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, "system", "action.expire", "action_request:"+strconv.FormatInt(req.ID, 10),
		map[string]any{"reason": ReasonApprovalExpired, "run_id": req.OriginID})
}

func (m *Module) retryDispatch(ctx context.Context, tx pgx.Tx, step StepRecord, delay time.Duration) error {
	return m.queue.InsertTx(ctx, tx, dispatchArgs{StepID: step.ID}, &jobs.InsertOpts{
		MaxAttempts: dispatchOpts.MaxAttempts, ScheduledAt: m.now().Add(delay),
	})
}

func (m *Module) recordDispatch(ctx context.Context, step StepRecord, receipt *edgeproto.ChangeReceipt, status, reason, detail string) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		run, err := m.loadRun(ctx, tx, step.RunID, true)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(run.Steps, func(s StepRecord) bool { return s.ID == step.ID })
		if i < 0 || run.Steps[i].Status != StepDispatched || run.Steps[i].OpID != step.OpID {
			return nil
		}
		step = run.Steps[i]
		if status == StepSucceeded && !satisfiesWrite(run, step, receipt) {
			status, reason = StepFailed, ReasonVerifyFailed
		}
		if err := storeChangeResult(ctx, tx, step, receipt, status, reason, detail, "", ""); err != nil {
			return err
		}
		runStatus := ""
		if run.Status == RunCancelled {
			runStatus = RunCancelled
		}
		switch status {
		case StepUnknown:
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
			if runStatus == RunCancelled {
				reason = ReasonApprovalCancelled
			}
			runStatus = RunUnknown
		case StepFailed:
			if err := ResetEligibility(ctx, tx, run.ScopeKey, run.ID, reason); err != nil {
				return err
			}
			if runStatus == "" {
				runStatus = failedDirection(step)
			}
		case StepRefused:
			if runStatus == "" {
				if step.Direction == DirectionRollback {
					switch refusal := precheckReason(detail, ReasonEdgeRefused); refusal {
					case ReasonConfigBaseline, ReasonSourceVersion:
						return m.stopRollback(ctx, tx, run, step, ReasonExternalChange, detail)
					case ReasonBackupMissing, ReasonBackupExpired, ReasonBackupMismatch:
						return m.stopRollback(ctx, tx, run, step, refusal, detail)
					case ReasonArtifact:
						return m.stopRollback(ctx, tx, run, step, ReasonRollbackManual, detail)
					}
				}
				runStatus = RunPaused
			}
		}
		if runStatus != "" {
			return setRunStatus(ctx, tx, run.ID, runStatus, reason, "system", terminalRun(runStatus))
		}
		return m.queueAdvance(ctx, tx, run.ID, time.Time{})
	})
}

func satisfiesWrite(run Run, step StepRecord, receipt *edgeproto.ChangeReceipt) bool {
	if receipt == nil || receipt.OpID != step.OpID {
		return false
	}
	switch step.Action {
	case "package.switch_version":
		return receipt.After != nil && edgeproto.VersionMatches(receipt.After.InstalledVersion, step.Params["to_version"])
	case "config.backup":
		return receipt.Backup != nil && actioncatalog.BackupIDPattern.MatchString(receipt.Backup.ID) &&
			receipt.Backup.Root == step.Params["root"] && len(receipt.Backup.Files) != 0 &&
			receipt.Backup.ExpiresAt.After(receipt.Backup.CreatedAt)
	case "config.apply":
		return receipt.After != nil && receipt.After.Config[configPath(step)] != ""
	case "config.restore":
		if receipt.After == nil {
			return false
		}
		for _, s := range slices.Backward(run.Steps) {
			if s.Direction != DirectionForward || s.Action != "config.apply" || s.DeviceID != step.DeviceID ||
				s.PlanStep != step.PlanStep || s.Params["backup_id"] != step.Params["backup_id"] {
				continue
			}
			if point := rollbackBackup(run, s, step.Params["backup_id"]); point != nil && len(point.Files) != 0 {
				return !slices.ContainsFunc(point.Files, func(file edgeproto.BackupFile) bool {
					return file.SHA256 == "" || receipt.After.Config[file.Path] != file.SHA256
				})
			}
		}
		return false
	case "service.reload", "service.restart":
		return receipt.After != nil && receipt.After.UnitActive == "active"
	}
	return true
}

func storeChangeResult(ctx context.Context, tx pgx.Tx, step StepRecord, receipt *edgeproto.ChangeReceipt, status, reason, detail, resolver, resolution string) error {
	var pre, post *edgeproto.ChangeState
	var backup *edgeproto.BackupReceipt
	alreadyAt := false
	outcome := actions.ChangeStepOutcome{Status: actions.StatusFailed, ErrorCode: reason}
	if receipt != nil {
		receipt.Result.Output, receipt.Result.Truncated = cleanChangeOutput(receipt.Result.Output, 32<<10, receipt.Result.Truncated)
		pre, post, backup, alreadyAt = receipt.Before, receipt.After, receipt.Backup, receipt.AlreadyAt
		if receipt.Status == edgeproto.ChangeSucceeded || receipt.Status == edgeproto.ChangeFailed {
			outcome.ExitCode = &receipt.Result.ExitCode
		}
		outcome.Output, outcome.Truncated = receipt.Result.Output, receipt.Result.Truncated
	}
	detail, _ = cleanChangeOutput(detail, 300, false)
	outcome.ErrorText = detail
	if _, err := tx.Exec(ctx, `UPDATE change_run_steps SET pre=COALESCE($2,pre), post=$3,
		receipt=$4, backup=$5, already_at=$6, resolved_by=$7, resolution=$8 WHERE id=$1`, step.ID, pre, post,
		receipt, backup, alreadyAt, resolver, resolution); err != nil {
		return err
	}
	actor := cmp.Or(resolver, "system")
	if err := setStepStatus(ctx, tx, step, status, reason, actor, detail); err != nil {
		return err
	}
	if step.RequestID == nil {
		return ErrState
	}
	var group bool
	if err := tx.QueryRow(ctx, `SELECT action=$2 FROM action_requests WHERE id=$1`, *step.RequestID, actions.ActionChangeGroup).Scan(&group); err != nil {
		return err
	}
	if group {
		return nil
	}
	switch status {
	case StepSucceeded:
		outcome.Status = actions.StatusSucceeded
	case StepUnknown:
		outcome.Status = actions.StatusUnknown
	}
	return actions.FinishChangeStep(ctx, tx, *step.RequestID, outcome, resolver)
}

func cleanChangeOutput(s string, maxBytes int, truncated bool) (string, bool) {
	s = strings.ReplaceAll(s, "\x00", "")
	s, _ = redact.String(s)
	if len(s) > maxBytes {
		s, truncated = s[:maxBytes], true
	}
	return strings.ToValidUTF8(s, ""), truncated
}

// sweep expires runs past their deadline and purges what is past retention (retention.go).
func (m *Module) sweep(ctx context.Context, now time.Time) error {
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id FROM change_runs r
			WHERE COALESCE(r.rollback_expires_at, r.expires_at) <= $1 AND r.finished_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM change_run_steps s WHERE s.run_id=r.id AND s.action<>'' AND s.status IN ('dispatched','unknown'))
			ORDER BY r.id LIMIT 500 FOR UPDATE SKIP LOCKED`, now)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range ids {
			run, err := m.loadRun(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if err := expireRun(ctx, tx, run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return m.Purge(ctx, now)
}

func expireRun(ctx context.Context, tx pgx.Tx, run Run) error {
	if err := closePending(ctx, tx, run, "system", StepSkipped, ReasonRunExpired); err != nil {
		return err
	}
	return setRunStatus(ctx, tx, run.ID, RunExpired, ReasonRunExpired, "system", true)
}

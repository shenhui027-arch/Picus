package changerun

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/changeskill"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/skillops"
)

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

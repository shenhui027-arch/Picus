package changerun

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/changeskill"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// StartRequest is what POST /api/v1/change-skills/{id}/runs takes.
type StartRequest struct {
	// Digest is the content digest the requester saw; a different published digest is refused.
	Digest      string `json:"digest"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	// Bindings maps each plan role to its devices, in the order they run.
	Bindings map[string][]int64 `json:"bindings"`
	// Params are values of the plan's parameters (PlanParam): enum values, ints in range. A
	// parameter with a Default may be omitted. from_version / to_version come from the fields above.
	Params      map[string]string `json:"params"`
	Environment string            `json:"environment"` // free label, <= 64 chars (prod, staging, ...)
	Note        string            `json:"note"`        // <= 500 chars
}

// RunPlan is the frozen plan of a run: every step of every host in order. Stored as change_runs.plan;
// its canonical JSON digest is change_runs.plan_digest.
type RunPlan struct {
	SkillName   string        `json:"skill_name"`
	Revision    int           `json:"revision"`
	Digest      string        `json:"content_digest"`
	Component   string        `json:"component"`
	Kind        string        `json:"kind"`
	FromVersion string        `json:"from_version"`
	ToVersion   string        `json:"to_version"`
	Roles       []RoleBinding `json:"roles"` // in Order
	// ObserveSeconds is the health window after each role's last verify (HandlingPlan.ObserveSeconds).
	ObserveSeconds int           `json:"observe_seconds"`
	Steps          []PlannedStep `json:"steps"`
	// Rollback is the plan's rollback per forward change step (changeskill.Plan.Rollback),
	// resolved for each host; used only by PlanRollback.
	Rollback []PlannedRollback `json:"rollback"`
}

// RoleBinding is one role and its devices.
type RoleBinding struct {
	Role    string        `json:"role"`
	Order   int           `json:"order"`
	Devices []BoundDevice `json:"devices"`
}

// BoundDevice is a device as bound when the run was created.
type BoundDevice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// ScopeDigest is the digest of the device's reported action scope parts this plan uses
	// (units, packages, config grants of the resolved files): part of the eligibility scope.
	ScopeDigest string `json:"scope_digest"`
	// ConfigRoots maps a plan path key (config_root) to the path it stands for on this device.
	ConfigRoots map[string]string `json:"config_roots,omitempty"`
}

// PlannedStep is one step on one device.
type PlannedStep struct {
	Seq      int    `json:"seq"`       // 1-based, run order
	PlanStep string `json:"plan_step"` // changeskill.PlanStep.ID
	Role     string `json:"role"`
	DeviceID int64  `json:"device_id"`
	Device   string `json:"device"`
	Phase    string `json:"phase"` // changeskill.Phase* or PhaseObserve
	Title    string `json:"title"`
	Action   string `json:"action,omitempty"`
	// Params are the plan params with {{param}} references substituted and path keys resolved
	// for the device; runtime params are bound later (BindRuntime).
	Params     map[string]string `json:"params,omitempty"`
	Probes     []ResolvedProbe   `json:"probes,omitempty"`
	Approval   string            `json:"approval"` // ApprovalPerStep / ApprovalGroupable / ApprovalNone
	Classes    []string          `json:"classes,omitempty"`
	SkipReason string            `json:"skip_reason,omitempty"`
	// DependsOn are seqs that must have succeeded first (the plan's depends_on on the same
	// device, the previous step of the device, and for the first step of a role every verify and
	// observe step of the roles before it).
	DependsOn []int `json:"depends_on,omitempty"`
}

// ResolvedProbe is a catalog probe resolved for a device (plan params substituted).
type ResolvedProbe struct {
	ID    string                `json:"id"`
	Probe edgeproto.ChangeProbe `json:"probe"` // what the Edge runs; Kind skill_op is run by the server
	// Op/OpParams for a skill_op probe (run through the skill tool path, not change.precheck).
	Op       string            `json:"op,omitempty"`
	OpParams map[string]string `json:"op_params,omitempty"`
	Field    string            `json:"field,omitempty"` // field selected by the catalog's skill_op probe
	// Expect: the version the probe must report in this phase (from_version before, to_version after),
	// or ExpectExit / ExpectEmpty from the catalog.
	ExpectVersion string `json:"expect_version,omitempty"`
	ExpectExit    *int   `json:"expect_exit,omitempty"`
	ExpectEmpty   bool   `json:"expect_empty,omitempty"`
	VersionProbe  bool   `json:"version_probe,omitempty"` // from Entry.Versions, including probes with no expected version string
}

// PlannedRollback is how one forward change step of one device is undone.
type PlannedRollback struct {
	ForSeq int               `json:"for_seq"`
	Action string            `json:"action,omitempty"`
	Params map[string]string `json:"params,omitempty"` // swap_versions applied
	Manual string            `json:"manual,omitempty"`
	None   string            `json:"none,omitempty"`
}

// BuildInput is everything BuildPlan reads; it does no I/O.
type BuildInput struct {
	Published changeskill.Published
	Entry     changeskill.Entry // the component's merged catalog entry
	Request   StartRequest
	Devices   []devices.Device // all devices (BuildPlan picks the bound ones)
}

// BuildPlan resolves a start request into the frozen run plan. It refuses (error, no plan):
// ErrNotExecutable (Published.Executable false, or a change step not executable), ErrBadVersionPair
// (incompatible with Plan.VersionPairs), ErrBadBinding (a role missing, fewer devices than MinNodes, a device
// twice, an unknown device, a role not in the plan), ErrBadParams (a value outside PlanParam).
// Device-level problems that a precheck would also find (offline, scope) are not refused here:
// the precheck reports them per host so the page can show them.
func BuildPlan(in BuildInput) (RunPlan, error) {
	published, request := in.Published, in.Request
	p := published.Plan
	if !published.Executable || len(p.Steps) == 0 {
		return RunPlan{}, ErrNotExecutable
	}
	switchesVersion := p.SwitchesVersion()
	versions, err := runVersions(p.VersionPairs, changeskill.VersionPair{From: request.FromVersion, To: request.ToVersion}, switchesVersion)
	if err != nil {
		return RunPlan{}, err
	}
	values := make(map[string]string, len(p.Params))
	paramKinds := make(map[string]string, len(p.Params))
	for _, param := range p.Params {
		value, provided := request.Params[param.Name]
		if !provided {
			value = param.Default
		}
		if param.Kind == changeskill.ParamVersion {
			var fixed string
			switch param.Name {
			case "from_version":
				fixed = versions.From
			case "to_version":
				fixed = versions.To
			}
			if fixed != "" {
				if provided && value != fixed {
					return RunPlan{}, fmt.Errorf("%w: %s", ErrBadParams, param.Name)
				}
				value = fixed
			}
		}
		if (value != "" || provided || param.Required) && !validRunParam(param, value) {
			return RunPlan{}, fmt.Errorf("%w: %s", ErrBadParams, param.Name)
		}
		values[param.Name], paramKinds[param.Name] = value, param.Kind
	}
	for name := range request.Params {
		if _, known := values[name]; !known {
			return RunPlan{}, fmt.Errorf("%w: %s", ErrBadParams, name)
		}
	}
	roles := slices.Clone(p.Roles)
	slices.SortStableFunc(roles, func(a, b changeskill.PlanRole) int { return cmp.Compare(a.Order, b.Order) })
	roleNames := make(map[string]bool, len(roles))
	for _, role := range roles {
		roleNames[role.Name] = true
	}
	for name := range request.Bindings {
		if !roleNames[name] {
			return RunPlan{}, fmt.Errorf("%w: %s", ErrBadBinding, name)
		}
	}
	roleSteps := make(map[string][]changeskill.PlanStep, len(roles))
	for _, step := range p.Steps {
		if !roleNames[step.Role] || !step.Executable || (step.Phase == changeskill.PhaseChange) != (step.Action != "") {
			return RunPlan{}, ErrNotExecutable
		}
		if step.Action == "" && len(step.Probes) == 0 {
			return RunPlan{}, ErrNotExecutable
		}
		if !switchesVersion && versions.From == "" && step.Action == "" {
			if step.Phase == changeskill.PhaseVersionCheck {
				continue
			}
			step.Probes = slices.DeleteFunc(slices.Clone(step.Probes), func(id string) bool {
				return slices.ContainsFunc(in.Entry.Versions, func(probe changeskill.Probe) bool { return probe.ID == id })
			})
			if len(step.Probes) == 0 {
				continue
			}
		}
		if step.Action == "config.apply" {
			edit, ok := p.ConfigEdits[step.ID]
			if !ok || edit.File != step.Params["file"] || edit.Format != step.Params["format"] || edit.Fields != step.Params["fields"] {
				return RunPlan{}, ErrNotExecutable
			}
		}
		roleSteps[step.Role] = append(roleSteps[step.Role], step)
	}
	byDevice := make(map[int64]devices.Device, len(in.Devices))
	for _, d := range in.Devices {
		byDevice[d.ID] = d
	}
	result := RunPlan{SkillName: published.SkillName, Revision: published.Revision, Digest: published.Digest,
		Component: published.Component, Kind: p.Kind, FromVersion: versions.From, ToVersion: versions.To}
	if i := slices.IndexFunc(in.Entry.Plans, func(plan changeskill.HandlingPlan) bool { return plan.Kind == p.Kind }); i >= 0 {
		result.ObserveSeconds = in.Entry.Plans[i].ObserveSeconds
	}
	seen := map[int64]bool{}
	rollbacks := make(map[string]changeskill.RollbackStep, len(p.Rollback))
	for _, step := range p.Rollback {
		rollbacks[step.ForStep] = step
	}
	var priorGates []int
	for i, role := range roles {
		ids, bound := request.Bindings[role.Name]
		steps := roleSteps[role.Name]
		if !bound || len(ids) < role.MinNodes || len(steps) != 0 && len(ids) == 0 && role.MinNodes > 0 {
			return RunPlan{}, fmt.Errorf("%w: %s", ErrBadBinding, role.Name)
		}
		if len(ids) == 0 {
			continue // an optional role left without hosts: its steps do not run
		}
		if slices.ContainsFunc(steps, func(s changeskill.PlanStep) bool { return s.Action != "" }) &&
			!slices.ContainsFunc(steps, func(s changeskill.PlanStep) bool { return s.Phase == changeskill.PhaseVerify }) {
			return RunPlan{}, ErrNotExecutable
		}
		binding := RoleBinding{Role: role.Name, Order: role.Order, Devices: make([]BoundDevice, 0, len(ids))}
		var verifies []int
		for n, id := range ids {
			d, known := byDevice[id]
			if !known || seen[id] || id <= 0 {
				return RunPlan{}, fmt.Errorf("%w: %s", ErrBadBinding, role.Name)
			}
			seen[id] = true
			roots := configRoots(in.Entry, d.Facts.Scope)
			hostSteps := steps
			if !switchesVersion && versions.From != "" && len(hostSteps) != 0 {
				hostSteps, err = ensureVersionCheck(hostSteps, in.Entry, role.Name, values, paramKinds, roots, versions.From)
				if err != nil {
					return RunPlan{}, err
				}
			}
			start := len(result.Steps)
			seqs := make(map[string]int, len(hostSteps))
			for k, step := range hostSteps {
				planned, err := resolvePlanStep(step, in.Entry, values, paramKinds, roots, result.FromVersion, result.ToVersion)
				if err != nil {
					return RunPlan{}, err
				}
				if planned.Action == "" && len(planned.Probes) == 0 {
					planned.SkipReason = ReasonVersionUnchecked
				}
				planned.Seq, planned.DeviceID, planned.Device = len(result.Steps)+1, d.ID, d.Name
				for _, dep := range step.DependsOn {
					if seq := seqs[dep]; seq != 0 {
						planned.DependsOn = append(planned.DependsOn, seq)
					}
				}
				if k > 0 {
					planned.DependsOn = append(planned.DependsOn, planned.Seq-1)
				} else if n == 0 {
					planned.DependsOn = append(planned.DependsOn, priorGates...)
				}
				slices.Sort(planned.DependsOn)
				planned.DependsOn = slices.Compact(planned.DependsOn)
				seqs[step.ID] = planned.Seq
				result.Steps = append(result.Steps, planned)
				if planned.Phase == changeskill.PhaseVerify {
					verifies = append(verifies, planned.Seq)
				}
				if r, ok := rollbacks[step.ID]; ok {
					params := resolveStepParams(r.Params, values, paramKinds, roots)
					if r.Action == "package.switch_version" {
						if params == nil {
							params = make(map[string]string)
						}
						params["package"] = planned.Params["package"]
						params["from_version"], params["to_version"] = planned.Params["to_version"], planned.Params["from_version"]
					}
					result.Rollback = append(result.Rollback, PlannedRollback{ForSeq: planned.Seq, Action: r.Action, Params: params, Manual: r.Manual, None: r.None})
				}
			}
			binding.Devices = append(binding.Devices, BoundDevice{ID: d.ID, Name: d.Name, ConfigRoots: roots,
				ScopeDigest: ScopeDigest(d.Facts.Scope, result.Steps[start:])})
		}
		result.Roles = append(result.Roles, binding)
		priorGates = append(priorGates, verifies...)
		if i < len(roles)-1 && len(verifies) != 0 {
			seq := len(result.Steps) + 1
			result.Steps = append(result.Steps, PlannedStep{Seq: seq, PlanStep: PhaseObserve, Role: role.Name,
				Phase: PhaseObserve, Approval: ApprovalNone, DependsOn: verifies})
			priorGates = append(priorGates, seq)
		}
	}
	return result, nil
}

func runVersions(pairs []changeskill.VersionPair, requested changeskill.VersionPair, switchesVersion bool) (changeskill.VersionPair, error) {
	if switchesVersion {
		if requested.From != requested.To && slices.Contains(pairs, requested) {
			return requested, nil
		}
	} else {
		if len(pairs) == 0 && (requested.From == "" || requested.To == "" || requested.From == requested.To) {
			return changeskill.VersionPair{}, nil
		}
		for _, pair := range pairs {
			// Older config plans could carry different source and target labels. The installed
			// version before the recorded change is the assertion for a run that stays on it.
			current := cmp.Or(pair.From, pair.To)
			if requested == pair || (requested.From == "" || requested.From == current) && (requested.To == "" || requested.To == current) {
				return changeskill.VersionPair{From: current, To: current}, nil
			}
		}
	}
	return changeskill.VersionPair{}, ErrBadVersionPair
}

// Ensure each configuration host has a version assertion or a recorded skip.
func ensureVersionCheck(steps []changeskill.PlanStep, entry changeskill.Entry, role string, values, kinds, roots map[string]string, version string) ([]changeskill.PlanStep, error) {
	check := changeskill.PlanStep{ID: changeskill.PhaseVersionCheck, Role: role, Phase: changeskill.PhaseVersionCheck}
	for _, probe := range entry.Versions {
		check.Probes = append(check.Probes, probe.ID)
	}
	resolved, err := resolvePlanStep(check, entry, values, kinds, roots, version, version)
	if err != nil {
		return nil, err
	}
	usable := make(map[string]bool, len(resolved.Probes))
	check.Probes = check.Probes[:0]
	for _, probe := range resolved.Probes {
		available := versionProbeAvailable(probe)
		usable[probe.ID] = available
		if available {
			check.Probes = append(check.Probes, probe.ID)
		}
	}
	for _, step := range steps {
		if step.Phase == changeskill.PhaseVersionCheck {
			for _, id := range step.Probes {
				// A published version step can refer to a probe removed from the catalog.
				if _, known := usable[id]; !known {
					usable[id] = false
				}
			}
		}
	}
	filtered := slices.Clone(steps)
	hasAssertion := false
	emptyVersionStep := -1
	for i, step := range steps {
		filtered[i].Probes = slices.DeleteFunc(slices.Clone(step.Probes), func(id string) bool {
			available, versionProbe := usable[id]
			return versionProbe && !available
		})
		if step.Phase == changeskill.PhasePrecheck || step.Phase == changeskill.PhaseVersionCheck {
			hasAssertion = hasAssertion || slices.ContainsFunc(filtered[i].Probes, func(id string) bool { return usable[id] })
			if emptyVersionStep == -1 && step.Phase == changeskill.PhaseVersionCheck && len(filtered[i].Probes) == 0 {
				emptyVersionStep = i
			}
		}
	}
	if hasAssertion {
		return filtered, nil
	}
	if emptyVersionStep >= 0 {
		filtered[emptyVersionStep].Probes = check.Probes
		return filtered, nil
	}
	return append([]changeskill.PlanStep{check}, filtered...), nil
}

func versionProbeAvailable(probe ResolvedProbe) bool {
	switch probe.Probe.Kind {
	case changeskill.ProbePackage:
		return probe.Probe.Package != ""
	case changeskill.ProbeBinary:
		return probe.Probe.Path != "" && probe.Probe.Pattern != ""
	case changeskill.ProbeReleaseDir:
		return path.IsAbs(probe.Probe.Root) && probe.Probe.Glob != "" && probe.Probe.Pattern != ""
	case changeskill.ProbeSkillOp:
		for _, value := range probe.OpParams {
			if value == "" {
				return false
			}
		}
		return probe.Op != "" && probe.Field != ""
	default:
		return false
	}
}

func canCompareVersion(p changeskill.Probe) bool {
	return p.Kind != changeskill.ProbeSkillOp || p.Field != "" || p.Pattern != ""
}

func validRunParam(param changeskill.PlanParam, value string) bool {
	if value == "" {
		return false
	}
	if param.Kind == changeskill.ParamInt {
		n, err := strconv.Atoi(value)
		return err == nil && strconv.Itoa(n) == value && param.Min != nil && param.Max != nil && n >= *param.Min && n <= *param.Max
	}
	return slices.Contains(param.Values, value)
}

func configRoots(entry changeskill.Entry, scope *actioncatalog.Scope) map[string]string {
	if scope == nil {
		return nil
	}
	roots := make(map[string]string)
	for _, root := range entry.ConfigRoots {
		candidate := ""
		for _, raw := range root.Paths {
			dir := path.Clean(raw)
			if len(scope.ConfigGrantsUnder(dir)) == 0 {
				continue
			}
			if candidate != "" && dir != candidate {
				candidate = ""
				break
			}
			candidate = dir
		}
		if candidate != "" {
			roots[root.Key] = candidate
		}
	}
	return roots
}

func resolveStepParams(params, values, kinds, roots map[string]string) map[string]string {
	resolved := maps.Clone(params)
	for key, value := range params {
		if name, ok := strings.CutPrefix(value, "{{"); ok && strings.HasSuffix(name, "}}") {
			name = strings.TrimSuffix(name, "}}")
			value = values[name]
			if kinds[name] == changeskill.ParamPathKey && roots[value] != "" {
				value = roots[value]
			}
			resolved[key] = value
		}
	}
	return resolved
}

func resolvePlanStep(step changeskill.PlanStep, entry changeskill.Entry, values, kinds, roots map[string]string, from, to string) (PlannedStep, error) {
	result := PlannedStep{PlanStep: step.ID, Role: step.Role, Phase: step.Phase, Title: step.Title,
		Action: step.Action, Params: resolveStepParams(step.Params, values, kinds, roots), Approval: ApprovalNone}
	if step.Action != "" {
		action, ok := actioncatalog.Lookup(step.Action)
		if !ok || !action.SupportsChange() {
			return PlannedStep{}, ErrNotExecutable
		}
		validation := maps.Clone(result.Params)
		for _, param := range action.Params {
			if param.Runtime && result.Params[param.Name] != "" {
				return PlannedStep{}, fmt.Errorf("%w: %s", ErrBadParams, param.Name)
			}
			// An unresolved, catalogued path key is a host precheck failure.
			if param.Kind == actioncatalog.KindPath && slices.ContainsFunc(entry.ConfigRoots, func(root changeskill.ConfigRoot) bool {
				return root.Key == result.Params[param.Name]
			}) {
				validation[param.Name] = "/change-skill-validation"
			}
		}
		if _, err := actioncatalog.Steps(step.Action, validation); err != nil {
			return PlannedStep{}, ErrNotExecutable
		}
		if step.Action == "package.switch_version" && (result.Params["from_version"] != from || result.Params["to_version"] != to) {
			return PlannedStep{}, ErrBadVersionPair
		}
		result.Classes = action.Classes
		result.Approval = ApprovalGroupable
		if action.PerHostAlways() {
			result.Approval = ApprovalPerStep
		}
	}
	for _, id := range step.Probes {
		version := slices.IndexFunc(entry.Versions, func(p changeskill.Probe) bool { return p.ID == id })
		var p changeskill.Probe
		if version >= 0 {
			p = entry.Versions[version]
		} else if i := slices.IndexFunc(entry.Checks, func(p changeskill.Probe) bool { return p.ID == id }); i >= 0 {
			p = entry.Checks[i]
		} else {
			return PlannedStep{}, ErrNotExecutable
		}
		root := values[p.RootParam]
		if resolved := roots[root]; resolved != "" {
			root = resolved
		}
		glob := p.Glob
		if p.Kind == changeskill.ProbeReleaseDir {
			// A directory installation's granted config/ is beside its release files.
			if !path.IsAbs(root) && p.RootParam == "kafka_home" && path.Base(roots["config_root"]) == "config" {
				root = path.Dir(roots["config_root"])
			}
			if path.IsAbs(root) {
				subdir, file := path.Split(glob)
				root, glob = path.Join(root, subdir), file
			}
		}
		probe := ResolvedProbe{ID: p.ID, Probe: edgeproto.ChangeProbe{Key: p.ID, Kind: p.Kind,
			Package: values[p.PackageParam], Unit: values[p.UnitParam], Path: p.Path, Args: slices.Clone(p.Args),
			Root: root, Glob: glob, Pattern: p.Pattern}, Op: p.Op,
			OpParams: resolveStepParams(p.OpParams, values, kinds, roots), Field: p.Field, ExpectExit: p.ExpectExit,
			ExpectEmpty: p.ExpectEmpty, VersionProbe: version >= 0}
		if version >= 0 && canCompareVersion(p) {
			switch step.Phase {
			case changeskill.PhaseVersionCheck:
				probe.ExpectVersion = from
			case changeskill.PhasePrecheck:
				if from == to {
					probe.ExpectVersion = from
				}
			case changeskill.PhaseVerify:
				probe.ExpectVersion = to
			}
		}
		result.Probes = append(result.Probes, probe)
	}
	return result, nil
}

// PlanDigest is the sha256 (hex) of the plan's canonical JSON.
func PlanDigest(p RunPlan) string {
	return digestJSON(p)
}

// ParamsDigest is the sha256 (hex) of action + canonical params: what an approval binds.
func ParamsDigest(action string, params map[string]string) string {
	if len(params) == 0 {
		params = nil
	}
	return digestJSON(struct {
		Action string            `json:"action"`
		Params map[string]string `json:"params"`
	}{action, params})
}

func digestJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // Callers pass structs and maps of JSON-safe primitives.
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// BindRuntime fills the runtime params (actioncatalog.Param.Runtime) of a write step from the
// host's latest precheck and the receipts of the steps before it on the same device, and returns
// the Edge expectations to send with it. reason is non-empty when a value is missing: no
// succeeded config.backup before a config.apply -> ReasonBackupSpace when that backup was refused
// for space, else ReasonNotAllowed; a precheck without the artifact or digest -> ReasonPrecheckStale.
//
//	package.switch_version: artifact = precheck finding Artifact.SHA256; Expect{Package, FromVersion}
//	config.backup:          Expect.Config = precheck digests of the granted files under root
//	config.apply:           baseline = precheck digest of root/file; backup_id = the latest succeeded
//	                        config.backup (same root, same device, this run) receipt's ID; Expect.Config
//	config.restore:         backup_id, expect: given by PlanRollback (the forward step's backup and the
//	                        digest after the apply); Expect.Config binds every file in that point
//	service.reload/restart: Expect.Unit
func BindRuntime(step PlannedStep, precheck HostPrecheck, earlier []StepRecord) (params map[string]string, expect edgeproto.ChangeExpect, reason string) {
	params = maps.Clone(step.Params)
	if step.Action == "service.reload" || step.Action == "service.restart" {
		expect.Unit, _ = actioncatalog.NormalizeUnit(params["unit"])
		return params, expect, ""
	}
	if step.Action == "config.restore" {
		root, file, backupID, digest := params["root"], params["file"], params["backup_id"], params["expect"]
		if file == "" || backupID == "" || digest == "" {
			return params, expect, ReasonRollbackManual
		}
		filename := path.Join(root, file)
		var apply *StepRecord
		var point *edgeproto.BackupReceipt
		for i := range earlier {
			s := &earlier[i]
			if s.Direction == DirectionRollback || s.DeviceID != step.DeviceID || s.Params["root"] != root {
				continue
			}
			if s.Action == "config.backup" && s.Status == StepSucceeded && s.Backup != nil && s.Backup.ID == backupID {
				point = s.Backup
			}
			if s.Action == "config.apply" && s.Params["backup_id"] == backupID && s.Params["file"] == file &&
				s.Receipt != nil && s.Receipt.After != nil && s.Receipt.After.Config[filename] == digest &&
				(apply == nil || s.Seq > apply.Seq || s.Seq == apply.Seq && s.Attempt > apply.Attempt) {
				apply = s
			}
		}
		if apply == nil {
			return params, expect, ReasonRollbackManual
		}
		if apply.Receipt.Backup != nil && apply.Receipt.Backup.ID == backupID {
			point = apply.Receipt.Backup
		}
		if point == nil || point.Root != root || len(point.Files) == 0 {
			return params, expect, ReasonRollbackManual
		}
		expect.Config = make(map[string]string, len(point.Files))
		for _, f := range point.Files {
			post := apply.Receipt.After.Config[f.Path]
			if post == "" {
				return params, expect, ReasonRollbackManual
			}
			expect.Config[f.Path] = post
		}
		if expect.Config[filename] != digest {
			return params, expect, ReasonRollbackManual
		}
		delete(params, "file")
		return params, expect, ""
	}
	if step.Action != "package.switch_version" && step.Action != "config.backup" && step.Action != "config.apply" {
		return params, expect, ""
	}
	if precheck.Result == nil || precheck.DeviceID != 0 && precheck.DeviceID != step.DeviceID {
		return params, expect, ReasonPrecheckStale
	}
	key := strconv.Itoa(step.Seq)
	i := slices.IndexFunc(precheck.Result.Actions, func(f edgeproto.ChangeActionFinding) bool { return f.Key == key })
	if i < 0 || !precheck.Result.Actions[i].OK {
		return params, expect, ReasonPrecheckStale
	}
	finding := precheck.Result.Actions[i]
	switch step.Action {
	case "package.switch_version":
		if finding.Artifact == nil || finding.Artifact.SHA256 == "" {
			return params, expect, ReasonPrecheckStale
		}
		params["artifact"] = finding.Artifact.SHA256
		expect.Package, expect.FromVersion = params["package"], params["from_version"]
	case "config.backup", "config.apply":
		if len(finding.Config) == 0 {
			return params, expect, ReasonPrecheckStale
		}
		expect.Config = maps.Clone(finding.Config)
		if step.Action == "config.backup" {
			break
		}
		file := path.Join(params["root"], params["file"])
		baseline := finding.Config[file]
		if baseline == "" {
			return params, expect, ReasonPrecheckStale
		}
		var latest *StepRecord
		refusedForSpace := false
		for i := range earlier {
			s := &earlier[i]
			if s.DeviceID != step.DeviceID || s.Seq >= step.Seq || s.Direction == DirectionRollback || s.Action != "config.backup" || s.Params["root"] != params["root"] {
				continue
			}
			if s.Status != StepSucceeded {
				refusedForSpace = refusedForSpace || s.Reason == ReasonBackupSpace || s.Receipt != nil && s.Receipt.Reason == ReasonBackupSpace
				continue
			}
			if latest == nil || s.Seq > latest.Seq || s.Seq == latest.Seq && s.Attempt > latest.Attempt {
				latest = s
			}
		}
		if latest == nil {
			if refusedForSpace {
				return params, expect, ReasonBackupSpace
			}
			return params, expect, ReasonNotAllowed
		}
		backup := latest.Backup
		if backup == nil && latest.Receipt != nil {
			backup = latest.Receipt.Backup
		}
		if backup == nil || backup.ID == "" {
			return params, expect, ReasonNotAllowed
		}
		params["baseline"], params["backup_id"] = baseline, backup.ID
	}
	return params, expect, ""
}

// HostPrecheck is the precheck of one host (stored in change_runs.precheck, per device).
type HostPrecheck struct {
	DeviceID int64     `json:"device_id"`
	Device   string    `json:"device"`
	At       time.Time `json:"at"`
	OK       bool      `json:"ok"`
	// Reasons say why not OK (Reason* codes, with Detail per step key).
	Reasons []HostReason                    `json:"reasons,omitempty"`
	Result  *edgeproto.ChangePrecheckResult `json:"result,omitempty"`
	// SkillOps are the results of skill_op probes (run by the server).
	SkillOps []edgeproto.ChangeProbeResult `json:"skill_ops,omitempty"`
	// VerifyBaseline is the before-change finding for each verify probe on this host.
	VerifyBaseline []edgeproto.ChangeProbeResult `json:"verify_baseline,omitempty"`
}

// ProbeFinding is a run's persisted probe result, with an optional verification exemption.
type ProbeFinding struct {
	edgeproto.ChangeProbeResult
	Unavailable bool `json:"unavailable,omitempty"`
}

// HostReason is one refusal of a host's precheck.
type HostReason struct {
	Reason string `json:"reason"`
	Seq    int    `json:"seq,omitempty"`    // the planned step it is about
	Detail string `json:"detail,omitempty"` // the Edge's code, the scope reason
}

// StepRecord is a step row as the state machine reads it.
type StepRecord struct {
	ID           int64                    `json:"id"`
	RunID        int64                    `json:"run_id"`
	Seq          int                      `json:"seq"`
	Direction    string                   `json:"direction"`
	Attempt      int                      `json:"attempt"`
	PlanStep     string                   `json:"plan_step"`
	Role         string                   `json:"role"`
	DeviceID     int64                    `json:"device_id"`
	DeviceName   string                   `json:"device_name"`
	Phase        string                   `json:"phase"`
	Action       string                   `json:"action,omitempty"`
	Params       map[string]string        `json:"params,omitempty"`
	ParamsDigest string                   `json:"params_digest,omitempty"`
	Approval     string                   `json:"approval"`
	RequestID    *int64                   `json:"request_id,omitempty"`
	OpID         string                   `json:"op_id,omitempty"`
	Status       string                   `json:"status"`
	Reason       string                   `json:"reason,omitempty"`
	Pre          json.RawMessage          `json:"pre,omitempty"`
	Post         json.RawMessage          `json:"post,omitempty"`
	Receipt      *edgeproto.ChangeReceipt `json:"receipt,omitempty"`
	Backup       *edgeproto.BackupReceipt `json:"backup,omitempty"`
	AlreadyAt    bool                     `json:"already_at"`
	ResolvedBy   string                   `json:"resolved_by,omitempty"`
	Resolution   string                   `json:"resolution,omitempty"`
	CreatedAt    time.Time                `json:"created_at"`
	DispatchedAt *time.Time               `json:"dispatched_at,omitempty"`
	FinishedAt   *time.Time               `json:"finished_at,omitempty"`
}

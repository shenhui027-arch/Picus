package changerun

import (
	"encoding/json"
	"errors"
	"time"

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
	Params   map[string]string `json:"params,omitempty"`
	Probes   []ResolvedProbe   `json:"probes,omitempty"`
	Approval string            `json:"approval"` // ApprovalPerStep / ApprovalGroupable / ApprovalNone
	Classes  []string          `json:"classes,omitempty"`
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
	// Expect: the version the probe must report in this phase (from_version before, to_version after),
	// or ExpectExit / ExpectEmpty from the catalog.
	ExpectVersion string `json:"expect_version,omitempty"`
	ExpectExit    *int   `json:"expect_exit,omitempty"`
	ExpectEmpty   bool   `json:"expect_empty,omitempty"`
}

// PlannedRollback is how one forward change step of one device is undone.
type PlannedRollback struct {
	ForSeq int               `json:"for_seq"`
	Action string            `json:"action,omitempty"` // "" with Manual
	Params map[string]string `json:"params,omitempty"` // swap_versions applied
	Manual string            `json:"manual,omitempty"`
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
// (not in Plan.VersionPairs), ErrBadBinding (a role missing, fewer devices than MinNodes, a device
// twice, an unknown device, a role not in the plan), ErrBadParams (a value outside PlanParam).
// Device-level problems that a precheck would also find (offline, scope) are not refused here:
// the precheck reports them per host so the page can show them.
func BuildPlan(in BuildInput) (RunPlan, error) {
	// TODO(codex):
	//  1. Executable checks; version pair; params: every PlanParam resolved from Request.Params, its
	//     Default, or from/to version (ParamVersion params named from_version / to_version); enum
	//     values must be in Values, ints in Min..Max; unknown keys -> ErrBadParams.
	//  2. Roles in Order; Bindings must name exactly the plan's roles; len >= MinNodes (and >= 1 for
	//     a role with steps); devices exist; each device at most once in the run.
	//  3. For each role in order, for each device in its order, for each plan step of the role in
	//     plan order: a PlannedStep. Params: {{name}} -> value; ParamPathKey values -> the device's
	//     path for that key: the Entry.ConfigRoots paths whose file grants (device.Facts.Scope
	//     .ConfigFiles) exist on that device; none or two candidates -> keep the key unresolved and
	//     let the precheck report ReasonNotAllowed for that host. Approval: no action -> ApprovalNone;
	//     action with Classes (actioncatalog.Lookup(...).PerHostAlways()) -> ApprovalPerStep; else
	//     ApprovalGroupable. Probes: changeskill.Probe by id from Entry.Versions/Checks ->
	//     ResolvedProbe (version_check expects FromVersion; verify expects ToVersion for the
	//     version probes).
	//  4. After the last verify step of each role except the last role: one PhaseObserve step on
	//     no device (DeviceID 0) with ObserveSeconds from the Entry's HandlingPlan of Plan.Kind.
	//  5. DependsOn as documented on PlannedStep; Rollback from Plan.Rollback per device
	//     (swap_versions: package.switch_version from <-> to).
	//  6. BoundDevice.ScopeDigest = ScopeDigest(device scope, the actions/params of its steps).
	return RunPlan{}, errors.New("TODO(codex): BuildPlan")
}

// PlanDigest is the sha256 (hex) of the plan's canonical JSON.
func PlanDigest(p RunPlan) string {
	// TODO(codex): json.Marshal (struct field order is fixed, maps sorted), sha256 hex.
	return ""
}

// ParamsDigest is the sha256 (hex) of action + canonical params: what an approval binds.
func ParamsDigest(action string, params map[string]string) string {
	// TODO(codex): sha256 of json.Marshal(struct{Action; Params}).
	return ""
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
//	                        digest after the apply); Expect.Config = {file: expect}
//	service.reload:         Expect.Unit
func BindRuntime(step PlannedStep, precheck HostPrecheck, earlier []StepRecord) (params map[string]string, expect edgeproto.ChangeExpect, reason string) {
	// TODO(codex): as documented; never overwrite a non-runtime param.
	return nil, edgeproto.ChangeExpect{}, "TODO(codex)"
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

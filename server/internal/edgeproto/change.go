package edgeproto

import (
	"strings"
	"time"

	"picus/internal/actioncatalog"
)

// # Change runs (docs/设计/变更沉淀成技能.md §4 and §5, PR 3)
//
// A change run executes the ChangeOnly actions of package actioncatalog one step on one host at a
// time. It is a feature of its own, not more of "action": action.run is frozen (Edge-协议版本.md)
// and has no operation id, so an older Edge could not keep the "at most once" promise these
// actions need. An Edge declares FeatureChange only when it implements all three methods; a
// platform marks every step of a host whose Edge lacks it as not executable.
//
// change.precheck reads; it never writes. change.run writes, at most once per OpID: before any
// step runs the Edge records the OpID in its local ledger (state dir), and a later change.run with
// the same OpID returns the recorded receipt (Replayed) without running anything, whatever its
// content; one with the same OpID but other content is refused (op_conflict). change.op reads the
// ledger entry of an OpID: what the platform asks after an attempt ended without an answer.
//
// A refusal comes back as the response's error, a stable code: actions_disabled, change_only (an
// action.run of a ChangeOnly action), unknown_action, invalid_params:<name>, catalog_mismatch,
// unit_not_allowed, package_not_allowed, config_not_allowed, field_not_allowed,
// backup_not_allowed, op_conflict, op_invalid, approval_expired (NotAfter has passed),
// precondition:<ChangePrecondition*>, artifact_missing, artifact_mismatch, transaction_scope,
// backup_missing, backup_expired, backup_space, helper_unavailable, unsupported_platform, busy.
// A refusal means nothing was written; the ledger records it as refused so a repeat answers the same.
const (
	FeatureChange = "change"

	MethodChangePrecheck = "change.precheck"
	MethodChangeRun      = "change.run"
	MethodChangeOp       = "change.op"
)

// CapChange is the capability of the change actions: granted when --allow-actions is on and at
// least one change grant (packages, config files or units) is set; degraded if a grant's
// required service manager or helper is unavailable.
const CapChange = "change"

// OpIDPattern is the shape of an operation id: "op-" and 32 lowercase hex characters, made by the
// platform from a random source once per step attempt.
const OpIDPattern = `^op-[0-9a-f]{32}$`

// Receipt statuses (ChangeReceipt.Status).
const (
	ChangeSucceeded  = "succeeded"   // every step ran and ended 0
	ChangeFailed     = "failed"      // a step ran and failed; side effects possible, Before/After say what is known
	ChangeRefused    = "refused"     // nothing was written (a check refused it); Reason says why
	ChangeInProgress = "in_progress" // change.op only: the attempt is still running on the Edge
	// ChangeUnknown: the ledger has the OpID started but no end, and nothing of it is running any
	// more (the Edge or its helper died mid-way). Before/After are re-read now.
	ChangeUnknown = "unknown"
	ChangeNotSeen = "not_seen" // change.op only: the ledger has no such OpID; nothing ran
)

// Preconditions the Edge checks again just before writing (ChangePrecondition*, in a refusal
// "precondition:<name>").
const (
	ChangePreconditionVersion   = "source_version"  // installed version is not Expect.FromVersion
	ChangePreconditionBaseline  = "config_baseline" // a file's digest is not the Expect.Config one
	ChangePreconditionUnit      = "unit"            // the unit is not loaded / not allowed any more
	ChangePreconditionTerminal  = "terminal_open"   // a terminal window with write access is open on the host
	ChangePreconditionRunning   = "process_running" // a package manager or another change is running
	ChangePreconditionSpace     = "backup_space"    // not enough room for the restore point
	ChangePreconditionAlreadyAt = "already_target"  // already at the target state (reported, not refused: see Receipt.AlreadyAt)
)

// ChangeRunParams asks for one step attempt.
type ChangeRunParams struct {
	OpID    string `json:"op_id"`
	RunID   int64  `json:"run_id"`  // for the receipt and the Edge's log only
	StepID  int64  `json:"step_id"` // idem
	Attempt int    `json:"attempt"` // idem
	Action  string `json:"action"`
	// Params include the Runtime ones (actioncatalog.ChangeSteps).
	Params map[string]string `json:"params"`
	// Steps is what the approver saw. The Edge never runs it: it compares with its own ChangeSteps.
	Steps  []actioncatalog.Step `json:"steps"`
	Expect ChangeExpect         `json:"expect"`
	// NotAfter is the approval's execute_by: the Edge refuses to start later (approval_expired),
	// allowing ChangeClockSkew.
	NotAfter time.Time `json:"not_after"`
	// BackupRetentionDays is how long a restore point made by this attempt is kept
	// (application.yaml changes.backup_retention_days); the Edge writes the expiry into the receipt.
	BackupRetentionDays int `json:"backup_retention_days"`
}

// ChangeClockSkew is how far the Edge's clock may be behind the platform's when checking NotAfter.
const ChangeClockSkew = 2 * time.Minute

// ChangeExpect is the state the run's precheck saw and the approver approved; the Edge re-reads
// it before writing and refuses on any difference.
type ChangeExpect struct {
	Package     string `json:"package,omitempty"`
	FromVersion string `json:"from_version,omitempty"` // installed version or its upstream version
	// Config maps a granted file (absolute path) to its sha256 (hex) the precheck saw.
	Config map[string]string `json:"config,omitempty"`
	Unit   string            `json:"unit,omitempty"` // must be loaded and in the unit allowlist
}

// VersionMatches compares a version as read with the declared version. A declaration without
// epoch or release also accepts the upstream part of a distribution package version.
func VersionMatches(installed, want string) bool {
	if installed == "" || want == "" {
		return false
	}
	if installed == want {
		return true
	}
	if strings.ContainsAny(want, ":-") {
		return false
	}
	if epoch, version, ok := strings.Cut(installed, ":"); ok && epoch != "" && strings.Trim(epoch, "0123456789") == "" {
		installed = version
	}
	if i := strings.LastIndexByte(installed, '-'); i >= 0 {
		installed = installed[:i]
	}
	return installed == want
}

// ChangeState is what the Edge read of the target before or after an attempt.
type ChangeState struct {
	At               time.Time         `json:"at"`
	InstalledVersion string            `json:"installed_version,omitempty"`
	Config           map[string]string `json:"config,omitempty"` // path -> sha256
	UnitActive       string            `json:"unit_active,omitempty"`
}

// ChangeReceipt is the Edge's answer to change.run and change.op, and its ledger entry.
type ChangeReceipt struct {
	OpID     string `json:"op_id"`
	Status   string `json:"status"`           // Change* status
	Reason   string `json:"reason,omitempty"` // refusal code, or the failure reason (ActionReason*, timeout)
	Replayed bool   `json:"replayed"`         // answered from the ledger; nothing ran this time
	// AlreadyAt: the target state was already there (e.g. the package already at to_version); the
	// step succeeded without writing. A run that has any such step does not count toward group
	// approval (design §4 连续执行的资格).
	AlreadyAt  bool         `json:"already_at,omitempty"`
	Result     ActionResult `json:"result"`
	StartedAt  *time.Time   `json:"started_at,omitempty"`
	FinishedAt *time.Time   `json:"finished_at,omitempty"`
	Before     *ChangeState `json:"before,omitempty"`
	After      *ChangeState `json:"after,omitempty"`
	// Backup is the restore point config.backup made (or config.apply used).
	Backup *BackupReceipt `json:"backup,omitempty"`
	// Package is what package.switch found and ran (for the record; never sent back as input).
	Package *PackageReceipt `json:"package,omitempty"`
}

// BackupReceipt is one restore point on the host.
type BackupReceipt struct {
	ID        string       `json:"id"` // actioncatalog.BackupIDPattern
	Root      string       `json:"root"`
	Files     []BackupFile `json:"files"`
	Bytes     int64        `json:"bytes"`
	CreatedAt time.Time    `json:"created_at"`
	ExpiresAt time.Time    `json:"expires_at"`
}

// BackupFile is one file of a restore point.
type BackupFile struct {
	Path   string `json:"path"`   // absolute
	SHA256 string `json:"sha256"` // of the saved content
	Mode   uint32 `json:"mode"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Size   int64  `json:"size"`
}

// PackageReceipt is the package transaction of package.switch.
type PackageReceipt struct {
	Manager    string   `json:"manager"` // dnf, yum, apt
	File       string   `json:"file"`    // base name in the package directory
	SHA256     string   `json:"sha256"`
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Scriptlets []string `json:"scriptlets,omitempty"` // which install scripts the package carries (preinst, %post, ...)
	// Transaction is what the package manager's dry run said it would change: exactly the one
	// package, else the Edge refuses (transaction_scope).
	Transaction []string `json:"transaction,omitempty"`
}

// ChangePrecheckParams asks for the read-only facts a run needs before anything is approved.
type ChangePrecheckParams struct {
	Actions []ChangeActionCheck `json:"actions"`
	Probes  []ChangeProbe       `json:"probes"`
}

// ChangeActionCheck: would this action with these (plan) params be allowed and possible here?
type ChangeActionCheck struct {
	Key    string            `json:"key"` // the run step's key, echoed back
	Action string            `json:"action"`
	Params map[string]string `json:"params"`
}

// ChangeProbe is one fixed read-only probe (a changeskill catalog Probe resolved for this host).
// The Edge runs only what it can verify itself: package (rpm -q / dpkg-query of Package),
// unit_active (systemctl is-active of Unit), binary (only a Path+Args pair in
// actioncatalog-adjacent table edge.binaryProbes, compiled into the Edge), release_dir (names
// under Root matching Glob; Root must be clean and absolute). Anything else -> unsupported.
type ChangeProbe struct {
	Key     string   `json:"key"`
	Kind    string   `json:"kind"`
	Package string   `json:"package,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Path    string   `json:"path,omitempty"`
	Args    []string `json:"args,omitempty"`
	Root    string   `json:"root,omitempty"`
	Glob    string   `json:"glob,omitempty"`
	Pattern string   `json:"pattern,omitempty"` // version from the output (first group)
}

// ChangePrecheckResult answers change.precheck.
type ChangePrecheckResult struct {
	At      time.Time             `json:"at"`
	Actions []ChangeActionFinding `json:"actions"`
	Probes  []ChangeProbeResult   `json:"probes"`
	// TerminalOpen: a terminal session with write access is open on this host now.
	TerminalOpen bool `json:"terminal_open"`
	// PackageManager is dnf, yum or apt; "" when none was found.
	PackageManager string `json:"package_manager,omitempty"`
	BackupFreeMB   int64  `json:"backup_free_mb"`
}

// ChangeActionFinding is the answer for one ChangeActionCheck.
type ChangeActionFinding struct {
	Key    string `json:"key"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"` // a refusal code of change.run when !OK
	// What the run binds into the step (Runtime params) and shows the approver.
	InstalledVersion string            `json:"installed_version,omitempty"`
	Artifact         *PackageReceipt   `json:"artifact,omitempty"` // the pre-placed file for to_version, dry run included
	Config           map[string]string `json:"config,omitempty"`   // granted files under root -> sha256
	UnitActive       string            `json:"unit_active,omitempty"`
	AlreadyAt        bool              `json:"already_at,omitempty"`
}

// ChangeProbeResult is the answer for one ChangeProbe.
type ChangeProbeResult struct {
	Key     string `json:"key"`
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Output  string `json:"output,omitempty"` // capped at 4 KiB
	Reason  string `json:"reason,omitempty"`
}

// ChangeOpParams asks for the ledger entry of one operation.
type ChangeOpParams struct {
	OpID string `json:"op_id"`
}

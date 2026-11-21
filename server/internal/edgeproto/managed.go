package edgeproto

// # Managed files
//
// An Edge whose owner declared managed paths at install time writes those files for the platform,
// so the alert rules and the Alertmanager configuration the platform generates reach a Prometheus or
// an Alertmanager on that machine without SSH:
//
//	managed.write   ManagedWriteParams -> ManagedWriteResult
//
// The server names a target, never a path: the Edge maps the target to the path its owner declared
// (--managed-prometheus-rules-dir, --managed-alertmanager-file) and refuses a target that was not
// declared. The Edge writes the file atomically next to itself, keeps the file it replaced as
// <file>.picus-previous, then posts to the local reload URL its owner declared (loopback only). A
// failed reload puts the previous file back and reloads again. Every outcome, success or not, is a
// ManagedWriteResult; an error answer means only that the request did not decode.
// Alertmanager writes also refuse new external file references (outside_file) and roll back
// when the loaded configuration hash differs from the file written (not_loaded).
//
// Edge 1.0.5 introduced the feature. An Edge without it, or without the target declared, cannot be
// written to: the platform offers the file for download instead.
const (
	FeatureManaged     = "managed"
	MethodManagedWrite = "managed.write"
)

// Targets of managed.write, and the capability each one is reported under.
const (
	ManagedPrometheusRules = "prometheus_rules" // <rules dir>/picus-custom.yml
	ManagedAlertmanager    = "alertmanager"     // the declared alertmanager.yml

	CapManagedPrometheusRules = "managed.prometheus_rules"
	CapManagedAlertmanager    = "managed.alertmanager"
)

// ManagedRulesFile is the only file the Edge writes in the declared rules directory.
const ManagedRulesFile = "picus-custom.yml"

// ManagedPreviousSuffix names the copy of the replaced file kept next to it.
const ManagedPreviousSuffix = ".picus-previous"

// ManagedMaxContent is the largest file managed.write takes: a tunnel frame holds 1 MiB and the
// content travels as a JSON string.
const ManagedMaxContent = 512 << 10

// ManagedWriteParams asks the Edge to replace one target's file.
type ManagedWriteParams struct {
	Target  string `json:"target"`  // ManagedPrometheusRules or ManagedAlertmanager
	Content string `json:"content"` // the whole file, UTF-8
	SHA256  string `json:"sha256"`  // lowercase hex of Content; a mismatch is refused
}

// Codes of ManagedWriteResult.Code. Empty for a successful replacement.
const (
	ManagedNotDeclared    = "not_declared"    // the owner did not declare this target
	ManagedInvalid        = "invalid_request" // unknown target, too large, not UTF-8, digest mismatch, invalid YAML
	ManagedOutsideFile    = "outside_file"    // a new Alertmanager file reference outside its directory
	ManagedUnsafePath     = "unsafe_path"     // a symbolic link, or not a directory / regular file where one is needed
	ManagedWriteFailed    = "write_failed"    // the file could not be written; nothing changed
	ManagedReloadFailed   = "reload_failed"   // the reload failed and the previous file is back and reloaded
	ManagedNotLoaded      = "not_loaded"      // the reload left different content active; the write was reverted
	ManagedRestoreFailed  = "restore_failed"  // the reload failed and putting the previous file back failed too
	ManagedUnsupportedOS  = "unsupported_os"  // not Linux
	ManagedAlreadyCurrent = "unchanged"       // the file already holds this content; nothing was written, the reload still ran
)

// ManagedWriteResult is the outcome of managed.write.
type ManagedWriteResult struct {
	OK      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"` // failure details or warnings on success
	// SHA256 is the digest of the file now in place; PreviousSHA256 that of the file it replaced
	// (empty when there was none or it could not be read).
	SHA256         string `json:"sha256,omitempty"`
	PreviousSHA256 string `json:"previous_sha256,omitempty"`
}

// ManagedPath is one target the owner declared, reported in HostFacts so the console can show where
// a delivery lands.
type ManagedPath struct {
	Target string `json:"target"`
	Path   string `json:"path"` // the file written
	Reload string `json:"reload"`
}

package edgeproto

import "time"

// Host scans ride on request / response: the server names the rules to run, the Edge reads
// the machine and answers with what it found. Everything an Edge does for it is read-only: it
// changes no file, stops no process and takes no program or path from the server.
//
//	security.scan   SecurityScanParams -> SecurityScanResult
//
// The Edge reports facts; what counts as a finding, how severe it is and what is already known
// (the baseline) is the server's decision. An Edge keeps no state between scans.
const MethodSecurityScan = "security.scan"

// Check ids are the IDs of the host scan rules (package hostrules). An id the Edge does not know is
// answered with SecurityUnsupported, so a newer server may ask an older Edge for rules added later.

// States of one check's answer.
const (
	SecurityOK            = "ok"             // everything the check reads was read
	SecurityDegraded      = "degraded"       // part could not be read (Detail says what); Items are what was seen
	SecurityNotApplicable = "not_applicable" // nothing to check here (no sshd, no auth log, not Linux)
	SecurityFailed        = "failed"         // the check could not run; Items is empty
	SecurityUnsupported   = "unsupported"    // this Edge does not know the check
)

// Limits of one answer. Items beyond MaxSecurityItems are dropped and Truncated is set; a longer
// text is cut.
const (
	MaxSecurityItems         = 2000
	MaxSecurityEvidenceLines = 12
	MaxSecurityText          = 300
	// MaxSecurityAuthWindow bounds SecurityScanParams.AuthWindowSeconds.
	MaxSecurityAuthWindow = 24 * 60 * 60
)

type SecurityScanParams struct {
	// Checks are the ids to run, each at most once; more than 64 is refused with "invalid_request".
	Checks []string `json:"checks"`
	// AuthWindowSeconds is how far back the login checks read the auth log; 0 means 30 minutes.
	AuthWindowSeconds int `json:"auth_window_seconds,omitempty"`
	// CheckParams are the checks' reporting thresholds; see CheckParams. Empty means built-in values.
	CheckParams CheckParams `json:"check_params,omitempty"`
}

// SecurityItem is one thing a check saw. Key names it within its check on this machine and stays
// the same from scan to scan (an account and key fingerprint, a source address). Fingerprint is what
// makes two sightings of one key the same or changed (a content hash, an owner and mode); empty
// when the key says it all.
type SecurityItem struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// Summary is one line for a person; Evidence the lines behind it (file lines, log lines).
	// Secrets are never included: no password hashes,
	// no key material beyond its type, fingerprint and comment.
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence,omitempty"`
	// Attrs are the check's own figures the server classifies by; see each check in the Edge.
	Attrs map[string]string `json:"attrs,omitempty"`
}

type SecurityCheck struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"` // why degraded, not applicable or failed
	// Source is what was read ("/var/log/secure", "journalctl", "/etc/ssh/sshd_config").
	Source     string         `json:"source,omitempty"`
	Items      []SecurityItem `json:"items"`
	Truncated  bool           `json:"truncated,omitempty"`
	DurationMS int64          `json:"duration_ms,omitempty"`
}

// SecurityScanResult is the Edge's answer. Root is the filesystem the checks read: "/proc/1/root"
// when the Edge reaches the host's through pid 1 (a sandboxed service, a pod with hostPID), "/"
// otherwise.
type SecurityScanResult struct {
	At     time.Time       `json:"at"`
	Root   string          `json:"root,omitempty"`
	Checks []SecurityCheck `json:"checks"`
}

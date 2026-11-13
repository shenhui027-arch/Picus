package edgeproto

import "time"

// Inspection rides on request / response too: the server names the checks, the Edge measures and
// answers with readings. Everything an Edge does for it is read-only.
//
//	inspect.run   InspectParams -> InspectResult
//
// What counts as healthy is the server's decision: the Edge only reports numbers.
const MethodInspectRun = "inspect.run"

// Check ids an Edge understands. "time" produces no readings: the server compares InspectResult.At
// with its own clock.
const (
	CheckDisk    = "disk"
	CheckMemory  = "memory"
	CheckLoad    = "load"
	CheckService = "service"
	CheckCert    = "cert"
	CheckTime    = "time"
)

// MaxChecks is how many checks one request may name, each at most once; MaxCheckTargets is how many
// targets (units, endpoints) one check may name. A request over either limit is refused as a whole
// with the error "invalid_request".
const (
	MaxChecks       = 10
	MaxCheckTargets = 20
)

// Codes a Reading's Error (or a CheckReadings' Error) carries when the Edge itself refused or could
// not run something. A failure on the network keeps the dialer's own text: that is data.
const (
	ReadingSystemctlUnavailable = "systemctl_unavailable"
	ReadingTargetNotAllowed     = "target_not_allowed"
	ReadingInvalidTarget        = "invalid_target"
	ReadingUnsupportedCheck     = "unsupported_check"
)

type CheckRequest struct {
	ID      string   `json:"id"`
	Targets []string `json:"targets,omitempty"`
}

type InspectParams struct {
	Checks []CheckRequest `json:"checks"`
}

// Reading is one measured thing. A nil Value means the Edge could not read it and Error says why;
// it is never zero for missing.
type Reading struct {
	Target string   `json:"target"`
	Value  *float64 `json:"value"`
	Text   string   `json:"text,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// CheckReadings answers one CheckRequest. Error is set when the check as a whole could not run
// (an unknown id, too many targets).
type CheckReadings struct {
	ID       string    `json:"id"`
	Readings []Reading `json:"readings"`
	Error    string    `json:"error,omitempty"`
}

// InspectResult is the Edge's answer. At is the Edge's own clock when it started.
type InspectResult struct {
	At     time.Time       `json:"at"`
	Checks []CheckReadings `json:"checks"`
}

// Package inspections runs scheduled and on-demand health checks across the devices: the Edge
// measures (read-only), the server decides what counts as healthy, stores each run and turns a
// failed result into an incident on request. A figure that is missing is "nodata", never a pass.
package inspections

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// Result and reading states. Worse states have higher ranks; missing data ranks above a pass.
const (
	StatusPass   = "pass"
	StatusWarn   = "warn"
	StatusFail   = "fail"
	StatusNoData = "nodata"
)

func rank(status string) int {
	switch status {
	case StatusFail:
		return 3
	case StatusWarn:
		return 2
	case StatusNoData:
		return 1
	}
	return 0
}

// Why a result has no data. Anything else the Edge says goes to error_text.
const (
	codeDeviceOffline = "device_offline"
	codeEdgeError     = "edge_error"
)

type direction int

const (
	higherWorse direction = iota // value >= warn / fail
	lowerWorse                   // value <= warn / fail
	stateOnly                    // anything but 1 fails
)

// Check is one kind of inspection. The thresholds are fixed here, not configurable.
type Check struct {
	ID      string   `json:"id"`
	Unit    string   `json:"unit"`
	Warn    *float64 `json:"warn"`
	Fail    *float64 `json:"fail"`
	Targets string   `json:"targets"` // "none", "units" or "endpoints"

	name string // for people, in incident titles
	dir  direction
}

func num(v float64) *float64 { return &v }

// Checks is the catalog in display order.
var Checks = []Check{
	{ID: edgeproto.CheckDisk, Unit: "percent", Warn: num(80), Fail: num(90), Targets: "none", name: "磁盘", dir: higherWorse},
	{ID: edgeproto.CheckMemory, Unit: "percent", Warn: num(85), Fail: num(95), Targets: "none", name: "内存", dir: higherWorse},
	{ID: edgeproto.CheckLoad, Unit: "ratio", Warn: num(1), Fail: num(2), Targets: "none", name: "负载", dir: higherWorse},
	{ID: edgeproto.CheckService, Unit: "state", Targets: "units", name: "服务", dir: stateOnly},
	{ID: edgeproto.CheckCert, Unit: "days", Warn: num(30), Fail: num(7), Targets: "endpoints", name: "证书", dir: lowerWorse},
	{ID: edgeproto.CheckTime, Unit: "seconds", Warn: num(2), Fail: num(10), Targets: "none", name: "时间同步", dir: higherWorse},
}

func lookup(id string) (Check, bool) {
	for _, c := range Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

func catalogIDs() []string {
	ids := make([]string, len(Checks))
	for i, c := range Checks {
		ids[i] = c.ID
	}
	return ids
}

// status classifies one reading; no value is no data.
func (c Check) status(v *float64) string {
	if v == nil {
		return StatusNoData
	}
	switch c.dir {
	case stateOnly:
		if *v != 1 {
			return StatusFail
		}
	case lowerWorse:
		if *v <= *c.Fail {
			return StatusFail
		}
		if *v <= *c.Warn {
			return StatusWarn
		}
	default:
		if *v >= *c.Fail {
			return StatusFail
		}
		if *v >= *c.Warn {
			return StatusWarn
		}
	}
	return StatusPass
}

// Reading is a measured thing with the server's verdict.
type Reading struct {
	Target string   `json:"target"`
	Value  *float64 `json:"value"`
	Text   string   `json:"text"`
	Error  string   `json:"error"`
	Status string   `json:"status"`
}

// outcome is one device's answer to one check, before it is stored.
type outcome struct {
	CheckID   string
	Status    string
	Readings  []Reading
	ErrorCode string
	ErrorText string
}

// TaskCheck is a check a task runs, with its targets where the check takes them.
type TaskCheck struct {
	ID      string   `json:"id"`
	Targets []string `json:"targets,omitempty"`
}

// noData is every check of the task with no readings, for a device that could not be asked.
func noData(checks []TaskCheck, code, text string) []outcome {
	out := make([]outcome, len(checks))
	for i, c := range checks {
		out[i] = outcome{CheckID: c.ID, Status: StatusNoData, Readings: []Reading{}, ErrorCode: code, ErrorText: text}
	}
	return out
}

// classify turns an Edge's answer into one outcome per requested check. sent and received bracket the
// call on the server's clock; the Edge's clock is compared with that span.
func classify(checks []TaskCheck, res edgeproto.InspectResult, sent, received time.Time) []outcome {
	byID := map[string]edgeproto.CheckReadings{}
	for _, cr := range res.Checks {
		byID[cr.ID] = cr
	}
	out := make([]outcome, len(checks))
	for i, tc := range checks {
		def, known := lookup(tc.ID)
		cr, answered := byID[tc.ID]
		o := outcome{CheckID: tc.ID, Status: StatusNoData, Readings: []Reading{}}
		switch {
		case !known:
			o.ErrorCode, o.ErrorText = codeEdgeError, "unknown check"
		case def.ID == edgeproto.CheckTime:
			o.Readings = []Reading{timeReading(def, res.At, sent, received)}
		case !answered:
			o.ErrorCode, o.ErrorText = codeEdgeError, "the Edge did not answer this check"
		case cr.Error != "":
			o.ErrorCode, o.ErrorText = codeEdgeError, cr.Error
		default:
			for _, r := range cr.Readings {
				o.Readings = append(o.Readings, Reading{Target: r.Target, Value: r.Value, Text: r.Text, Error: r.Error, Status: def.status(r.Value)})
			}
		}
		if len(o.Readings) == 0 && o.ErrorCode == "" {
			o.ErrorCode, o.ErrorText = codeEdgeError, "the Edge returned no readings"
		}
		for j, r := range o.Readings {
			if j == 0 || rank(r.Status) > rank(o.Status) {
				o.Status = r.Status
			}
		}
		out[i] = o
	}
	return out
}

// timeReading is how far the Edge's clock is from the server's, in seconds. The Edge reads its
// clock somewhere between sent and received (the call may spend seconds on slow checks), so a
// time inside that span is no skew at all; outside it, the skew is the distance to the span.
func timeReading(def Check, at, sent, received time.Time) Reading {
	if at.IsZero() {
		return Reading{Status: StatusNoData, Error: "the Edge sent no time"}
	}
	var off time.Duration
	if at.Before(sent) {
		off = sent.Sub(at)
	} else if at.After(received) {
		off = at.Sub(received)
	}
	skew := math.Round(off.Seconds()*1000) / 1000
	return Reading{Value: &skew, Text: "edge clock " + at.UTC().Format(time.RFC3339), Status: def.status(&skew)}
}

var unitPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.:-]{0,127}$`)

// normalizeUnit validates a systemd unit name and adds the ".service" suffix when it has none.
func normalizeUnit(s string) (string, bool) {
	if !unitPattern.MatchString(s) {
		return "", false
	}
	if !strings.HasSuffix(s, ".service") {
		s += ".service"
	}
	return s, true
}

func normalizeEndpoint(s string) (string, bool) {
	host, port, err := net.SplitHostPort(s)
	if n, convErr := strconv.Atoi(port); err != nil || host == "" || convErr != nil || n < 1 || n > 65535 {
		return "", false
	}
	return s, true
}

// checkError names the check a task definition got wrong.
type checkError struct{ check string }

func (e checkError) Error() string { return fmt.Sprintf("invalid check %q", e.check) }

// validateChecks checks a task's checks against the catalog and returns them in normalized form:
// unit names with their suffix, duplicate targets dropped.
func validateChecks(in []TaskCheck) ([]TaskCheck, error) {
	if len(in) == 0 {
		return nil, checkError{}
	}
	seen := map[string]bool{}
	out := make([]TaskCheck, 0, len(in))
	for _, c := range in {
		def, ok := lookup(c.ID)
		if !ok || seen[c.ID] {
			return nil, checkError{c.ID}
		}
		seen[c.ID] = true
		norm := TaskCheck{ID: c.ID}
		switch def.Targets {
		case "none":
			if len(c.Targets) > 0 {
				return nil, checkError{c.ID}
			}
		default:
			if len(c.Targets) == 0 || len(c.Targets) > edgeproto.MaxCheckTargets {
				return nil, checkError{c.ID}
			}
			have := map[string]bool{}
			for _, raw := range c.Targets {
				t, ok := strings.TrimSpace(raw), false
				if def.Targets == "units" {
					t, ok = normalizeUnit(t)
				} else {
					t, ok = normalizeEndpoint(t)
				}
				if !ok {
					return nil, checkError{c.ID}
				}
				if !have[t] {
					have[t] = true
					norm.Targets = append(norm.Targets, t)
				}
			}
		}
		out = append(out, norm)
	}
	return out, nil
}

// requests is what the Edge is asked for.
func requests(checks []TaskCheck) []edgeproto.CheckRequest {
	out := make([]edgeproto.CheckRequest, len(checks))
	for i, c := range checks {
		out[i] = edgeproto.CheckRequest{ID: c.ID, Targets: c.Targets}
	}
	return out
}

func decodeChecks(raw []byte) ([]TaskCheck, error) {
	var checks []TaskCheck
	if err := json.Unmarshal(raw, &checks); err != nil {
		return nil, fmt.Errorf("decode task checks: %w", err)
	}
	return checks, nil
}

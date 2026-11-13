package telemetry

import (
	"context"
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Liveness of a service that has no traces: judged from Prometheus' up series and from what the
// Edges report as listening on their machines.

// HostSockets is what one managed machine's Edge last saw listening.
type HostSockets struct {
	DeviceID   int64
	Host       string    // the device's name
	Names      []string  // lower case: device name, host names and IP addresses the machine is known by
	ObservedAt time.Time // when the Edge last reported
	Fresh      bool      // false: the report is too old to judge from (Edge offline or discovery stalled)
	Listeners  []Socket  // nil: the Edge could not read them
}

// Socket is one listening socket.
type Socket struct {
	Protocol string
	Port     int
	Process  string // empty when the Edge may not see the owner
}

// Sockets is how telemetry learns what the Edges see; set once at startup, nil when there is none.
type Sockets interface {
	HostSockets(ctx context.Context) ([]HostSockets, error)
}

// SetSockets connects the Edge-reported sockets. Call it before the module serves requests.
func (m *Module) SetSockets(s Sockets) { m.sockets = s }

// readSockets asks for the Edges' sockets. A failure is logged and returned; the caller degrades
// the port and process checks to unknown instead of failing the services list.
func (m *Module) readSockets(ctx context.Context) ([]HostSockets, error) {
	if m.sockets == nil {
		return nil, errNoSockets
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	hosts, err := m.sockets.HostSockets(ctx)
	if err != nil {
		m.log.Warn("telemetry could not read Edge sockets", "error", err)
	}
	return hosts, err
}

var errNoSockets = errors.New("no Edge socket source")

const maxChecks = 20 // per service

// Check kinds, states and reasons as the console reads them.
const (
	checkScrape  = "scrape"
	checkPort    = "port"
	checkProcess = "process"

	checkOK      = "ok"
	checkFail    = "fail"
	checkUnknown = "unknown"

	reasonHostUnmanaged    = "host_unmanaged"
	reasonEdgeStale        = "edge_stale"
	reasonListenersMissing = "listeners_missing"
	reasonEdgeUnavailable  = "edge_unavailable"
	reasonNoProcess        = "no_matching_process"
)

// livenessCheck is one piece of evidence behind a service's liveness.
type livenessCheck struct {
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Instance string `json:"instance,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Process  string `json:"process,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// instanceUp is one scrape target's up value.
type instanceUp struct {
	Instance string
	Up       float64
}

// socketView answers questions about what the Edges reported.
type socketView struct {
	unavailable bool
	hosts       []HostSockets
	byName      map[string]*HostSockets
}

func newSocketView(hosts []HostSockets, err error) *socketView {
	v := &socketView{unavailable: err != nil, hosts: hosts, byName: map[string]*HostSockets{}}
	for i := range hosts {
		for _, name := range hosts[i].Names {
			if _, taken := v.byName[name]; !taken {
				v.byName[name] = &hosts[i]
			}
		}
	}
	return v
}

// splitInstance reads the host and port of a scrape target's instance label.
func splitInstance(instance string) (host string, port int, ok bool) {
	h, p, err := net.SplitHostPort(instance)
	if err != nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, false
	}
	return strings.ToLower(h), n, true
}

// portCheck asks whether something listens on the instance's port on the machine it names.
func (v *socketView) portCheck(instance, host string, port int) livenessCheck {
	c := livenessCheck{Kind: checkPort, State: checkUnknown, Instance: instance, Port: port}
	if v.unavailable {
		c.Reason = reasonEdgeUnavailable
		return c
	}
	h := v.byName[host]
	switch {
	case h == nil:
		c.Reason = reasonHostUnmanaged
		return c
	case !h.Fresh:
		c.Host, c.Reason = h.Host, reasonEdgeStale
		return c
	case h.Listeners == nil:
		c.Host, c.Reason = h.Host, reasonListenersMissing
		return c
	}
	c.Host, c.State = h.Host, checkFail
	for _, l := range h.Listeners {
		if l.Protocol == "tcp" && l.Port == port {
			c.State = checkOK
			if c.Process == "" {
				c.Process = l.Process
			}
		}
	}
	return c
}

// judgeScrape is the liveness of a scrape job from its targets, with the evidence. The scrape
// result is what the metrics say; the port check says whether the process is still there when it
// fails: listening means up-but-not-answering metrics (partial), anything else means down.
func (v *socketView) judgeScrape(instances []instanceUp) (string, []livenessCheck) {
	var checks []livenessCheck
	ups, downs, listening := 0, 0, false
	for _, in := range instances {
		scrape := livenessCheck{Kind: checkScrape, State: checkOK, Instance: in.Instance}
		if in.Up >= 1 {
			ups++
		} else {
			downs++
			scrape.State = checkFail
		}
		checks = append(checks, scrape)
		if host, port, ok := splitInstance(in.Instance); ok {
			pc := v.portCheck(in.Instance, host, port)
			listening = listening || (in.Up < 1 && pc.State == checkOK)
			checks = append(checks, pc)
		}
	}
	switch {
	case downs == 0:
		return "up", capChecks(checks)
	case ups > 0 || listening:
		return "partial", capChecks(checks)
	}
	return "down", capChecks(checks)
}

// judgeProcess is the liveness of a service seen only in logs: is a process of its name listening
// on a machine whose Edge reported recently. Edges report only listening processes, so a service
// that listens nowhere cannot be told from one that is not running: no match is unknown, not down.
func (v *socketView) judgeProcess(name string) (string, []livenessCheck) {
	if v.unavailable {
		return "unknown", []livenessCheck{{Kind: checkProcess, State: checkUnknown, Reason: reasonEdgeUnavailable}}
	}
	want := strings.ToLower(name)
	var checks []livenessCheck
	for _, h := range v.hosts {
		if !h.Fresh {
			continue
		}
		seen := map[int]bool{}
		for _, l := range h.Listeners {
			if l.Process != "" && strings.ToLower(l.Process) == want && !seen[l.Port] {
				seen[l.Port] = true
				checks = append(checks, livenessCheck{Kind: checkProcess, State: checkOK, Host: h.Host, Port: l.Port, Process: l.Process})
			}
		}
	}
	if len(checks) == 0 {
		return "unknown", []livenessCheck{{Kind: checkProcess, State: checkUnknown, Reason: reasonNoProcess}}
	}
	return "up", capChecks(checks)
}

// capChecks keeps the first maxChecks, failures first, then unknowns.
func capChecks(checks []livenessCheck) []livenessCheck {
	rank := func(state string) int {
		switch state {
		case checkFail:
			return 0
		case checkUnknown:
			return 1
		}
		return 2
	}
	sort.SliceStable(checks, func(i, j int) bool { return rank(checks[i].State) < rank(checks[j].State) })
	if len(checks) > maxChecks {
		checks = checks[:maxChecks]
	}
	return checks
}

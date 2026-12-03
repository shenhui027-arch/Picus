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
	Truncated  bool      // the Edge's listener list was capped
	// Middleware are the database and middleware instances the topology found listening on the
	// machine itself (not inside one of its containers).
	Middleware []MiddlewareSocket
}

// MiddlewareSocket is a middleware instance by its topology node and the tcp port it listens on.
type MiddlewareSocket struct {
	NodeID  int64
	Name    string
	Port    int
	Subtype string // "mysql", "kafka", ...
}

// Socket is one listening socket.
type Socket struct {
	Protocol string
	Address  string // bound IP address
	Port     int
	Process  string // empty when the Edge may not see the owner
	// Role is what the topology recognized the process as ("middleware", "collector", "tool",
	// "unidentified", ""); Monitors the middleware subtype a collector or tool is about.
	Role     string
	Monitors string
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

	reasonHostUnmanaged      = "host_unmanaged"
	reasonEdgeStale          = "edge_stale"
	reasonListenersMissing   = "listeners_missing"
	reasonListenersTruncated = "listeners_truncated"
	reasonLoopbackOnly       = "loopback_only"
	reasonEdgeUnavailable    = "edge_unavailable"
	reasonNoProcess          = "no_matching_process"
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
	Instance    string
	Environment string
	Up          float64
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

// host is the managed machine a name or address stands for, nil when there is none or the Edges
// could not be read.
func (v *socketView) host(name string) *HostSockets {
	if v.unavailable {
		return nil
	}
	return v.byName[strings.ToLower(name)]
}

// middlewareAt is the middleware instance of h that listens on port, or else the one whose
// process is what listens there (a middleware serving its metrics on a port of its own). A process
// name shared by several instances names none of them.
func middlewareAt(h *HostSockets, port int) (MiddlewareSocket, bool) {
	if s, ok := socketAt(h, port); ok && (s.Role == "collector" || s.Role == "tool") {
		return MiddlewareSocket{}, false // it serves about a middleware, it is not one
	}
	for _, mw := range h.Middleware {
		if mw.Port == port {
			return mw, true
		}
	}
	process := listenerProcess(h, port)
	if process == "" {
		return MiddlewareSocket{}, false
	}
	var found []MiddlewareSocket
	for _, mw := range h.Middleware {
		if strings.EqualFold(listenerProcess(h, mw.Port), process) {
			found = append(found, mw)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return MiddlewareSocket{}, false
}

// socketAt is the tcp socket of h on port.
func socketAt(h *HostSockets, port int) (Socket, bool) {
	for _, l := range h.Listeners {
		if l.Protocol == "tcp" && l.Port == port {
			return l, true
		}
	}
	return Socket{}, false
}

// listenerProcess is the process listening on a tcp port of h, "" when unknown.
func listenerProcess(h *HostSockets, port int) string {
	for _, l := range h.Listeners {
		if l.Protocol == "tcp" && l.Port == port && l.Process != "" {
			return l.Process
		}
	}
	return ""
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
	loopback := false
	for _, l := range h.Listeners {
		if l.Protocol == "tcp" && l.Port == port {
			if net.ParseIP(l.Address).IsLoopback() {
				loopback = true
				continue
			}
			c.State = checkOK
			if c.Process == "" {
				c.Process = l.Process
			}
		}
	}
	if c.State != checkOK {
		if loopback {
			c.Reason = reasonLoopbackOnly
		} else if h.Truncated {
			c.State, c.Reason = checkUnknown, reasonListenersTruncated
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

// judgeProcess lists same-name listening processes on freshly observed machines. Log-only
// services have no known host, so even a match cannot establish the service's liveness.
func (v *socketView) judgeProcess(name string) (string, []livenessCheck, bool) {
	if v.unavailable {
		return "unknown", []livenessCheck{{Kind: checkProcess, State: checkUnknown, Reason: reasonEdgeUnavailable}}, false
	}
	want := strings.ToLower(name)
	var checks []livenessCheck
	fresh, listenersRead := false, false
	for _, h := range v.hosts {
		if !h.Fresh {
			continue
		}
		fresh = true
		if h.Listeners == nil {
			continue
		}
		listenersRead = true
		seen := map[int]bool{}
		for _, l := range h.Listeners {
			if l.Process != "" && strings.ToLower(l.Process) == want && !seen[l.Port] {
				seen[l.Port] = true
				checks = append(checks, livenessCheck{Kind: checkProcess, State: checkOK, Host: h.Host, Port: l.Port, Process: l.Process})
			}
		}
	}
	if len(checks) > 0 {
		return "unknown", capChecks(checks), true
	}
	reason := reasonNoProcess
	switch {
	case len(v.hosts) == 0:
		reason = reasonHostUnmanaged
	case !fresh:
		reason = reasonEdgeStale
	case !listenersRead:
		reason = reasonListenersMissing
	}
	return "unknown", []livenessCheck{{Kind: checkProcess, State: checkUnknown, Reason: reason}}, false
}

// capChecks keeps failed scrapes first so a job's reported failure always has its target.
func capChecks(checks []livenessCheck) []livenessCheck {
	rank := func(check livenessCheck) int {
		switch check.State {
		case checkFail:
			if check.Kind == checkScrape {
				return 0
			}
			return 1
		case checkUnknown:
			return 2
		}
		return 3
	}
	sort.SliceStable(checks, func(i, j int) bool { return rank(checks[i]) < rank(checks[j]) })
	if len(checks) > maxChecks {
		checks = checks[:maxChecks]
	}
	return checks
}

// PortChecker returns the port check behind a service's liveness, for a package that judges
// something else listening on a machine (a middleware instance). host is a name or address the
// machine is known by. state is "ok", "fail" or "unknown"; reason is one of the port check's
// reasons (host_unmanaged, edge_stale, listeners_missing, listeners_truncated, loopback_only,
// edge_unavailable) or "".
func PortChecker(hosts []HostSockets, err error) func(host string, port int) (state, reason string) {
	v := newSocketView(hosts, err)
	return func(host string, port int) (string, string) {
		c := v.portCheck("", strings.ToLower(host), port)
		return c.State, c.Reason
	}
}

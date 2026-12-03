package telemetry

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strings"

	"picus/internal/topology/catalog"
)

// Components are Prometheus scrape jobs and Loki log streams listed apart from traced services.
// They show where a component was seen, whether its checks passed, and the topology node it is
// when that is certain.

// Evidence of a component, in the order it is listed.
const (
	evidenceScrape  = "scrape"
	evidenceLogs    = "logs"
	evidenceProcess = "process" // a listening process of the same name on a machine with an Edge
)

// Runtime forms of a component, read from its log streams' labels.
const (
	runtimePod       = "pod"
	runtimeContainer = "container"
	runtimeHost      = "host" // a bare process: its logs come from the machine's journal, syslog or files
)

// Roles of a component: what it is, which decides whether tracing it is expected.
const (
	// roleApplication is a program that serves requests and has no trace data: the only role that
	// still needs instrumenting (an OTel SDK or agent, or OBI on the machine).
	roleApplication = "application"
	// roleMiddleware is a database, cache, queue or proxy. It produces no spans of its own; it is
	// seen through its exporter metrics and its callers' client spans.
	roleMiddleware = "middleware"
	// roleObservability is part of the telemetry or the platform itself: collectors, exporters,
	// telemetry stores and UIs, Picus and its Edge.
	roleObservability = "observability"
	// roleSystem is a part of the machine's own system (a journal or syslog identifier, a host daemon).
	roleSystem = "system"
)

// maxPlaces caps the machines and addresses listed for one component.
const maxPlaces = 20

// componentPlace is a machine or address a component was seen on.
type componentPlace struct {
	Name string `json:"name"`
	// DeviceID is set when the place is a machine with an Edge, for its page.
	DeviceID int64 `json:"device_id,omitempty"`
}

// componentMiddleware is the middleware instance a component is, for its page.
type componentMiddleware struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type componentItem struct {
	Name string `json:"name"`
	// Environment comes from scrape targets or log streams when known.
	Environment string `json:"environment"`
	// Evidence is what shows the component exists: "scrape", "logs" and "process", in that order.
	Evidence []string `json:"evidence"`
	// Liveness is "up", "partial", "down" or "unknown"; Checks is the evidence behind it.
	Liveness     string          `json:"liveness"`
	Checks       []livenessCheck `json:"checks"`
	ReasonCode   string          `json:"reason_code,omitempty"`
	ReasonParams map[string]any  `json:"reason_params,omitempty"`
	// Runtime is "pod", "container", "host" or "" (not known), from its log streams.
	Runtime string `json:"runtime"`
	// Role is roleApplication, roleMiddleware, roleObservability or roleSystem; see componentRole.
	Role       string                `json:"role"`
	Places     []componentPlace      `json:"places"`
	Middleware []componentMiddleware `json:"middleware"`
	// Monitors are the middleware instances an exporter or a console of this component is about,
	// only when exactly one instance of that subtype is on its machine. MonitorsKind also keeps
	// subtypes whose instance is not known.
	Monitors     []componentMiddleware `json:"monitors,omitempty"`
	MonitorsKind []string              `json:"monitors_kind,omitempty"`
}

func (c *componentItem) because(reason cause) {
	c.ReasonCode, c.ReasonParams = reason.Code, reason.Params
}

func (c *componentItem) has(evidence string) bool {
	for _, e := range c.Evidence {
		if e == evidence {
			return true
		}
	}
	return false
}

func (c *componentItem) addPlace(p componentPlace) {
	for i, have := range c.Places {
		if strings.EqualFold(have.Name, p.Name) {
			if have.DeviceID == 0 {
				c.Places[i].DeviceID = p.DeviceID
			}
			return
		}
	}
	if len(c.Places) < maxPlaces {
		c.Places = append(c.Places, p)
	}
}

func (c *componentItem) addMiddleware(mw MiddlewareSocket) {
	for _, have := range c.Middleware {
		if have.ID == mw.NodeID {
			return
		}
	}
	c.Middleware = append(c.Middleware, componentMiddleware{mw.NodeID, mw.Name})
}

// at records a machine with an Edge, and the middleware instance listening on port there, if any.
func (c *componentItem) at(h *HostSockets, port int) {
	c.addPlace(componentPlace{h.Host, h.DeviceID})
	if port > 0 {
		if mw, ok := middlewareAt(h, port); ok {
			c.addMiddleware(mw)
		}
		// Without connection evidence, a subtype identifies an instance only when it is unique here.
		if s, ok := socketAt(h, port); ok && s.Monitors != "" {
			var matches []componentMiddleware
			for _, mw := range h.Middleware {
				if mw.Subtype == s.Monitors && !slices.ContainsFunc(matches, func(m componentMiddleware) bool { return m.ID == mw.NodeID }) {
					matches = append(matches, componentMiddleware{mw.NodeID, mw.Name})
				}
			}
			if len(matches) == 1 && !slices.ContainsFunc(c.Monitors, func(m componentMiddleware) bool { return m.ID == matches[0].ID }) {
				c.Monitors = append(c.Monitors, matches[0])
			}
			if !slices.Contains(c.MonitorsKind, s.Monitors) {
				c.MonitorsKind = append(c.MonitorsKind, s.Monitors)
			}
		}
	}
}

// source is the evidence ServiceState.Source reports: a scrape before logs.
func (c *componentItem) source() string { return c.Evidence[0] }

// componentCounts are the components by liveness and role.
type componentCounts struct {
	Total   int `json:"total"`
	Down    int `json:"down"`
	Partial int `json:"partial"`
	Up      int `json:"up"`
	Unknown int `json:"unknown"`
	// Roles counts the components of each role; every role is present, 0 when none.
	Roles map[string]int `json:"roles"`
}

func countComponents(items []componentItem) componentCounts {
	c := componentCounts{
		Total: len(items),
		Roles: map[string]int{roleApplication: 0, roleMiddleware: 0, roleObservability: 0, roleSystem: 0},
	}
	for _, item := range items {
		switch item.Liveness {
		case "down":
			c.Down++
		case "partial":
			c.Partial++
		case "up":
			c.Up++
		default:
			c.Unknown++
		}
		c.Roles[item.Role]++
	}
	return c
}

// sortComponents puts failed liveness first, then orders by role and name.
func sortComponents(items []componentItem) {
	roleRank := map[string]int{roleApplication: 0, roleMiddleware: 1, roleObservability: 2, roleSystem: 3}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := livenessRank(a.Liveness), livenessRank(b.Liveness); ra != rb {
			return ra < rb
		}
		if ra, rb := roleRank[a.Role], roleRank[b.Role]; ra != rb {
			return ra < rb
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Environment < b.Environment
	})
}

// Label names that tell how a log stream was collected. Collectors name them differently, so
// each is a list; keys are compared in lower case.
var (
	podLabels       = []string{"pod", "pod_name", "k8s_pod_name", "kubernetes_pod_name"}
	containerLabels = []string{"container", "container_name", "container_id", "k8s_container_name", "compose_service", "compose_project", "docker_container"}
	journalLabels   = []string{"unit", "systemd_unit", "syslog_identifier", "syslog_facility", "transport"}
	fileLabels      = []string{"filename", "file", "filepath", "log_file_path", "log_file_name"}
	// hostLabels name the machine a stream came from, best first.
	hostLabels = []string{"host", "hostname", "host_name", "nodename", "node_name", "k8s_node_name"}
)

// logOrigin is what the streams of one service say about where it runs.
type logOrigin struct {
	runtime     string   // the most specific form of any stream: pod, container, host
	journal     bool     // every stream came from a machine's journal or syslog
	hosts       []string // machine names the streams carry
	environment string   // shared by all included streams, when known
}

// streamForm reads how one stream was collected from its label names.
func streamForm(labels map[string]string) (runtime string, journal bool) {
	keys := make(map[string]bool, len(labels))
	for key, value := range labels {
		if value != "" {
			keys[strings.ToLower(key)] = true
		}
	}
	hasAny := func(names []string) bool {
		for _, name := range names {
			if keys[name] {
				return true
			}
		}
		return false
	}
	switch {
	case hasAny(podLabels):
		return runtimePod, false
	case hasAny(containerLabels):
		return runtimeContainer, false
	}
	for key := range keys {
		if strings.Contains(key, "journal") || strings.Contains(key, "systemd") || strings.Contains(key, "syslog") {
			return runtimeHost, true
		}
	}
	if hasAny(journalLabels) {
		return runtimeHost, true
	}
	if hasAny(fileLabels) {
		return runtimeHost, false
	}
	// Collectors also name the source in the job label, e.g. job="systemd-journal" or "syslog".
	for key, value := range labels {
		if strings.EqualFold(key, "job") {
			switch strings.ToLower(value) {
			case "systemd-journal", "journal", "journald", "systemd-journald", "syslog":
				return runtimeHost, true
			}
		}
	}
	return "", false
}

// streamHost is the machine a stream names, "" when none. A bare process's collector often puts
// the machine in instance; elsewhere instance names the pod or container, so it only counts then.
func streamHost(labels map[string]string, runtime string) string {
	lower := make(map[string]string, len(labels))
	for key, value := range labels {
		lower[strings.ToLower(key)] = value
	}
	for _, key := range hostLabels {
		if v := lower[key]; v != "" {
			return v
		}
	}
	if v := lower["instance"]; runtime == runtimeHost && v != "" && !strings.ContainsAny(v, "/ ") {
		if host, _, ok := splitInstance(v); ok {
			return host
		}
		return v
	}
	return ""
}

var runtimeRank = map[string]int{runtimePod: 3, runtimeContainer: 2, runtimeHost: 1}

// logOrigins groups the included streams by service.
func logOrigins(streams []map[string]string, serviceLabel string, demoNames map[string]bool, include func(name, environment string) bool) map[string]*logOrigin {
	out := map[string]*logOrigin{}
	for _, labels := range streams {
		name := labels[serviceLabel]
		if name == "" {
			continue
		}
		environment := labels["deployment_environment"]
		if environment == "" {
			environment = labels["deployment_environment_name"]
		}
		if environment == "" && demoNames[name] {
			environment = demoEnvironment
		}
		if !include(name, environment) {
			continue
		}
		o := out[name]
		if o == nil {
			o = &logOrigin{journal: true, environment: environment}
			out[name] = o
		} else if o.environment != environment {
			o.environment = ""
		}
		runtime, journal := streamForm(labels)
		o.journal = o.journal && journal
		if runtimeRank[runtime] > runtimeRank[o.runtime] {
			o.runtime = runtime
		}
		if host := streamHost(labels, runtime); host != "" && len(o.hosts) < maxPlaces && !containsFold(o.hosts, host) {
			o.hosts = append(o.hosts, host)
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// lokiStreams lists the label sets of the streams with a service label, to tell how and where
// each was collected. It reads Loki's index only.
func (m *Module) lokiStreams(ctx context.Context, tr timeRange, serviceLabel string) ([]map[string]string, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []map[string]string `json:"data"`
	}
	err = m.getJSON(ctx, base, "/loki/api/v1/series", url.Values{
		"match[]": {"{" + serviceLabel + `=~".+"}`},
		"start":   {nanos(tr.start)},
		"end":     {nanos(tr.end)},
	}, &resp)
	return resp.Data, err
}

// assembleComponents deduplicates healthy scrapes and logs against known trace identities.
func (m *Module) assembleComponents(data *fetched, services []serviceItem, sockets *socketView) ([]componentItem, []cause) {
	var warnings []cause
	traced := map[string][]string{}
	for _, service := range services {
		traced[service.Name] = append(traced[service.Name], service.Environment)
	}
	hasTrace := func(name, environment string) bool {
		matches := traced[name]
		if environment == "" {
			return len(matches) > 0
		}
		return slices.Contains(matches, environment)
	}
	byName := map[string]*componentItem{}
	var names []string
	add := func(c componentItem) *componentItem {
		byName[c.Name] = &c
		names = append(names, c.Name)
		return &c
	}

	jobs := make([]string, 0, len(data.up))
	for job := range data.up {
		jobs = append(jobs, job)
	}
	sort.Strings(jobs)
	reasons := map[string]cause{
		"up":      {Code: "liveness_up"},
		"partial": {Code: "liveness_partial"},
		"down":    {Code: "liveness_down"},
	}
	for _, job := range jobs {
		instances := data.up[job]
		if !slices.ContainsFunc(instances, func(in instanceUp) bool {
			return in.Up != 1 || !hasTrace(job, in.Environment)
		}) {
			continue
		}
		sort.Slice(instances, func(i, j int) bool { return instances[i].Instance < instances[j].Instance })
		liveness, checks := sockets.judgeScrape(instances)
		c := add(componentItem{Name: job, Environment: instances[0].Environment, Evidence: []string{evidenceScrape}, Liveness: liveness, Checks: checks})
		c.because(reasons[liveness])
		for _, in := range instances {
			if c.Environment != in.Environment {
				c.Environment = ""
			}
			host, port, ok := splitInstance(in.Instance)
			if h := sockets.host(host); ok && h != nil {
				c.at(h, port)
			} else {
				c.addPlace(componentPlace{Name: in.Instance})
			}
		}
	}

	// Both calls go to the same Loki, so one outage is reported once. Log-only components are left
	// out rather than listed with an environment that may be wrong.
	lokiErr := data.lokiErr
	if lokiErr == nil {
		lokiErr = data.demoErr
	}
	var origins map[string]*logOrigin
	if lokiErr != nil {
		_, code, message, params := m.classify(lokiSource, lokiErr)
		m.log.Warn("telemetry upstream failed", "source", lokiSource.name, "error", lokiErr)
		warnings = append(warnings, cause{Code: "loki_failed", Params: map[string]any{"error_code": code, "error_params": params, "error": message}})
	} else {
		// The streams only say how and where; without them the components are still listed.
		if data.streamsErr != nil {
			m.log.Warn("telemetry could not read Loki streams", "error", data.streamsErr)
		}
		origins = logOrigins(data.streams, data.logServiceLabel, data.demoNames, func(name, environment string) bool {
			return byName[name] != nil || !hasTrace(name, environment)
		})
		for _, name := range data.logNames {
			if name == "unknown_service" {
				continue
			}
			c := byName[name]
			o := origins[name]
			environment := ""
			if o != nil {
				environment = o.environment
			} else if data.demoNames[name] {
				environment = demoEnvironment
			}
			// Label values come from Loki's index, which can name streams with no entry in the range;
			// fall back to those values only when the streams could not be read.
			if c == nil && o == nil && (data.streamsErr == nil || hasTrace(name, environment)) {
				continue
			}
			if c == nil {
				c = add(componentItem{Name: name})
				liveness, checks, seen := sockets.judgeProcess(name)
				c.Liveness, c.Checks = liveness, checks
				c.because(cause{Code: "logs_only"})
				if seen {
					c.because(cause{Code: "liveness_process_seen"})
				}
			}
			c.Evidence = append(c.Evidence, evidenceLogs)
			if c.Environment == "" {
				c.Environment = environment
			}
			if o != nil {
				c.Runtime = o.runtime
				for _, host := range o.hosts {
					if h := sockets.host(host); h != nil {
						c.addPlace(componentPlace{h.Host, h.DeviceID})
					} else {
						c.addPlace(componentPlace{Name: host})
					}
				}
			}
			for _, check := range c.Checks {
				if check.Kind == checkProcess && check.State == checkOK {
					if !c.has(evidenceProcess) {
						c.Evidence = append(c.Evidence, evidenceProcess)
					}
					if h := sockets.host(check.Host); h != nil {
						c.at(h, check.Port)
					}
				}
			}
		}
	}

	items := make([]componentItem, 0, len(names))
	cat := catalog.Active()
	for _, name := range names {
		c := byName[name]
		o := origins[name]
		c.Role = componentRole(cat, c, o != nil && o.journal)
		if c.Places == nil {
			c.Places = []componentPlace{}
		}
		if c.Middleware == nil {
			c.Middleware = []componentMiddleware{}
		}
		if c.Checks == nil {
			c.Checks = []livenessCheck{}
		}
		items = append(items, *c)
	}
	sortComponents(items)
	return items, warnings
}

// componentRole decides a component's role from what is known about it, in this order:
//  1. roleSystem: every log stream comes from a host's journal or syslog and nothing else (no scrape,
//     listening process or middleware) says more; or the name is a host daemon of the catalog
//     (catalog.ProcessFamily resolves to a family of kind catalog.InfraDaemon).
//  2. roleObservability: Monitors or MonitorsKind is set (an exporter or console of middleware); or
//     catalog.CollectorProduct(name, ""); or a word of catalog.SplitWords(name) is a collector word
//     (CollectorWord or CollectorWordSuffix); or catalog.ObservabilityProduct(name); or the name
//     resolves to a family of kind catalog.Collector.
//  3. roleMiddleware: Middleware is set; or the name (ComponentFamily, else ProcessFamily with OwnTail
//     as the suffix check) resolves to a family of kind catalog.Middleware.
//  4. roleApplication otherwise.
//
// journal is whether every log stream of the component came from a host journal or syslog.
func componentRole(cat *catalog.Catalog, c *componentItem, journal bool) string {
	if journal && len(c.Evidence) == 1 && c.Evidence[0] == evidenceLogs && len(c.Middleware) == 0 {
		return roleSystem
	}
	name := strings.ToLower(c.Name)
	processFamily, _ := cat.ProcessFamily(name, nil)
	if cat.Kind(processFamily) == catalog.InfraDaemon {
		return roleSystem
	}
	// A name that is a middleware family is that middleware, even when its scrape job reads it
	// through an exporter (a job called mysql or redis monitors the instance it is named after).
	if cat.Kind(middlewareFamily(cat, name)) == catalog.Middleware {
		return roleMiddleware
	}
	family := cat.ComponentFamily(name)
	if len(c.Monitors) > 0 || len(c.MonitorsKind) > 0 || cat.CollectorProduct(name, "") ||
		cat.ObservabilityProduct(name) || cat.Kind(family) == catalog.Collector || cat.Kind(processFamily) == catalog.Collector {
		return roleObservability
	}
	for _, word := range catalog.SplitWords(name) {
		if cat.CollectorWord(word) || cat.CollectorWordSuffix(word) {
			return roleObservability
		}
	}
	if len(c.Middleware) > 0 {
		return roleMiddleware
	}
	return roleApplication
}

// middlewareFamily resolves a component name to a catalog family: the family or alias itself, a
// family executable with its own tail (OwnTail), or a family followed by one of its declared roles
// (starrocks-fe). It returns "" when none applies.
func middlewareFamily(cat *catalog.Catalog, name string) string {
	if family := cat.ComponentFamily(name); family != "" {
		return family
	}
	if family, _ := cat.ProcessFamily(name, cat.OwnTail); family != "" {
		return family
	}
	if words := catalog.SplitWords(name); len(words) == 2 {
		if family := cat.ComponentFamily(words[0]); family != "" {
			if _, ok := cat.ComponentRole(family, words[1]); ok {
				return family
			}
		}
	}
	return ""
}

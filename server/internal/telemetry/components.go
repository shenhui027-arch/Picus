package telemetry

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// Components are the names the stores know that have no trace metrics: a Prometheus scrape job,
// the service_name of a log stream. Requests, errors and latency are unknown for them, so they are
// not listed with the services but apart, with what is known: the evidence that they exist, where
// they were seen, whether they are alive, and the topology node they are when that is certain.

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
	// Environment is "demo" for the bundled demo load's log streams, else "".
	Environment string `json:"environment"`
	// Evidence is what shows the component exists: "scrape", "logs" and "process", in that order.
	Evidence []string `json:"evidence"`
	// Liveness is "up", "partial", "down" or "unknown"; Checks is the evidence behind it.
	Liveness     string          `json:"liveness"`
	Checks       []livenessCheck `json:"checks"`
	Reason       string          `json:"reason"`
	ReasonCode   string          `json:"reason_code,omitempty"`
	ReasonParams map[string]any  `json:"reason_params,omitempty"`
	// Runtime is "pod", "container", "host" or "" (not known), from its log streams.
	Runtime string `json:"runtime"`
	// HostSystem marks a part of the machine's own system: every log stream comes from a host's
	// journal or syslog and nothing else (no scrape, listening process or middleware) says more.
	HostSystem bool                  `json:"host_system"`
	Places     []componentPlace      `json:"places"`
	Middleware []componentMiddleware `json:"middleware"`
	// Monitors are the middleware instances an exporter or a console of this component is about,
	// only when exactly one instance of that subtype is on its machine. MonitorsKind also keeps
	// subtypes whose instance is not known.
	Monitors     []componentMiddleware `json:"monitors,omitempty"`
	MonitorsKind []string              `json:"monitors_kind,omitempty"`
}

func (c *componentItem) because(reason cause) {
	c.Reason, c.ReasonCode, c.ReasonParams = reason.text, reason.code, reason.params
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

// componentCounts are the components by liveness, for the page's heading and the agent.
type componentCounts struct {
	Total      int `json:"total"`
	Down       int `json:"down"`
	Partial    int `json:"partial"`
	Up         int `json:"up"`
	Unknown    int `json:"unknown"`
	HostSystem int `json:"host_system"`
}

func countComponents(items []componentItem) componentCounts {
	c := componentCounts{Total: len(items)}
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
		if item.HostSystem {
			c.HostSystem++
		}
	}
	return c
}

// sortComponents puts failed liveness first, then the machine's own system parts last.
func sortComponents(items []componentItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := livenessRank(a.Liveness), livenessRank(b.Liveness); ra != rb {
			return ra < rb
		}
		if a.HostSystem != b.HostSystem {
			return !a.HostSystem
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

// logOrigin is what the streams of one service_name say about where it runs.
type logOrigin struct {
	runtime string   // the most specific form of any stream: pod, container, host
	journal bool     // every stream came from a machine's journal or syslog
	hosts   []string // machine names the streams carry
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

// logOrigins groups the streams by service_name.
func logOrigins(streams []map[string]string) map[string]*logOrigin {
	out := map[string]*logOrigin{}
	for _, labels := range streams {
		name := labels["service_name"]
		if name == "" {
			continue
		}
		o := out[name]
		if o == nil {
			o = &logOrigin{journal: true}
			out[name] = o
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

// lokiStreams lists the label sets of the streams that have a service_name, to tell how and where
// each was collected. It reads Loki's index only.
func (m *Module) lokiStreams(ctx context.Context, tr timeRange) ([]map[string]string, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []map[string]string `json:"data"`
	}
	err = m.getJSON(ctx, base, "/loki/api/v1/series", url.Values{
		"match[]": {`{service_name=~".+"}`},
		"start":   {nanos(tr.start)},
		"end":     {nanos(tr.end)},
	}, &resp)
	return resp.Data, err
}

// assembleComponents lists the scrape jobs and log names that are not traced services.
func (m *Module) assembleComponents(data *fetched, traced map[string][]serviceIdentity, sockets *socketView) ([]componentItem, []cause) {
	var warnings []cause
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
		"up":      {text: "只有存活检查：存活", code: "liveness_up"},
		"partial": {text: "只有存活检查：部分异常", code: "liveness_partial"},
		"down":    {text: "只有存活检查：抓取失败", code: "liveness_down"},
	}
	for _, job := range jobs {
		if len(traced[job]) > 0 {
			continue
		}
		instances := data.up[job]
		sort.Slice(instances, func(i, j int) bool { return instances[i].Instance < instances[j].Instance })
		liveness, checks := sockets.judgeScrape(instances)
		c := add(componentItem{Name: job, Evidence: []string{evidenceScrape}, Liveness: liveness, Checks: checks})
		c.because(reasons[liveness])
		for _, in := range instances {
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
	if lokiErr != nil {
		_, code, message, params := m.classify(lokiSource, lokiErr)
		m.log.Warn("telemetry upstream failed", "source", lokiSource.name, "error", lokiErr)
		warnings = append(warnings, cause{"Loki 查询失败，只有日志的组件没有列出：" + message, "loki_failed", map[string]any{"error_code": code, "error_params": params, "error": message}})
	} else {
		// The streams only say how and where; without them the components are still listed.
		if data.streamsErr != nil {
			m.log.Warn("telemetry could not read Loki streams", "error", data.streamsErr)
		}
		origins := logOrigins(data.streams)
		for _, name := range data.logNames {
			if name == "unknown_service" || len(traced[name]) > 0 {
				continue
			}
			c := byName[name]
			if c == nil {
				c = add(componentItem{Name: name})
				liveness, checks, seen := sockets.judgeProcess(name)
				c.Liveness, c.Checks = liveness, checks
				c.because(cause{text: "只有日志，未接入调用链", code: "logs_only"})
				if seen {
					c.because(cause{text: "只有日志；在装了 Edge 的主机上看到同名进程在监听，但无法确认就是这个服务", code: "liveness_process_seen"})
				}
			}
			c.Evidence = append(c.Evidence, evidenceLogs)
			if data.demoNames[name] {
				c.Environment = demoEnvironment
			}
			if o := origins[name]; o != nil {
				c.Runtime = o.runtime
				c.HostSystem = o.journal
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
	for _, name := range names {
		c := byName[name]
		// Anything beyond the journal (a scrape, a listening process, a middleware) makes it more
		// than a part of the machine's system.
		c.HostSystem = c.HostSystem && len(c.Evidence) == 1 && c.Evidence[0] == evidenceLogs && len(c.Middleware) == 0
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

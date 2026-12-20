package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/kube"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
	"picus/internal/topology/snmpprofiles"
)

const (
	edgeConcurrency          = 8 // Edges asked at once
	edgeConcurrencyPerDevice = 4 // leaves room in the Edge's eight slots
	// sourceTimeout bounds one run of the traces, devices or metrics source.
	sourceTimeout = 2 * time.Minute
	recordTimeout = 5 * time.Second
	pruneAfter    = 7 * 24 * time.Hour
	probeEvery    = time.Hour

	traceBackfill      = 7 * 24 * time.Hour
	traceWindowMax     = time.Hour
	traceWindowMin     = 2 * time.Minute
	traceWindowOverlap = 30 * time.Second
)

// sources are the automatic sources, in the order the discovery page lists them.
var sources = []string{string(discover.SourceTraces), string(discover.SourceDevices), string(discover.SourceEdge), string(discover.SourceSNMP),
	string(discover.SourceKube), string(discover.SourceMetrics)}

// failure is why a run failed: a stable code the console words, the raw error text, and parameters
// for the console. cluster_unreachable carries package kube's reason as params: "reason" (its
// code) plus that reason's own parameters.
type failure struct {
	Code   string         `json:"code"`
	Detail string         `json:"detail"`
	Params map[string]any `json:"params,omitempty"`
}

func (f *failure) Error() string { return f.Code + ": " + f.Detail }

func fail(code, detail string) error { return &failure{Code: code, Detail: detail} }

// loop runs discovery until Stop: a first round shortly after start, then the traces, devices
// and Edge sources every interval and SNMP every snmpInterval. A tick that finds a round still
// running is skipped; an SNMP tick skipped that way is done with the next round.
func (m *Module) loop() {
	defer m.wg.Done()
	select {
	case <-m.ctx.Done():
		return
	case <-time.After(firstRunDelay):
	}
	m.tryRound(true, true)
	tick := time.NewTicker(m.interval)
	defer tick.Stop()
	var snmpTick <-chan time.Time
	if m.snmpInterval > 0 {
		t := time.NewTicker(m.snmpInterval)
		defer t.Stop()
		snmpTick = t.C
	}
	snmpDue := false
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-tick.C:
			if m.tryRound(true, snmpDue) {
				snmpDue = false
			}
		case <-snmpTick:
			snmpDue = !m.tryRound(false, true)
		}
	}
}

// tryRound runs a round unless one is already running, and reports whether it ran.
func (m *Module) tryRound(regular, snmp bool) bool {
	if !m.begin() {
		return false
	}
	defer m.end()
	m.round(m.ctx, regular, snmp, false)
	return true
}

func (m *Module) begin() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running || m.stopped {
		return false
	}
	m.running = true
	return true
}

func (m *Module) end() {
	m.mu.Lock()
	m.running = false
	m.mu.Unlock()
}

func (m *Module) isRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// round runs the chosen sources side by side; each records its own outcome, so one failing
// leaves the others alone. The traces source waits for the Edge and kube sources of the round:
// the containers and pods they report are how it tells a container's host.name from a machine.
func (m *Module) round(ctx context.Context, regular, snmp, force bool) {
	var wg sync.WaitGroup
	start := func(group *sync.WaitGroup, fn func(context.Context)) {
		group.Add(1)
		go func() {
			defer group.Done()
			fn(ctx)
		}()
	}
	if regular {
		var containers sync.WaitGroup
		start(&wg, m.runDevices)
		kubeLinks := make(chan []discover.Cluster, 1)
		if k := m.kubeSource(); k != nil {
			start(&containers, func(ctx context.Context) {
				kubeLinks <- m.runKube(ctx, k)
			})
		} else {
			close(kubeLinks)
		}
		start(&containers, func(ctx context.Context) { m.runEdges(ctx, kubeLinks) })
		start(&wg, func(ctx context.Context) {
			containers.Wait()
			m.runTraces(ctx)
			m.runMetrics(ctx)
		})
	}
	if snmp {
		start(&wg, func(ctx context.Context) { m.runSNMP(ctx, force) })
	}
	wg.Wait()
	if regular {
		if err := m.store.pruneTCPRTT(ctx, time.Now().UTC(), m.tcpRTTMaxRows); err != nil && ctx.Err() == nil {
			m.log.Warn("prune topology TCP RTT", "error", err)
		}
		nodes, edges, err := m.store.prune(ctx, pruneAfter, m.edgeRetention, m.edgeIdleAfter)
		if err != nil {
			m.log.Error("prune topology", "error", err)
		} else if nodes+edges > 0 {
			m.log.Info("pruned topology", "nodes", nodes, "edges", edges)
		}
	}
	// What this round changed goes on the presence timeline, which the console polls.
	if err := m.recordPresence(ctx); err != nil && ctx.Err() == nil {
		m.log.Error("record topology presence", "error", err)
	}
	m.assets.invalidate()
}

// outcome is what one run produced.
type outcome struct {
	nodes, edges int
	notes        []discover.Note
}

// record runs fn as one run of source in scope and stores the result. A panic in a source (a bug
// in turning a device's report into an observation) fails that run, not the server.
func (m *Module) record(ctx context.Context, source, scope, label string, fn func(context.Context) (outcome, error)) {
	if err := m.store.startRun(ctx, source, scope, label); err != nil {
		if ctx.Err() == nil {
			m.log.Error("record topology run", "source", source, "scope", scope, "error", err)
		}
		return
	}
	snmp := source == string(discover.SourceSNMP)
	result, err := func() (result outcome, err error) {
		defer func() {
			if r := recover(); r != nil {
				m.log.Error("topology source panicked", "source", source, "scope", scope, "panic", r)
				if snmp {
					err = fail("internal", "")
				} else {
					err = fail("failed", "internal error")
				}
			}
		}()
		return fn(ctx)
	}()
	var f *failure
	if err != nil && (!errors.As(err, &f) || (snmp && f.Code == "failed")) {
		if ctx.Err() == nil {
			m.log.Error("topology source failed", "source", source, "scope", scope, "error", err)
		}
		if snmp {
			f = &failure{Code: "internal"}
		} else {
			f = &failure{Code: "failed", Detail: err.Error()}
		}
	}
	// The outcome is stored even when the round is being cancelled, so the page does not show a run that never ends.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := m.store.finishRun(recordCtx, source, scope, f, result.notes, result.nodes, result.edges); err != nil {
		m.log.Error("record topology run", "source", source, "scope", scope, "error", err)
	}
}

func (m *Module) applyObservation(ctx context.Context, obs discover.Observation) (outcome, applied, error) {
	res, err := m.store.apply(ctx, obs)
	if err != nil {
		return outcome{}, res, err
	}
	return outcome{nodes: res.nodes, edges: res.edges, notes: append(obs.Notes, res.notes...)}, res, nil
}

func traceWindow(cursor, now time.Time, backfill bool) time.Duration {
	if backfill {
		return traceBackfill
	}
	if cursor.IsZero() {
		return traceWindowMax
	}
	return min(max(now.Sub(cursor)+traceWindowOverlap, traceWindowMin), traceWindowMax)
}

func activeSince(prev serviceActivity, now time.Time, silence time.Duration) time.Time {
	if prev.lastSpan.IsZero() {
		if prev.created.IsZero() {
			return now
		}
		return prev.created
	}
	if now.Sub(prev.lastSpan) <= silence && !prev.activeSince.IsZero() {
		return prev.activeSince
	}
	return now
}

// runTraces reads services, calls and the hosts services run on from the trace store. First, and
// whether or not the trace store answers, it deletes the machines an earlier run made of names
// now known as containers', whether or not their services sent a span since.
func (m *Module) runTraces(ctx context.Context) {
	m.record(ctx, string(discover.SourceTraces), "", "", func(ctx context.Context) (outcome, error) {
		ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		containers := m.containerNames(ctx)
		n, kept, err := m.store.forgetTracedContainerHosts(ctx, containers)
		if err != nil {
			return outcome{}, err
		}
		if n > 0 {
			m.log.Info("forget traced container hosts", "hosts", n)
		}
		slices.Sort(kept)
		if !slices.Equal(kept, m.tracedKept) {
			if len(kept) > 0 {
				m.log.Info("keep traced container hosts with manual relations", "hosts", kept)
			}
			m.tracedKept = kept
		}
		services, err := m.telemetry.Services(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		// The service overview remembers idle services beyond the window used to discover topology.
		services = slices.DeleteFunc(slices.Clone(services), func(s telemetry.ServiceState) bool { return s.HistoricalOnly })
		now := time.Now()
		var backfill bool
		if m.traceCursor.IsZero() {
			has, err := m.store.hasTrafficEdges(ctx, string(discover.SourceTraces))
			if err != nil {
				return outcome{}, err
			}
			backfill = !has
		}
		window := traceWindow(m.traceCursor, now, backfill)
		calls, err := m.telemetry.ServiceGraph(ctx, window)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		// Spans within the window say a service is up now only when the window is no longer than the
		// silence that would say it is down: a backfill or a first round reads at most that far.
		active, err := m.telemetry.ActiveServices(ctx, min(window, m.traceSilence))
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		prev, err := m.store.serviceActivity(ctx)
		if err != nil {
			return outcome{}, err
		}
		hosts, err := m.telemetry.ServiceHosts(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		byKey := make(map[string]discover.Service, len(services))
		for _, s := range services {
			// Services known only from logs or scrape jobs have no place in the call graph.
			if s.Source == string(discover.SourceTraces) {
				key := discover.ServiceKey(s.Namespace, s.Environment, s.Name)
				byKey[key] = discover.Service{Name: s.Name, Namespace: s.Namespace, Environment: s.Environment}
			}
		}
		for _, s := range active {
			key := discover.ServiceKey(s.Namespace, s.Environment, s.Name)
			if _, known := byKey[key]; !known {
				services = append(services, telemetry.ServiceState{Name: s.Name, Namespace: s.Namespace, Environment: s.Environment, Source: string(discover.SourceTraces)})
			}
			byKey[key] = discover.Service{Name: s.Name, Namespace: s.Namespace, Environment: s.Environment,
				LastSpanAt: now, ActiveSince: activeSince(prev[key], now, m.traceSilence)}
		}
		var g discover.ServiceGraph
		for _, s := range byKey {
			g.Services = append(g.Services, s)
		}
		extra, err := m.store.pendingCallEnds(ctx)
		if err != nil {
			m.log.Warn("read pending call ends", "error", err)
			extra = nil
		}
		calls, notes := m.addTraceHandoffs(ctx, services, calls, extra, func() time.Time { return now })
		for _, c := range calls {
			g.Calls = append(g.Calls, discover.Call{Client: c.Client, ClientNamespace: c.ClientNamespace, ClientEnvironment: c.ClientEnvironment,
				Server: c.Server, ServerNamespace: c.ServerNamespace, ServerEnvironment: c.ServerEnvironment,
				ConnectionType: c.ConnectionType, VirtualNode: c.VirtualNode, DBSystem: c.DBSystem,
				ServerAddress: c.ServerAddress, ServerPort: c.ServerPort, Rate: c.Rate, FailedRate: c.FailedRate, Traffic: c.Traffic, Via: c.Via})
		}
		for _, h := range hosts {
			if containers.Has(h.Host) {
				// A pod or a known container: the kube and Edge sources tie it, it is not a machine.
				continue
			}
			g.Hosts = append(g.Hosts, discover.ServiceHost{Service: h.Service, Namespace: h.Namespace, Environment: h.Environment, Host: h.Host})
		}
		result, _, err := m.applyObservation(ctx, discover.FromServiceGraph(g))
		result.notes = append(result.notes, notes...)
		if err != nil {
			return result, err
		}
		m.traceCursor = now
		return result, nil
	})
}

func (m *Module) runMetrics(ctx context.Context) {
	// Publish only the current committed round. Historical monitor edges remain
	// visible in topology after a target disappears, but must not keep a check alive.
	var next *scrapeSnapshot
	m.record(ctx, string(discover.SourceMetrics), "", "", func(ctx context.Context) (outcome, error) {
		ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		relations, err := m.telemetry.ExporterRelations(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		targets, err := m.telemetry.ScrapeTargets(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		observed := time.Now().UTC()
		hosts, err := m.store.metricsHosts(ctx)
		if err != nil {
			return outcome{}, err
		}
		in := discover.MetricsInput{Hosts: hosts, Prometheus: m.prometheusAddr,
			Relations: make([]discover.ExporterRelationIn, 0, len(relations)),
			Targets:   make([]discover.ScrapeTargetIn, 0, len(targets))}
		for _, relation := range relations {
			in.Relations = append(in.Relations, discover.ExporterRelationIn(relation))
		}
		for _, target := range targets {
			in.Targets = append(in.Targets, discover.ScrapeTargetIn(target))
		}
		obs := discover.FromMetrics(in)
		result, applied, err := m.applyObservation(ctx, obs)
		if err == nil {
			next = matchScrapes(observed, in.Targets, obs.Edges, applied.ids)
		}
		return result, err
	})
	m.mu.Lock()
	if !m.stopped && ctx.Err() == nil {
		m.scrapes.Store(next)
	} else {
		m.scrapes.Store(nil)
	}
	m.mu.Unlock()
	m.assets.invalidate()
}

// addTraceHandoffs fills direct cross-service calls that are missing from the service graph.
func (m *Module) addTraceHandoffs(ctx context.Context, services []telemetry.ServiceState, calls []telemetry.GraphEdge, extra []string, now func() time.Time) ([]telemetry.GraphEdge, []discover.Note) {
	known := make(map[string]bool, len(services))
	for _, service := range services {
		if service.Source == string(discover.SourceTraces) && service.Name != "" {
			known[service.Name] = true
		}
	}
	clients := make(map[string]bool, len(calls))
	seen := make(map[[2]string]bool, len(calls))
	candidates := slices.Clone(extra)
	for _, c := range calls {
		clients[c.Client] = true
		seen[[2]string{c.Client, c.Server}] = true
		if c.Client != "" && c.Server != "" && c.ConnectionType == "virtual_node" &&
			(c.VirtualNode == "client" || (c.VirtualNode == "" && known[c.Server] && !known[c.Client])) {
			candidates = append(candidates, c.Server)
		}
	}
	for name := range known {
		if !clients[name] {
			candidates = append(candidates, name)
		}
	}
	sort.Strings(candidates)
	candidates = slices.Compact(candidates)

	at := now()
	due, skipped := m.handoffs.due(candidates, at, handoffsPerRound)
	var overloadedService string
	for _, service := range due {
		children, err := m.telemetry.TraceChildren(ctx, service)
		if err == nil {
			m.handoffs.record(service, children, at)
		} else if telemetry.Overloaded(err) {
			overloadedService = service // the others due this round still run: at most handoffsPerRound searches
		}
	}
	// A success resets the step, but any overload this round still pauses the next round.
	remaining := skipped - 1
	if overloadedService != "" {
		rounds, grew := m.handoffs.failed(m.interval)
		remaining = rounds
		if grew {
			m.log.Warn("back off trace handoffs", "service", overloadedService, "skip_rounds", rounds)
		}
	}
	var notes []discover.Note
	if skipped > 0 || overloadedService != "" {
		notes = append(notes, discover.Note{Code: "trace_links_unavailable", Params: map[string]any{"skip_rounds": remaining}})
	}
	for _, edge := range m.handoffs.edges(at) {
		if !seen[[2]string{edge.client, edge.server}] {
			calls = append(calls, telemetry.GraphEdge{Client: edge.client, Server: edge.server, Traffic: edge.fresh, Via: "trace_parent"})
		}
	}
	return calls, notes
}

// containerNames are the names a process in a container or pod may report as host.name: the pods
// the kube source last read, over every cluster, and the ids, pods and own host names of the
// containers the Edges listed, as stored.
// It reads no cluster and asks no Edge, so a hung one never holds up the traces source; a failed
// read of the stored containers is logged and leaves only the pods.
func (m *Module) containerNames(ctx context.Context) discover.ContainerNames {
	pods := []string{}
	m.podsMu.Lock()
	for _, names := range m.pods {
		for pod := range names {
			pods = append(pods, pod)
		}
	}
	m.podsMu.Unlock()
	ids, stored, err := m.store.containers(ctx)
	if err != nil {
		m.log.Warn("list containers for traced host names", "error", err)
	}
	return discover.NewContainerNames(ids, append(pods, stored...))
}

// rememberPods keeps the pod names of the clusters read this round, and forgets clusters no longer
// configured; a cluster that could not be read keeps its last set.
func (m *Module) rememberPods(inventories []kube.Inventory) {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	next := map[int64]map[string]bool{}
	for _, inv := range inventories {
		if inv.Err != nil {
			if last, ok := m.pods[inv.ClusterID]; ok {
				next[inv.ClusterID] = last
			}
			continue
		}
		pods := map[string]bool{}
		for _, w := range inv.Workloads {
			for _, pod := range w.Pods {
				pods[strings.ToLower(pod)] = true
			}
		}
		next[inv.ClusterID] = pods
	}
	m.pods = next
}

// inventories asks package kube what every cluster holds; a panic in it fails this run of the
// source, not the server.
func (m *Module) inventories(ctx context.Context, k Kube) (list []kube.Inventory, err error) {
	defer func() {
		if r := recover(); r != nil {
			m.log.Error("kubernetes inventories panicked", "panic", r)
			err = fmt.Errorf("kubernetes inventories panicked: %v", r)
		}
	}()
	return k.Inventories(ctx)
}

// runKube reads every configured cluster, one run each. The runs of clusters no longer configured
// are forgotten, as the discovery page lists only what exists. A cluster whose Edge is busy is
// tried again next round: its last result stands and it is not marked failed.
func (m *Module) runKube(ctx context.Context, k Kube) []discover.Cluster {
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	inventories, err := m.inventories(ctx, k)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list kubernetes clusters for topology", "error", err)
		}
		return nil
	}
	m.rememberPods(inventories)
	scopes := make([]string, 0, len(inventories))
	for _, inv := range inventories {
		scopes = append(scopes, strconv.FormatInt(inv.ClusterID, 10))
	}
	if err := m.store.forgetRuns(ctx, string(discover.SourceKube), scopes); err != nil && ctx.Err() == nil {
		m.log.Error("forget topology runs", "source", discover.SourceKube, "error", err)
	}
	// The hints are optional: without telemetry, workloads are still drawn, only not tied to services.
	var hints discover.ServiceHints
	if list, err := m.telemetry.ServiceWorkloads(ctx); err == nil {
		for _, w := range list {
			hints.Workloads = append(hints.Workloads, discover.ServiceWorkload{Service: w.Service, Namespace: w.Namespace,
				Environment: w.Environment, Cluster: w.Cluster, KubeNamespace: w.KubeNamespace,
				Deployment: w.Deployment, StatefulSet: w.StatefulSet, DaemonSet: w.DaemonSet})
		}
	}
	if list, err := m.telemetry.ServiceHosts(ctx); err == nil {
		for _, h := range list {
			hints.Hosts = append(hints.Hosts, discover.ServiceHost{Service: h.Service, Namespace: h.Namespace, Environment: h.Environment, Host: h.Host})
		}
	}
	var linkClusters []discover.Cluster
	for _, inv := range inventories {
		scope := strconv.FormatInt(inv.ClusterID, 10)
		if inv.Err != nil && inv.Err.Code == "edge_busy" {
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
			if err := m.store.deferRun(recordCtx, string(discover.SourceKube), scope, inv.Cluster, inv.Err.Code); err != nil {
				m.log.Error("record topology run", "source", discover.SourceKube, "scope", scope, "error", err)
			}
			cancel()
			continue
		}
		m.record(ctx, string(discover.SourceKube), scope, inv.Cluster, func(ctx context.Context) (outcome, error) {
			if inv.Err != nil {
				params := map[string]any{"reason": inv.Err.Code}
				for k, v := range inv.Err.Params {
					params[k] = v
				}
				return outcome{}, &failure{Code: "cluster_unreachable", Params: params}
			}
			cluster := clusterOf(inv)
			result, _, err := m.applyObservation(ctx, discover.FromCluster(cluster, hints))
			if err == nil {
				linkClusters = append(linkClusters, cluster)
			}
			return result, err
		})
	}
	return linkClusters
}

func clusterOf(inv kube.Inventory) discover.Cluster {
	c := discover.Cluster{ID: inv.ClusterID, Name: inv.Cluster, Truncated: inv.Truncated, Orphans: inv.Orphans}
	if len(inv.ServiceEndpoints) > 0 {
		c.ServiceEndpoints = make(map[netip.AddrPort]discover.ClusterService, len(inv.ServiceEndpoints))
		for endpoint, service := range inv.ServiceEndpoints {
			c.ServiceEndpoints[endpoint] = discover.ClusterService{Namespace: service.Namespace, Name: service.Name}
		}
	}
	for _, n := range inv.Nodes {
		c.Nodes = append(c.Nodes, discover.ClusterNode{Name: n.Name, Hostname: n.Hostname, InternalIPs: n.InternalIPs, Ready: n.Ready})
	}
	for _, w := range inv.Workloads {
		c.Workloads = append(c.Workloads, discover.Workload{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name, Status: w.Status,
			Desired: w.Desired, Ready: w.Ready, Restarts: w.Restarts, Pods: w.Pods, Nodes: w.Nodes, ServiceAddresses: w.ServiceAddresses})
	}
	return c
}

func managedHost(d devices.Device) discover.ManagedHost {
	return discover.ManagedHost{
		DeviceID: d.ID, Name: d.Name, Interfaces: d.Facts.Interfaces,
		Platform: strings.TrimSpace(d.Facts.Platform + " " + d.Facts.PlatformVersion),
	}
}

func (m *Module) runDevices(ctx context.Context) {
	m.record(ctx, string(discover.SourceDevices), "", "", func(ctx context.Context) (outcome, error) {
		ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		list, err := m.devices.Devices(ctx)
		if err != nil {
			return outcome{}, err
		}
		hosts := make([]discover.ManagedHost, 0, len(list))
		for _, d := range list {
			hosts = append(hosts, managedHost(d))
		}
		result, _, err := m.applyObservation(ctx, discover.FromDevices(hosts))
		return result, err
	})
}

// runEdges asks every online Edge what it sees; an offline one is not asked and keeps its last run.
func (m *Module) runEdges(ctx context.Context, kubeLinks ...<-chan []discover.Cluster) {
	list, err := m.devices.Devices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list devices for topology", "error", err)
		}
		return
	}
	// Optional: without them containers are still drawn, only not tied to the services in them.
	var services []discover.ServiceHost
	if hosts, err := m.telemetry.ServiceHosts(ctx); err != nil {
		if ctx.Err() == nil {
			m.log.Warn("list service hosts for containers", "error", err)
		}
	} else {
		for _, h := range hosts {
			services = append(services, discover.ServiceHost{Service: h.Service, Namespace: h.Namespace, Environment: h.Environment, Host: h.Host})
		}
	}
	// Optional: without them inferred services keep the keys they were inferred with.
	strong, err := m.store.knownServices(ctx)
	if err != nil && ctx.Err() == nil {
		m.log.Warn("load known services for inferred identities", "error", err)
	}
	for i, k := range strong {
		for _, h := range services {
			if h.Service == k.Name && h.Namespace == k.Namespace && h.Environment == k.Environment {
				strong[i].HostNames = append(strong[i].HostNames, h.Host)
			}
		}
	}
	sem := make(chan struct{}, edgeConcurrency)
	var wg sync.WaitGroup
	var linksMu sync.Mutex
	var links []discover.HostLinks
	for _, d := range list {
		if d.Status != "online" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			m.record(ctx, string(discover.SourceEdge), strconv.FormatInt(d.ID, 10), d.Name, func(ctx context.Context) (outcome, error) {
				var seen edgeproto.HostObservation
				if err := m.callEdge(ctx, d.ID, edgeproto.MethodTopologyObserve, nil, m.observeTimeout, &seen); err != nil {
					return outcome{}, err
				}
				if err := m.store.recordTCPRTTHistory(ctx, d.ID, time.Now().UTC(), seen); err != nil && ctx.Err() == nil {
					m.log.Warn("record topology TCP RTT", "device", d.ID, "error", err)
				}
				capHost(&seen)
				host := managedHost(d)
				obs := discover.AlignInferred(discover.FromHost(host, seen, services), strong)
				result, res, err := m.applyObservation(ctx, obs)
				if err != nil {
					return result, err
				}
				m.recordResources(d.ID, seen.Containers, time.Now().UTC())
				link := discover.HostLinks{Host: host, Seen: seen, Conns: discover.ConnsOf(seen)}
				linksMu.Lock()
				links = append(links, link)
				linksMu.Unlock()
				// A complete container snapshot proves absence; truncated, failed and unknown
				// reads keep unseen nodes until a complete read or stale cleanup.
				switch state, _, _ := discover.ContainersState(seen); state {
				case discover.ContainersCollected, discover.ContainersNotEnabled:
					var keep []string
					for _, n := range obs.Nodes {
						if n.Kind == discover.KindContainer {
							keep = append(keep, n.Key)
						}
					}
					if err := m.store.syncContainers(ctx, res.ids["self"], keep, seen.Truncated["containers"]); err != nil {
						return result, err
					}
				}
				return result, nil
			})
		}()
	}
	wg.Wait()
	if len(links) > 0 {
		var clusters []discover.Cluster
		if len(kubeLinks) > 0 {
			select {
			case clusters = <-kubeLinks[0]:
			case <-ctx.Done():
				return
			}
		}
		if _, err := m.store.apply(ctx, discover.FromConnections(links, clusters...)); err != nil {
			m.log.Error("apply topology instance links", "error", err)
		}
		services, err := m.store.unplacedServices(ctx)
		if err != nil {
			m.log.Warn("load topology services for container name placement", "error", err)
		} else if len(services) > 0 {
			known, err := m.store.knownContainers(ctx)
			if err != nil {
				m.log.Warn("load topology containers for container name placement", "error", err)
			} else {
				obs := discover.FromContainerNames(links, known, services)
				if len(obs.Edges) > 0 {
					if _, err := m.store.apply(ctx, obs); err != nil {
						m.log.Warn("apply topology container name placement", "error", err)
					}
				}
				for _, note := range obs.Notes {
					m.log.Warn("topology container name placement", "code", note.Code, "params", note.Params)
				}
			}
		}
	}
	if err := m.store.removeInfrastructureServices(ctx); err != nil && ctx.Err() == nil {
		m.log.Warn("remove topology infrastructure services", "error", err)
	}
}

// callEdge sends one request to an Edge and decodes the answer; a failure comes back as a *failure.
func (m *Module) callEdge(ctx context.Context, deviceID int64, method string, params any, timeout time.Duration, into any) error {
	value, _ := m.edgeSlots.LoadOrStore(deviceID, make(chan struct{}, edgeConcurrencyPerDevice))
	slots := value.(chan struct{})
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return fail("edge_busy", ctx.Err().Error())
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := m.devices.Call(callCtx, deviceID, method, params)
	var edgeErr *devices.EdgeError
	switch {
	case err == nil:
	case errors.Is(err, devices.ErrNotConnected), errors.Is(err, devices.ErrDisconnected):
		return fail("device_offline", "")
	case errors.As(err, &edgeErr) && edgeErr.Code == edgeproto.CodeBusy,
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fail("edge_busy", err.Error())
	case errors.Is(err, devices.ErrEdgeOutdated):
		return fail("edge_outdated", err.Error())
	default:
		return fail("failed", err.Error())
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fail("failed", "decode "+method+" answer: "+err.Error())
	}
	return nil
}

// runSNMP walks the network of every enabled profile, each through its own Edge.
func (m *Module) runSNMP(ctx context.Context, force bool) {
	profiles, err := m.store.profiles(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list snmp profiles", "error", err)
		}
		return
	}
	list, listErr := m.devices.Devices(ctx)
	byID := map[int64]devices.Device{}
	for _, d := range list {
		byID[d.ID] = d
	}
	var wg sync.WaitGroup
	for _, p := range profiles {
		if !p.Enabled {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.record(ctx, string(discover.SourceSNMP), strconv.FormatInt(p.ID, 10), p.Name, func(ctx context.Context) (outcome, error) {
				if listErr != nil {
					return outcome{}, listErr
				}
				d, ok := byID[p.EdgeDeviceID]
				switch {
				case !ok:
					return outcome{}, fail("device_missing", "")
				case d.Status != "online":
					return outcome{}, fail("device_offline", d.Name)
				}
				return m.scanProfile(ctx, p, force)
			})
		}()
	}
	wg.Wait()
}

func (m *Module) scanProfile(ctx context.Context, p profile, force bool) (outcome, error) {
	credential, err := m.credential(p)
	if err != nil {
		return outcome{}, err
	}
	responders := p.Responders
	probed := force || p.ProbedAt == nil || p.ProbeDue
	var probe edgeproto.SNMPProbeResult
	var notes []discover.Note
	if probed {
		if err := m.callEdge(ctx, p.EdgeDeviceID, edgeproto.MethodSNMPProbe,
			edgeproto.SNMPProbeParams{Targets: p.Targets, Credential: credential}, m.probeTimeout, &probe); err != nil {
			return outcome{}, err
		}
		responders = make([]string, 0, len(probe.Responders))
		for _, r := range probe.Responders {
			responders = append(responders, r.Address)
		}
		if err := m.store.saveResponders(ctx, p.ID, responders); err != nil {
			return outcome{}, err
		}
		notes = append(notes, discover.Note{Code: "probe_summary", Params: map[string]any{"probed": probe.Probed, "responders": len(responders)}})
		if probe.Truncated {
			notes = append(notes, discover.Note{Code: "probe_truncated", Params: map[string]any{"limit": edgeproto.MaxProbeAddresses}})
		}
		if len(probe.Invalid) > 0 {
			targets := make([]string, 0, len(probe.Invalid))
			for target := range probe.Invalid {
				targets = append(targets, target)
			}
			sort.Strings(targets)
			notes = append(notes, discover.Note{Code: "targets_invalid", Params: map[string]any{"targets": targets}})
		}
	}
	known, err := m.store.snmpNodes(ctx, p.ID)
	if err != nil {
		return outcome{}, err
	}
	skipped := map[string]bool{}
	// Only a complete probe can establish that a previously known device stopped answering.
	markFailing := func(walkedOK, failed map[string]bool) error {
		for address, id := range known {
			if walkedOK[address] || skipped[address] {
				continue
			}
			code := "snmp_walk_failed"
			if !failed[address] {
				if !probed || probe.Truncated {
					continue
				}
				code = "snmp_no_probe_answer"
			}
			if err := m.store.markSNMP(ctx, []int64{id}, p.ID, because(code, nil)); err != nil {
				return err
			}
		}
		return nil
	}
	if len(responders) == 0 {
		if err := markFailing(nil, nil); err != nil {
			return outcome{}, err
		}
		return outcome{notes: notes}, fail("no_responders", "")
	}

	type walked struct {
		device edgeproto.SNMPDevice
		err    error
	}
	results := make([]walked, len(responders))
	var wg sync.WaitGroup
	for i, address := range responders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].err = m.callEdge(ctx, p.EdgeDeviceID, edgeproto.MethodSNMPWalkProfile,
				edgeproto.SNMPWalkProfileParams{Address: address, Credential: credential, Profiles: snmpprofiles.Current().Wire()},
				m.walkTimeout, &results[i].device)
			capDevice(&results[i].device)
			results[i].device.Address = address
		}()
	}
	wg.Wait()

	var good []edgeproto.SNMPDevice
	failed := map[string]bool{}
	for _, r := range results {
		if r.err != nil {
			var f *failure
			if errors.As(r.err, &f) && (f.Code == "edge_busy" || f.Code == "device_offline") {
				skipped[r.device.Address] = true
				notes = append(notes, discover.Note{Code: "walk_skipped", Params: map[string]any{"address": r.device.Address, "reason": f.Code}})
				continue
			}
			failed[r.device.Address] = true
			m.log.Debug("SNMP walk failed", "profile_id", p.ID, "address", r.device.Address, "error", r.err)
			notes = append(notes, discover.Note{Code: "walk_failed", Params: map[string]any{"address": r.device.Address}})
			continue
		}
		good = append(good, r.device)
	}
	if len(good) == 0 {
		if err := markFailing(nil, failed); err != nil {
			return outcome{}, err
		}
		if len(failed) > 0 {
			return outcome{notes: notes}, fail("snmp_walks_failed", "")
		}
		return outcome{notes: notes}, nil
	}

	obs := discover.FromSNMP(p.Name, good)
	result, res, err := m.applyObservation(ctx, obs)
	if err != nil {
		return outcome{}, err
	}
	result.notes = append(notes, result.notes...)
	walkedOK := map[string]bool{}
	for _, d := range good {
		walkedOK[d.Address] = true
	}
	var okIDs []int64
	for _, n := range obs.Nodes {
		address, _ := n.Attrs[discover.AttrAddress].(string)
		if !n.Weak && n.Owner == "" && walkedOK[address] {
			okIDs = append(okIDs, res.ids[n.Ref])
		}
	}
	if err := m.store.markSNMP(ctx, okIDs, p.ID, nil); err != nil {
		return outcome{}, err
	}
	if err := markFailing(walkedOK, failed); err != nil {
		return outcome{}, err
	}
	return result, nil
}

func capHost(seen *edgeproto.HostObservation) {
	seen.Listeners = seen.Listeners[:min(len(seen.Listeners), edgeproto.MaxListeners)]
	seen.Connections = seen.Connections[:min(len(seen.Connections), edgeproto.MaxConnections)]
	seen.ARP = seen.ARP[:min(len(seen.ARP), edgeproto.MaxARPEntries)]
	seen.LLDP = seen.LLDP[:min(len(seen.LLDP), edgeproto.MaxSNMPNeighbors)]
	capString := func(s string, limit int) string {
		if len(s) <= limit {
			return s
		}
		for !utf8.RuneStart(s[limit]) {
			limit--
		}
		return s[:limit]
	}
	for i := range seen.Listeners {
		l := &seen.Listeners[i]
		l.NetScope = capString(l.NetScope, 128)
		l.Container = capString(l.Container, 128)
		if service := l.Service; service != nil {
			service.Name = capString(service.Name, edgeproto.MaxContainerString)
			service.Namespace = capString(service.Namespace, edgeproto.MaxContainerString)
			service.Environment = capString(service.Environment, edgeproto.MaxContainerString)
			service.Source = capString(service.Source, 32)
		}
	}
	for i := range seen.Connections {
		c := &seen.Connections[i]
		c.NetScope = capString(c.NetScope, 128)
		c.Container = capString(c.Container, 128)
		c.LocalAddr = capString(c.LocalAddr, 64)
		if service := c.Service; service != nil {
			service.Name = capString(service.Name, edgeproto.MaxContainerString)
			service.Namespace = capString(service.Namespace, edgeproto.MaxContainerString)
			service.Environment = capString(service.Environment, edgeproto.MaxContainerString)
			service.Source = capString(service.Source, 32)
		}
	}
	containers := seen.Containers[:0]
	dropped := 0
	for _, c := range seen.Containers {
		if c.ID == "" || len(c.ID) > 128 || len(containers) == edgeproto.MaxContainers {
			dropped++
			continue
		}
		c.Name = capString(c.Name, edgeproto.MaxContainerString)
		c.Image = capString(c.Image, edgeproto.MaxContainerString)
		c.Runtime = capString(c.Runtime, edgeproto.MaxContainerString)
		c.Pod = capString(c.Pod, edgeproto.MaxContainerString)
		c.Namespace = capString(c.Namespace, edgeproto.MaxContainerString)
		c.NetworkMode = capString(c.NetworkMode, edgeproto.MaxContainerString)
		c.NetScope = capString(c.NetScope, edgeproto.MaxContainerString)
		c.Networks = c.Networks[:min(len(c.Networks), edgeproto.MaxContainerNetworks)]
		for i := range c.Networks {
			n := &c.Networks[i]
			n.Name = capString(n.Name, edgeproto.MaxContainerString)
			n.IP = capString(n.IP, 64)
			n.IPv6 = capString(n.IPv6, 64)
			n.Aliases = n.Aliases[:min(len(n.Aliases), edgeproto.MaxContainerAliases)]
			for j := range n.Aliases {
				n.Aliases[j] = capString(n.Aliases[j], edgeproto.MaxContainerString)
			}
		}
		if len(c.Labels) > 0 {
			keys := make([]string, 0, len(c.Labels))
			for key := range c.Labels {
				if edgeproto.KeepContainerLabel(key) {
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			keys = keys[:min(len(keys), edgeproto.MaxContainerLabels)]
			labels := make(map[string]string, len(keys))
			for _, key := range keys {
				name := capString(key, edgeproto.MaxContainerString)
				if _, exists := labels[name]; !exists {
					labels[name] = capString(c.Labels[key], edgeproto.MaxContainerString)
				}
			}
			c.Labels = labels
		}
		if service := c.Service; service != nil {
			service.Name = capString(service.Name, edgeproto.MaxContainerString)
			service.Namespace = capString(service.Namespace, edgeproto.MaxContainerString)
			service.Environment = capString(service.Environment, edgeproto.MaxContainerString)
			service.Source = capString(service.Source, 32)
		}
		switch c.State {
		case "running", "created", "exited", "paused", "restarting", "dead", "unknown":
		default:
			c.State = "unknown"
		}
		c.Ports = c.Ports[:min(len(c.Ports), edgeproto.MaxContainerPorts)]
		for i := range c.Ports {
			switch c.Ports[i].Protocol {
			case "tcp", "udp", "sctp":
			default:
				c.Ports[i].Protocol = ""
			}
			c.Ports[i].HostIP = capString(c.Ports[i].HostIP, 64)
		}
		containers = append(containers, c)
	}
	seen.Containers = containers
	if dropped > 0 {
		if seen.Truncated == nil {
			seen.Truncated = map[string]int{}
		}
		seen.Truncated["containers"] += dropped
	}
}

func capDevice(dev *edgeproto.SNMPDevice) {
	dev.Interfaces = dev.Interfaces[:min(len(dev.Interfaces), edgeproto.MaxSNMPInterfaces)]
	dev.Addresses = dev.Addresses[:min(len(dev.Addresses), edgeproto.MaxSNMPAddresses)]
	dev.LLDPPorts = dev.LLDPPorts[:min(len(dev.LLDPPorts), edgeproto.MaxSNMPInterfaces)]
	dev.LLDPNeighbors = dev.LLDPNeighbors[:min(len(dev.LLDPNeighbors), edgeproto.MaxSNMPNeighbors)]
	dev.CDPNeighbors = dev.CDPNeighbors[:min(len(dev.CDPNeighbors), edgeproto.MaxSNMPNeighbors)]
	dev.BridgePorts = dev.BridgePorts[:min(len(dev.BridgePorts), edgeproto.MaxSNMPBridgePorts)]
	dev.FDB = dev.FDB[:min(len(dev.FDB), edgeproto.MaxFDBEntries)]
	dev.ARP = dev.ARP[:min(len(dev.ARP), edgeproto.MaxSNMPARPEntries)]
}

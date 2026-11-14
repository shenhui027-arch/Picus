package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
)

const (
	edgeConcurrency          = 8 // Edges asked at once
	edgeConcurrencyPerDevice = 4 // leaves room in the Edge's eight slots
	// sourceTimeout bounds one run of the traces or devices source.
	sourceTimeout = 2 * time.Minute
	recordTimeout = 5 * time.Second
	pruneAfter    = 7 * 24 * time.Hour
	probeEvery    = time.Hour
)

// sources are the automatic sources, in the order the discovery page lists them.
var sources = []string{string(discover.SourceTraces), string(discover.SourceDevices), string(discover.SourceEdge), string(discover.SourceSNMP),
	string(discover.SourceKube)}

// failure is why a run failed: a stable code the console words, the raw error text, and parameters
// for the console. cluster_unreachable carries package kube's reason as params: "reason" (its
// code) plus that reason's own parameters.
type failure struct {
	Code   string         `json:"code"` // edge_outdated, edge_busy, device_offline, device_missing, upstream_unreachable, no_responders, cluster_unreachable, failed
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
// leaves the others alone.
func (m *Module) round(ctx context.Context, regular, snmp, force bool) {
	var wg sync.WaitGroup
	start := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(ctx)
		}()
	}
	if regular {
		start(m.runTraces)
		start(m.runDevices)
		start(m.runEdges)
		if k := m.kubeSource(); k != nil {
			start(func(ctx context.Context) { m.runKube(ctx, k) })
		}
	}
	if snmp {
		start(func(ctx context.Context) { m.runSNMP(ctx, force) })
	}
	wg.Wait()
	if regular {
		nodes, edges, err := m.store.prune(ctx, pruneAfter)
		if err != nil {
			m.log.Error("prune topology", "error", err)
		} else if nodes+edges > 0 {
			m.log.Info("pruned topology", "nodes", nodes, "edges", edges)
		}
	}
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
	result, err := func() (result outcome, err error) {
		defer func() {
			if r := recover(); r != nil {
				m.log.Error("topology source panicked", "source", source, "scope", scope, "panic", r)
				err = fail("failed", "internal error")
			}
		}()
		return fn(ctx)
	}()
	var f *failure
	if err != nil && !errors.As(err, &f) {
		if ctx.Err() == nil {
			m.log.Error("topology source failed", "source", source, "scope", scope, "error", err)
		}
		f = &failure{Code: "failed", Detail: err.Error()}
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

func (m *Module) runTraces(ctx context.Context) {
	m.record(ctx, string(discover.SourceTraces), "", "", func(ctx context.Context) (outcome, error) {
		ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		services, err := m.telemetry.Services(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		calls, err := m.telemetry.ServiceGraph(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		hosts, err := m.telemetry.ServiceHosts(ctx)
		if err != nil {
			return outcome{}, fail("upstream_unreachable", err.Error())
		}
		var g discover.ServiceGraph
		for _, s := range services {
			// Services known only from logs or scrape jobs have no place in the call graph.
			if s.Source == "traces" {
				g.Services = append(g.Services, discover.Service{Name: s.Name, Namespace: s.Namespace, Environment: s.Environment})
			}
		}
		for _, c := range calls {
			g.Calls = append(g.Calls, discover.Call{Client: c.Client, ClientNamespace: c.ClientNamespace, ClientEnvironment: c.ClientEnvironment,
				Server: c.Server, ServerNamespace: c.ServerNamespace, ServerEnvironment: c.ServerEnvironment,
				ConnectionType: c.ConnectionType, VirtualNode: c.VirtualNode, DBSystem: c.DBSystem,
				ServerAddress: c.ServerAddress, ServerPort: c.ServerPort, Rate: c.Rate, FailedRate: c.FailedRate})
		}
		g.Hosts = machineHosts(hosts, m.podNames())
		if list, err := m.devices.Devices(ctx); err == nil { // without it no service is placed on a machine
			for _, d := range list {
				g.Machines = append(g.Machines, d.Name, d.Facts.Hostname)
			}
		}
		result, _, err := m.applyObservation(ctx, discover.FromServiceGraph(g))
		return result, err
	})
}

// machineHosts keeps the hosts that are machines: a pod or a container (pods, from podNames) is
// tied by the kube and Edge sources, and its name changes with every rollout.
func machineHosts(hosts []telemetry.ServiceHost, pods map[string]bool) []discover.ServiceHost {
	var out []discover.ServiceHost
	for _, h := range hosts {
		if !pods[strings.ToLower(strings.TrimSpace(h.Host))] {
			out = append(out, discover.ServiceHost{Service: h.Service, Namespace: h.Namespace, Environment: h.Environment, Host: h.Host})
		}
	}
	return out
}

// podNames is the set of pod names the kube source last read, over every cluster, and of the
// container host names the Edges last listed. It only reads what runKube and runEdges remembered,
// so a hung cluster or Edge never holds up the traces source; before the first read it is empty
// and nothing is filtered.
func (m *Module) podNames() map[string]bool {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	out := map[string]bool{}
	for _, pods := range m.pods {
		for pod := range pods {
			out[pod] = true
		}
	}
	for _, names := range m.containerNames {
		for _, name := range names {
			out[name] = true
		}
	}
	return out
}

// rememberContainers keeps the container host names of one device after its Edge reported: a full
// list replaces the last one, collection turned off forgets it, a failed or unknown read keeps it.
func (m *Module) rememberContainers(deviceID int64, seen edgeproto.HostObservation) {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	if m.containerNames == nil {
		m.containerNames = map[int64][]string{}
	}
	switch state, _, _ := discover.ContainersState(seen); state {
	case discover.ContainersCollected:
		m.containerNames[deviceID] = discover.ContainerHostNames(seen.Containers)
	case discover.ContainersNotEnabled:
		delete(m.containerNames, deviceID)
	}
}

// forgetContainers drops the container host names of devices no longer in the list.
func (m *Module) forgetContainers(list []devices.Device) {
	m.podsMu.Lock()
	defer m.podsMu.Unlock()
	known := map[int64]bool{}
	for _, d := range list {
		known[d.ID] = true
	}
	for id := range m.containerNames {
		if !known[id] {
			delete(m.containerNames, id)
		}
	}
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
func (m *Module) runKube(ctx context.Context, k Kube) {
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	inventories, err := m.inventories(ctx, k)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list kubernetes clusters for topology", "error", err)
		}
		return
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
			result, _, err := m.applyObservation(ctx, discover.FromCluster(clusterOf(inv), hints))
			return result, err
		})
	}
}

func clusterOf(inv kube.Inventory) discover.Cluster {
	c := discover.Cluster{ID: inv.ClusterID, Name: inv.Cluster, Truncated: inv.Truncated, Orphans: inv.Orphans}
	for _, n := range inv.Nodes {
		c.Nodes = append(c.Nodes, discover.ClusterNode{Name: n.Name, Hostname: n.Hostname, InternalIPs: n.InternalIPs, Ready: n.Ready})
	}
	for _, w := range inv.Workloads {
		c.Workloads = append(c.Workloads, discover.Workload{Kind: w.Kind, Namespace: w.Namespace, Name: w.Name, Status: w.Status,
			Desired: w.Desired, Ready: w.Ready, Restarts: w.Restarts, Pods: w.Pods, Nodes: w.Nodes})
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
func (m *Module) runEdges(ctx context.Context) {
	list, err := m.devices.Devices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("list devices for topology", "error", err)
		}
		return
	}
	m.forgetContainers(list)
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
	sem := make(chan struct{}, edgeConcurrency)
	var wg sync.WaitGroup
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
				capHost(&seen)
				obs := discover.FromHost(managedHost(d), seen, services)
				result, res, err := m.applyObservation(ctx, obs)
				if err != nil {
					return result, err
				}
				m.rememberContainers(d.ID, seen)
				// The container list is a snapshot: what it no longer holds is gone. A failed or
				// unknown read proves nothing, and those nodes simply go stale.
				switch state, _, _ := discover.ContainersState(seen); state {
				case discover.ContainersCollected, discover.ContainersNotEnabled:
					var keep []string
					for _, n := range obs.Nodes {
						if n.Kind == discover.KindContainer {
							keep = append(keep, n.Key)
						}
					}
					if err := m.store.syncContainers(ctx, res.ids["self"], keep); err != nil {
						return result, err
					}
				}
				return result, nil
			})
		}()
	}
	wg.Wait()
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
	switch {
	case err == nil:
	case errors.Is(err, devices.ErrNotConnected), errors.Is(err, devices.ErrDisconnected):
		return fail("device_offline", "")
	case err.Error() == "busy", errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fail("edge_busy", err.Error())
	case strings.HasPrefix(err.Error(), "unsupported method"):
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
	markFailing := func(walkedOK map[string]bool, failed map[string]string) error {
		for address, id := range known {
			if walkedOK[address] || skipped[address] {
				continue
			}
			detail, walkFailed := failed[address]
			if !walkFailed {
				if !probed || probe.Truncated {
					continue
				}
				detail = "no answer to the probe"
			}
			if err := m.store.markSNMP(ctx, []int64{id}, p.ID, detail); err != nil {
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
			results[i].err = m.callEdge(ctx, p.EdgeDeviceID, edgeproto.MethodSNMPWalk,
				edgeproto.SNMPWalkParams{Address: address, Credential: credential}, m.walkTimeout, &results[i].device)
			capDevice(&results[i].device)
			results[i].device.Address = address
		}()
	}
	wg.Wait()

	var good []edgeproto.SNMPDevice
	failed := map[string]string{}
	for _, r := range results {
		if r.err != nil {
			var f *failure
			if errors.As(r.err, &f) && (f.Code == "edge_busy" || f.Code == "device_offline") {
				skipped[r.device.Address] = true
				notes = append(notes, discover.Note{Code: "walk_skipped", Params: map[string]any{"address": r.device.Address, "reason": f.Code}})
				continue
			}
			failed[r.device.Address] = r.err.Error()
			notes = append(notes, discover.Note{Code: "walk_failed", Params: map[string]any{"address": r.device.Address, "detail": r.err.Error()}})
			continue
		}
		good = append(good, r.device)
	}
	if len(good) == 0 {
		if err := markFailing(nil, failed); err != nil {
			return outcome{}, err
		}
		if len(failed) > 0 {
			return outcome{notes: notes}, fail("failed", "every walk failed")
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
	if err := m.store.markSNMP(ctx, okIDs, p.ID, ""); err != nil {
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

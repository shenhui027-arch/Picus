package devices

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
)

// # One machine, several Edges
//
// A device is one machine. Each Edge connected to it is an agent (table edge_agents): usually one,
// two when the machine runs both the host Edge and the Kubernetes DaemonSet Edge. The work on the
// machine is split into capabilities, and each capability is routed to exactly one agent, the way a
// node agent and a cluster agent split a node between them:
//
//   - host layer (CapabilityHost, CapabilityTerminal, CapabilityAction, CapabilitySkill): the host
//     Edge when the device has one, otherwise the DaemonSet Edge does it all;
//   - cluster layer (CapabilityContainers, CapabilityKube): the DaemonSet Edge when the device has
//     one, otherwise the host Edge.
//
// The assignment depends on which agents the device has, not on which are online: a terminal never
// silently opens inside the DaemonSet's container because the host Edge is down. Only read-only
// collection falls back to another live agent while its owner is offline (readOnlyFallback).
// Every other package keeps addressing the device; Module.Call, OpenTerminal and OpenFile pick the
// agent.

// Capability is one share of the work on a machine, routed to one of its agents.
type Capability string

const (
	// CapabilityHost is host collection: topology (listeners, connections, ARP, LLDP, RTT),
	// inspections, restart records, host security, disk usage, TCP_INFO, SNMP from this machine.
	CapabilityHost Capability = "host"
	// CapabilityTerminal is terminal sessions and file transfers.
	CapabilityTerminal Capability = "terminal"
	// CapabilityAction is approved host actions and managed file writes.
	CapabilityAction Capability = "action"
	// CapabilitySkill is skill tools that name no container (and no connection only another agent has).
	CapabilitySkill Capability = "skill"
	// CapabilityContainers is the container runtime: the containers section of topology and skill
	// tools run inside a container.
	CapabilityContainers Capability = "containers"
	// CapabilityKube is the read-only Kubernetes API forwarding (kube.get).
	CapabilityKube Capability = "kube"
)

// hostLayer and clusterLayer are the capabilities in console order.
var (
	hostLayer    = []Capability{CapabilityHost, CapabilityTerminal, CapabilityAction, CapabilitySkill}
	clusterLayer = []Capability{CapabilityContainers, CapabilityKube}
)

// methodCapability maps every request method and stream-opening frame type (edgeproto.FeatureOf)
// to the capability that carries it. A method missing here is host-layer.
var methodCapability = map[string]Capability{
	edgeproto.MethodTopologyObserve: CapabilityHost, // containers section: see Module.observe
	edgeproto.MethodSNMPProbe:       CapabilityHost,
	edgeproto.MethodSNMPWalkProfile: CapabilityHost,
	edgeproto.MethodInspectRun:      CapabilityHost,
	edgeproto.MethodRestartsList:    CapabilityHost,
	edgeproto.MethodSecurityScan:    CapabilityHost,
	edgeproto.MethodTCPInfo:         CapabilityHost,
	edgeproto.MethodTCPInfoLocal:    CapabilityHost,
	edgeproto.MethodDiskUsage:       CapabilityHost,
	edgeproto.MethodActionRun:       CapabilityAction,
	edgeproto.MethodActionOp:        CapabilityAction,
	edgeproto.MethodManagedWrite:    CapabilityAction,
	edgeproto.TypeTermOpen:          CapabilityTerminal,
	edgeproto.TypeFileOpen:          CapabilityTerminal,
	edgeproto.MethodSkillToolRun:    CapabilitySkill, // refined by routeHint
	edgeproto.MethodKubeGet:         CapabilityKube,
	edgeproto.MethodPing:            CapabilityHost,
}

// readOnlyFallback are the methods that may go to another live agent of the device while the
// capability's owner is offline: they only read what both Edges see the same way (hostPID and
// hostNetwork give the DaemonSet the node's processes and sockets). restarts.list is not here:
// its cursor (Epoch, Seq) belongs to one Edge process, and alternating would replay records.
var readOnlyFallback = map[string]bool{
	edgeproto.MethodTopologyObserve: true,
	edgeproto.MethodInspectRun:      true,
	edgeproto.MethodDiskUsage:       true,
	edgeproto.MethodTCPInfo:         true,
	edgeproto.MethodTCPInfoLocal:    true,
	edgeproto.MethodSNMPProbe:       true,
	edgeproto.MethodSNMPWalkProfile: true,
	edgeproto.MethodPing:            true,
}

// Agent is one Edge of a device as the console shows it.
type Agent struct {
	ID                 int64        `json:"id"`
	Runtime            string       `json:"runtime"` // "host", "k8s" or "unknown"
	PendingReplacement bool         `json:"pending_replacement,omitempty"`
	MachineID          string       `json:"machine_id,omitempty"`
	Status             string       `json:"status"` // "online" or "offline"
	Hostname           string       `json:"hostname"`
	EdgeVersion        string       `json:"edge_version"`
	EdgeLink           *Link        `json:"edge_link,omitempty"`
	Capabilities       []Capability `json:"capabilities"` // what the platform routes to this Edge, hostLayer then clusterLayer order
	EnrolledAt         time.Time    `json:"enrolled_at"`
	LastSeenAt         *time.Time   `json:"last_seen_at"`
}

// agentRow is an agent as stored.
type agentRow struct {
	ID                 int64
	DeviceID           int64
	Runtime            string
	MachineID          string
	BootID             string
	Hostname           string
	Facts              edgeproto.HostFacts
	EdgeVersion        string
	Capabilities       []Capability
	MergeBlocked       bool
	PendingReplacement bool
	EnrolledAt         time.Time
	LastSeenAt         *time.Time
	// Online is decided by the database clock, like row.Online.
	Online bool
}

// agentRuntime is the runtime column for what an Edge reported.
func agentRuntime(facts edgeproto.HostFacts) string { return reportedRuntime(facts) }

// newerAgent breaks ties independently of the input order.
func newerAgent(a, b agentRow) bool {
	if a.LastSeenAt == nil || b.LastSeenAt == nil {
		if a.LastSeenAt != b.LastSeenAt {
			return a.LastSeenAt != nil
		}
	} else if !a.LastSeenAt.Equal(*b.LastSeenAt) {
		return a.LastSeenAt.After(*b.LastSeenAt)
	}
	return a.ID > b.ID
}

// assignCapabilities decides which agent of one device owns each capability. agents are the
// device's agents in any order; the result names an agent for every capability when agents is not
// empty, and is empty otherwise.
func assignCapabilities(agents []agentRow) map[Capability]int64 {
	out := map[Capability]int64{}
	latest := func(runtime string, supports func(agentRow) bool) agentRow {
		var best agentRow
		for _, a := range agents {
			if a.PendingReplacement || runtime != "" && a.Runtime != runtime || supports != nil && !supports(a) {
				continue
			}
			if best.ID == 0 || newerAgent(a, best) {
				best = a
			}
		}
		return best
	}
	host := latest(edgeproto.EdgeRuntimeHost, nil)
	k8s := latest(edgeproto.EdgeRuntimeK8s, nil)
	if host.ID == 0 {
		host = k8s
	}
	if host.ID == 0 {
		host = latest("", nil)
	}
	if host.ID == 0 {
		return out
	}
	for _, capability := range hostLayer {
		out[capability] = host.ID
	}
	for _, c := range clusterLayer {
		supports := func(a agentRow) bool {
			if c == CapabilityContainers {
				return a.collectsContainers()
			}
			return a.Facts.KubeAPI != ""
		}
		owner := latest(edgeproto.EdgeRuntimeK8s, supports)
		if owner.ID == 0 {
			owner = latest(edgeproto.EdgeRuntimeHost, supports)
		}
		if owner.ID == 0 {
			owner = k8s
		}
		if owner.ID == 0 {
			owner = host
		}
		out[c] = owner.ID
	}
	return out
}

// routeHint is what a request says beyond its method that changes which agent should take it.
type routeHint struct {
	Connection string // skilltool.run: the named connection
	Container  string // skilltool.run: run inside this container
}

// hintOf reads the routing hint out of a request's params; params is what the caller passed to Call.
func hintOf(method string, params any) routeHint {
	if method != edgeproto.MethodSkillToolRun {
		return routeHint{}
	}
	var p edgeproto.SkillToolRunParams
	switch value := params.(type) {
	case edgeproto.SkillToolRunParams:
		p = value
	case *edgeproto.SkillToolRunParams:
		if value != nil {
			p = *value
		}
	case json.RawMessage:
		if json.Unmarshal(value, &p) != nil {
			return routeHint{}
		}
	}
	return routeHint{Connection: p.Connection, Container: p.Container}
}

// capabilityOf is the capability a request needs.
func capabilityOf(method string, hint routeHint) Capability {
	if hint.Container != "" {
		return CapabilityContainers
	}
	if c, ok := methodCapability[method]; ok {
		return c
	}
	return CapabilityHost
}

// pickAgent chooses the agent of one device that takes a request. live reports which agents have
// an open tunnel. It returns ErrNotFound when the device has no agent.
func pickAgent(agents []agentRow, live map[int64]bool, method string, hint routeHint) (int64, error) {
	assign := assignCapabilities(agents)
	owner := assign[capabilityOf(method, hint)]
	if owner == 0 {
		return 0, ErrNotFound
	}
	if method == edgeproto.MethodSkillToolRun && hint.Container == "" && hint.Connection != "" {
		var best agentRow
		for _, a := range agents {
			if a.PendingReplacement || a.Facts.SkillTools == nil || !slices.ContainsFunc(a.Facts.SkillTools.Connections, func(c edgeproto.SkillConnection) bool {
				return c.Name == hint.Connection
			}) {
				continue
			}
			if a.ID == owner {
				return owner, nil
			}
			if best.ID == 0 || newerAgent(a, best) {
				best = a
			}
		}
		if best.ID != 0 {
			return best.ID, nil
		}
	}
	if !live[owner] && readOnlyFallback[method] {
		var runtime string
		for _, a := range agents {
			if a.ID == owner {
				runtime = a.Runtime
				break
			}
		}
		var best agentRow
		for _, a := range agents {
			if a.PendingReplacement || !live[a.ID] {
				continue
			}
			same, bestSame := a.Runtime == runtime, best.Runtime == runtime
			if best.ID == 0 || same && !bestSame || same == bestSame && newerAgent(a, best) {
				best = a
			}
		}
		if best.ID != 0 {
			return best.ID, nil
		}
	}
	return owner, nil
}

// mergeFacts builds the machine's facts, the device's facts column every other package reads, from
// its agents' reports and the capability assignment.
func mergeFacts(agents []agentRow, assign map[Capability]int64) edgeproto.HostFacts {
	byID := make(map[int64]edgeproto.HostFacts, len(agents))
	for _, a := range agents {
		byID[a.ID] = a.Facts
	}
	facts := byID[assign[CapabilityHost]]
	action := byID[assign[CapabilityAction]]
	facts.Scope, facts.Managed = action.Scope, action.Managed
	facts.Terminal = byID[assign[CapabilityTerminal]].Terminal
	containers := byID[assign[CapabilityContainers]]
	facts.Containers = containers.Containers
	facts.KubeAPI = byID[assign[CapabilityKube]].KubeAPI

	owner := assign[CapabilitySkill]
	skill := byID[owner]
	facts.Truncated = maps.Clone(facts.Truncated)
	addCut := func(section string, n int) {
		if n == 0 {
			return
		}
		if facts.Truncated == nil {
			facts.Truncated = make(map[string]int)
		}
		facts.Truncated[section] += n
	}
	for section, cuts := range map[string]map[string]int{
		"managed":                     action.Truncated,
		"containers":                  containers.Truncated,
		"skill_connections":           skill.Truncated,
		"skill_local_components":      skill.Truncated,
		"skill_builtin_script_hashes": skill.Truncated,
		"skill_connections_error":     skill.Truncated,
	} {
		delete(facts.Truncated, section)
		addCut(section, cuts[section])
	}
	var merged *edgeproto.SkillToolScope
	if scope := skill.SkillTools; scope != nil {
		copy := *scope
		copy.Connections = slices.Clone(scope.Connections)
		copy.LocalComponents = slices.Clone(scope.LocalComponents)
		merged = &copy
	}
	appendUnique := func(dst, src []edgeproto.SkillConnection) []edgeproto.SkillConnection {
		for _, conn := range src {
			if !slices.ContainsFunc(dst, func(c edgeproto.SkillConnection) bool { return c.Name == conn.Name }) {
				dst = append(dst, conn)
			}
		}
		return dst
	}
	for _, a := range agents {
		scope := a.Facts.SkillTools
		if a.PendingReplacement || a.ID == owner || scope == nil {
			continue
		}
		addCut("skill_connections", a.Facts.Truncated["skill_connections"])
		addCut("skill_local_components", a.Facts.Truncated["skill_local_components"])
		if merged == nil {
			if len(scope.Connections)+len(scope.LocalComponents) == 0 {
				continue
			}
			merged = &edgeproto.SkillToolScope{}
		}
		merged.Connections = appendUnique(merged.Connections, scope.Connections)
		merged.LocalComponents = appendUnique(merged.LocalComponents, scope.LocalComponents)
	}
	facts.SkillTools = merged
	return facts
}

// presentAgents builds the console view of a device's agents, host layer owner first.
func (m *Module) presentAgents(agents []agentRow) []Agent {
	assign := assignCapabilities(agents)
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	live := m.hub.liveAgents(ids)
	out := make([]Agent, 0, len(agents))
	for _, a := range agents {
		status := "offline"
		if a.Online && live[a.ID] {
			status = "online"
		}
		item := Agent{ID: a.ID, Runtime: a.Runtime, Status: status, Hostname: a.Hostname, EdgeVersion: a.EdgeVersion,
			Capabilities: capabilitiesFor(assign, a.ID), EnrolledAt: a.EnrolledAt, LastSeenAt: a.LastSeenAt,
			PendingReplacement: a.PendingReplacement, MachineID: machineIDPrefix(a.MachineID)}
		if link, ok := m.hub.link(a.ID); ok {
			item.EdgeLink = &link
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b Agent) int {
		owner := assign[CapabilityHost]
		switch {
		case a.ID == b.ID:
			return 0
		case a.ID == owner:
			return -1
		case b.ID == owner:
			return 1
		case a.Runtime != b.Runtime:
			return cmp.Compare(a.Runtime, b.Runtime)
		default:
			return cmp.Compare(a.ID, b.ID)
		}
	})
	return out
}

func capabilitiesFor(assign map[Capability]int64, agentID int64) []Capability {
	out := []Capability{}
	for _, layer := range [][]Capability{hostLayer, clusterLayer} {
		for _, c := range layer {
			if assign[c] == agentID {
				out = append(out, c)
			}
		}
	}
	return out
}

// route picks the agent of a device for a request.
func (m *Module) route(ctx context.Context, deviceID int64, method string, params any) (int64, error) {
	byDevice, err := m.store.agentsOf(ctx, deviceID)
	if err != nil {
		return 0, err
	}
	agents := byDevice[deviceID]
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	return pickAgent(agents, m.hub.liveAgents(ids), method, hintOf(method, params))
}

// agentFor is route for the call paths: a device without agents is not connected.
func (m *Module) agentFor(ctx context.Context, deviceID int64, method string, params any) (int64, error) {
	agentID, err := m.route(ctx, deviceID, method, params)
	if errors.Is(err, ErrNotFound) {
		return 0, ErrNotConnected
	}
	return agentID, err
}

func (a agentRow) collectsContainers() bool {
	return a.Facts.Containers != nil && a.Facts.Containers.Enabled
}

// containerPeer keeps both runtimes in the coverage decision even when the
// fallback observer is the container owner. A disconnected, enabled peer must
// produce an incomplete result, not a successful single-runtime snapshot.
func containerPeer(agents []agentRow, live map[int64]bool, observer int64) int64 {
	assigned := assignCapabilities(agents)
	peer := assigned[CapabilityContainers]
	if peer == observer {
		peer = assigned[CapabilityHost]
	}
	for _, a := range agents {
		if a.ID == peer && peer != observer && (live[peer] || a.collectsContainers()) {
			return peer
		}
	}
	return 0
}

// observe answers topology.observe for a device. When the device's containers are routed to
// another agent than its host collection, both are asked and their containers sections are joined
// (mergeContainers): the two Edges may watch different runtimes of the machine.
func (m *Module) observe(ctx context.Context, deviceID int64) (json.RawMessage, error) {
	byDevice, err := m.store.agentsOf(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	agents := byDevice[deviceID]
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	live := m.hub.liveAgents(ids)
	const method = edgeproto.MethodTopologyObserve
	host, err := pickAgent(agents, live, method, routeHint{})
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotConnected
	}
	if err != nil {
		return nil, err
	}
	containers := containerPeer(agents, live, host)
	if containers == 0 {
		return m.hub.call(ctx, host, method, nil)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		observation edgeproto.HostObservation
		err         error
	}
	cluster := make(chan result, 1)
	go func() {
		var answer result
		raw, err := m.hub.call(ctx, containers, method, nil)
		if err == nil {
			err = json.Unmarshal(raw, &answer.observation)
		}
		answer.err = err
		cluster <- answer
	}()
	raw, err := m.hub.call(ctx, host, method, nil)
	if err != nil {
		return nil, err
	}
	var obs edgeproto.HostObservation
	if err := json.Unmarshal(raw, &obs); err != nil {
		return nil, err
	}
	const section = "containers"
	answer := <-cluster
	mergeContainers(&obs, answer.observation, answer.err)
	raw, err = json.Marshal(obs)
	if err != nil || len(raw) <= edgeproto.MaxObservationBytes {
		return raw, err
	}
	if obs.Truncated == nil {
		obs.Truncated = make(map[string]int)
	}
	list, alreadyDropped := obs.Containers, obs.Truncated[section]
	var best json.RawMessage
	for lo, hi := 0, len(list)-1; lo <= hi; {
		keep := lo + (hi-lo)/2
		obs.Containers = list[:keep]
		obs.Truncated[section] = alreadyDropped + len(list) - keep
		raw, err = json.Marshal(obs)
		if err != nil {
			return nil, err
		}
		if len(raw) <= edgeproto.MaxObservationBytes {
			best = raw
			lo = keep + 1
		} else {
			hi = keep - 1
		}
	}
	if best == nil {
		return nil, fmt.Errorf("merged topology observation exceeds %d bytes", edgeproto.MaxObservationBytes)
	}
	return best, nil
}

// mergeContainers folds the cluster agent's containers section into the host agent's observation
// obs. The two Edges may watch different runtimes of one machine (Docker for the host Edge, the
// cluster's containerd for the DaemonSet), so the lists are joined: the cluster agent's containers
// first, then the host agent's ones it did not report (by id). The host agent's own containers only
// count when it collected them (no Missing reason). clusterErr is the cluster agent's call error.
func mergeContainers(obs *edgeproto.HostObservation, cluster edgeproto.HostObservation, clusterErr error) {
	const section = "containers"
	// Only an explicit list (including []) proves that a runtime was read.
	// Opting out removes that runtime from coverage; a failed read does not.
	missing := func(read *edgeproto.HostObservation) string {
		if why := read.Missing[section]; why != "" {
			return why
		}
		if read.Containers == nil {
			return edgeproto.MissingReadFailed
		}
		return ""
	}
	hostWhy, clusterWhy := missing(obs), missing(&cluster)
	if clusterErr != nil {
		clusterWhy = edgeproto.MissingReadFailed + ": " + clusterErr.Error()
	}
	if hostWhy != "" && clusterWhy != "" {
		if clusterWhy == edgeproto.MissingNotEnabled {
			clusterWhy = hostWhy
		}
		obs.Containers = nil
		if obs.Missing == nil {
			obs.Missing = make(map[string]string)
		}
		obs.Missing[section] = clusterWhy
		delete(obs.Truncated, section)
		delete(obs.Incomplete, section)
		return
	}

	merged := make([]edgeproto.Container, 0, len(obs.Containers)+len(cluster.Containers))
	seen := map[string]bool{}
	dropped, incomplete := 0, ""
	add := func(read *edgeproto.HostObservation, why string) {
		if why != "" {
			if why != edgeproto.MissingNotEnabled {
				incomplete = cmp.Or(incomplete, why)
			}
			return
		}
		dropped += read.Truncated[section]
		incomplete = cmp.Or(incomplete, read.Incomplete[section])
		for _, c := range read.Containers {
			if c.ID == "" || !seen[c.ID] {
				merged = append(merged, c)
				seen[c.ID] = true
			}
		}
	}
	add(&cluster, clusterWhy)
	add(obs, hostWhy)
	obs.Containers = merged
	delete(obs.Missing, section)
	delete(obs.Truncated, section)
	if dropped > 0 {
		if obs.Truncated == nil {
			obs.Truncated = make(map[string]int)
		}
		obs.Truncated[section] = dropped
	}
	delete(obs.Incomplete, section)
	if incomplete != "" {
		if obs.Incomplete == nil {
			obs.Incomplete = make(map[string]string)
		}
		obs.Incomplete[section] = incomplete
	}
}

// containerNotFound reports whether err is an Edge saying a container named in a request is not
// one of its runtime's.
func containerNotFound(err error) bool {
	var edgeErr *EdgeError
	return errors.As(err, &edgeErr) && edgeErr.Code == edgeproto.ReasonNotApplicable && edgeErr.Message == "container_not_found"
}

// otherContainerAgent is another live agent of the device that collects containers, for a
// container the capability's owner does not have (two Edges watching different runtimes); 0 when
// there is none.
func (m *Module) otherContainerAgent(ctx context.Context, deviceID, tried int64) int64 {
	byDevice, err := m.store.agentsOf(ctx, deviceID)
	if err != nil {
		return 0
	}
	agents := byDevice[deviceID]
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	live := m.hub.liveAgents(ids)
	var best agentRow
	for _, a := range agents {
		if a.ID == tried || a.PendingReplacement || !live[a.ID] || !a.collectsContainers() {
			continue
		}
		if best.ID == 0 || newerAgent(a, best) {
			best = a
		}
	}
	return best.ID
}

// agentsOf returns the agents of the given devices, keyed by device.
func (s *store) agentsOf(ctx context.Context, deviceIDs ...int64) (map[int64][]agentRow, error) {
	if len(deviceIDs) == 0 {
		return readAgents(ctx, s.pool.Query, "")
	}
	return readAgents(ctx, s.pool.Query, "WHERE device_id = ANY($2)", deviceIDs)
}

// _replacement_pending is server-owned metadata in the agent's JSON, outside HostFacts.
const pendingKey = "_replacement_pending"

func readAgents(ctx context.Context, query func(context.Context, string, ...any) (pgx.Rows, error), where string, args ...any) (map[int64][]agentRow, error) {
	rows, err := query(ctx, `SELECT id, device_id, runtime, machine_id, boot_id, hostname, facts,
		edge_version, capabilities, merge_blocked, enrolled_at, last_seen_at,
		COALESCE(last_seen_at > now() - make_interval(secs => $1), false), facts ? '`+pendingKey+`'
		FROM edge_agents `+where, append([]any{edgeproto.OfflineAfter.Seconds()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]agentRow{}
	for rows.Next() {
		var a agentRow
		var facts []byte
		if err := rows.Scan(&a.ID, &a.DeviceID, &a.Runtime, &a.MachineID, &a.BootID, &a.Hostname,
			&facts, &a.EdgeVersion, &a.Capabilities, &a.MergeBlocked, &a.EnrolledAt, &a.LastSeenAt,
			&a.Online, &a.PendingReplacement); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(facts, &a.Facts); err != nil {
			a.Facts = edgeproto.HostFacts{}
		}
		out[a.DeviceID] = append(out[a.DeviceID], a)
	}
	return out, rows.Err()
}

// lockAgentDevice locks the current device before changing an agent. A merge may have moved
// the agent while the lock was being acquired.
func lockAgentDevice(ctx context.Context, tx pgx.Tx, agentID int64) (int64, error) {
	for {
		var deviceID int64
		err := tx.QueryRow(ctx, `SELECT d.id FROM devices d JOIN edge_agents a ON a.device_id = d.id
			WHERE a.id = $1 FOR NO KEY UPDATE OF d`, agentID).Scan(&deviceID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		var current int64
		err = tx.QueryRow(ctx, "SELECT device_id FROM edge_agents WHERE id = $1", agentID).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, err
		}
		if current == deviceID {
			return deviceID, nil
		}
	}
}

// agentExists reports whether the agent is still enrolled.
func (s *store) agentExists(ctx context.Context, agentID int64) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM edge_agents WHERE id = $1)`, agentID).Scan(&found)
	return found, err
}

// deviceOfAgent returns the device an agent is part of now; ErrNotFound when it was removed.
func (s *store) deviceOfAgent(ctx context.Context, agentID int64) (int64, error) {
	var deviceID int64
	err := s.pool.QueryRow(ctx, "SELECT device_id FROM edge_agents WHERE id = $1", agentID).Scan(&deviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return deviceID, err
}

// saveAgentHello records an agent's hello, and the device's online event when it is the device's
// first live agent.
func (s *store) saveAgentHello(ctx context.Context, agentID int64, hello edgeproto.Hello) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		deviceID, err := lockAgentDevice(ctx, tx, agentID)
		if err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `UPDATE edge_agents SET edge_version = $2, last_seen_at = now()
			WHERE id = $1 RETURNING facts ? $3`, agentID, hello.EdgeVersion, pendingKey).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return nil
		}
		if err := s.refreshDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		return recordOnline(ctx, tx, deviceID)
	})
}

func recordOnline(ctx context.Context, tx pgx.Tx, deviceID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO device_events (device_id, at, kind)
		SELECT $1, now(), 'online'
		WHERE (SELECT kind FROM device_events WHERE device_id = $1 AND kind IN ('online', 'offline')
			ORDER BY at DESC, id DESC LIMIT 1) IS DISTINCT FROM 'online'`, deviceID)
	return err
}

// A missing ID is not evidence that the machine changed. Keep the last known value
// privately for sample comparisons only, never for routing or merging devices.
const sampleIdentitySQL = `COALESCE(NULLIF(machine_id, ''), facts->>'_sample_machine_id') AS sample_machine,
	COALESCE(NULLIF(boot_id, ''), facts->>'_sample_boot_id') AS sample_boot`

// saveAgentFacts stores an agent's facts and refreshes the device's merged facts. identityChanged
// is true when the agent reported a machine ID or boot ID different from the stored ones, and the
// caller then runs reconcileAgent.
func (s *store) saveAgentFacts(ctx context.Context, agentID int64, facts edgeproto.HostFacts) (identityChanged bool, err error) {
	cleanMachineIdentity(&facts)
	var oldMachineID, oldBootID string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		deviceID, err := lockAgentDevice(ctx, tx, agentID)
		if err != nil {
			return err
		}
		var pending bool
		var sampleMachine, sampleBoot *string
		if err := tx.QueryRow(ctx, `SELECT machine_id, boot_id, facts ? $2, `+sampleIdentitySQL+` FROM edge_agents
			WHERE id = $1 FOR UPDATE`, agentID, pendingKey).Scan(&oldMachineID, &oldBootID, &pending, &sampleMachine, &sampleBoot); err != nil {
			return err
		}
		if pending {
			// Keep the identity and runtime the administrator is being asked to approve.
			_, err := tx.Exec(ctx, "UPDATE edge_agents SET last_seen_at = now() WHERE id = $1", agentID)
			return err
		}
		var previous []byte
		if err := tx.QueryRow(ctx, "SELECT facts FROM devices WHERE id = $1", deviceID).Scan(&previous); err != nil {
			return err
		}
		reset := sampleMachine != nil && facts.MachineID != "" && *sampleMachine != facts.MachineID ||
			sampleBoot != nil && facts.BootID != "" && *sampleBoot != facts.BootID
		stored := struct {
			edgeproto.HostFacts
			SampleMachine *string `json:"_sample_machine_id,omitempty"`
			SampleBoot    *string `json:"_sample_boot_id,omitempty"`
		}{HostFacts: facts}
		if !reset && facts.MachineID == "" {
			stored.SampleMachine = sampleMachine
		}
		if !reset && facts.BootID == "" {
			stored.SampleBoot = sampleBoot
		}
		raw, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE edge_agents SET facts = $2, runtime = $3, machine_id = $4,
			boot_id = $5, hostname = $6, last_seen_at = greatest(last_seen_at, now()),
			metrics = CASE WHEN $7 THEN NULL ELSE metrics END WHERE id = $1`,
			agentID, raw, agentRuntime(facts), facts.MachineID, facts.BootID, facts.Hostname, reset); err != nil {
			return err
		}
		identityChanged = facts.MachineID != "" && facts.MachineID != oldMachineID || facts.BootID != oldBootID
		if err := s.refreshDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		var current []byte
		if err := tx.QueryRow(ctx, "SELECT facts FROM devices WHERE id = $1", deviceID).Scan(&current); err != nil {
			return err
		}
		var oldFacts, newFacts edgeproto.HostFacts
		if json.Unmarshal(previous, &oldFacts) != nil || json.Unmarshal(current, &newFacts) != nil {
			return nil
		}
		if changed := changedGrants(oldFacts, newFacts); len(changed) > 0 {
			_, err = tx.Exec(ctx, `WITH merged AS (
				UPDATE device_events SET at = now(), agent_id = $4, changed = ARRAY(
					SELECT g FROM unnest(changed || $2::text[]) AS g GROUP BY g
					ORDER BY array_position(ARRAY['actions', 'terminal', 'containers'], g))
				WHERE id = (SELECT id FROM device_events WHERE device_id = $1 AND kind = 'scope'
					AND at > now() - make_interval(secs => $3) ORDER BY at DESC, id DESC LIMIT 1)
				RETURNING id)
				INSERT INTO device_events (device_id, kind, changed, agent_id)
				SELECT $1, 'scope', $2, $4 WHERE NOT EXISTS (SELECT 1 FROM merged)`,
				deviceID, changed, scopeEventGap.Seconds(), agentID)
		}
		return err
	})
	if err == nil && identityChanged && oldMachineID != "" && oldMachineID != facts.MachineID {
		// The old clone's warning can clear even though it will not report a new identity.
		_, err = s.pool.Exec(ctx, `UPDATE devices d SET machine_conflict = false
			WHERE d.machine_conflict AND d.machine_id = $1 AND NOT EXISTS (
				SELECT 1 FROM edge_agents a WHERE a.device_id <> d.id AND a.machine_id = $1
					AND NOT (a.facts ? $2) AND NOT a.merge_blocked)`, oldMachineID, pendingKey)
	}
	return identityChanged, err
}

// Select a whole snapshot, never mixing readings across times or Edges. A host Edge wins
// a tie. A hello, facts refresh or ownership change must use the same ordering as a heartbeat.
// A second Edge may still be reporting the previous boot. Leave its own snapshot
// intact but do not attribute it to a host with a conflicting known identity.
const latestMetricsSQL = `(WITH candidates AS (
	SELECT id, metrics, 'host' = ANY(capabilities) AS owns_host, ` + sampleIdentitySQL + `
	FROM edge_agents WHERE device_id = $1 AND NOT (facts ? '` + pendingKey + `')
) SELECT metrics FROM candidates a WHERE ` + validSampleSQL + ` AND NOT EXISTS (
	SELECT 1 FROM candidates h WHERE h.owns_host AND (a.sample_machine <> h.sample_machine OR a.sample_boot <> h.sample_boot)
) ORDER BY ` + sampleTimeSQL + ` DESC, owns_host DESC, id DESC LIMIT 1)`

// Every frame proves liveness. Only a newer sample advances the sending Edge's snapshot.
func (s *store) saveAgentMetrics(ctx context.Context, agentID int64, metrics edgeproto.Metrics) error {
	if !metrics.At.After(time.Time{}) || (metrics.CPUPercent == nil && metrics.MemoryPercent == nil && metrics.DiskPercent == nil) {
		return s.touchAgent(ctx, agentID)
	}
	raw, err := json.Marshal(metrics)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		deviceID, err := lockAgentDevice(ctx, tx, agentID)
		if err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `UPDATE edge_agents SET last_seen_at = greatest(last_seen_at, now()),
			metrics = CASE WHEN $4::timestamptz <= statement_timestamp()
				AND (`+validSampleSQL+` IS NOT TRUE OR $4 > `+sampleTimeSQL+`)
				THEN $2::jsonb ELSE metrics END WHERE id = $1
			RETURNING facts ? $3`, agentID, raw, pendingKey, metrics.At).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE devices SET last_seen_at = greatest(last_seen_at, now()),
			metrics = `+latestMetricsSQL+` WHERE id = $1`, deviceID)
		return err
	})
}

// touchAgent marks an agent and its device as heard from now.
func (s *store) touchAgent(ctx context.Context, agentID int64) error {
	for {
		tag, err := s.pool.Exec(ctx, `WITH device AS MATERIALIZED (
			SELECT d.id FROM devices d JOIN edge_agents a ON a.device_id = d.id
			WHERE a.id = $1 FOR NO KEY UPDATE OF d
		), touched AS (
			UPDATE edge_agents a SET last_seen_at = greatest(a.last_seen_at, now()) FROM device d
			WHERE a.id = $1 AND a.device_id = d.id RETURNING a.device_id, a.facts ? $2 AS pending
		)
		UPDATE devices d SET last_seen_at = CASE WHEN a.pending THEN d.last_seen_at
			ELSE greatest(d.last_seen_at, now()) END FROM touched a WHERE d.id = a.device_id`, agentID, pendingKey)
		if err != nil || tag.RowsAffected() != 0 {
			return err
		}
		found, err := s.agentExists(ctx, agentID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		// The device moved in another transaction; retry against the new device.
	}
}

// refreshDevice recomputes a device's machine-level columns from its agents: name, facts (mergeFacts),
// metrics, edge_version, last_seen_at, machine_id, and every agent's capabilities column.
func (s *store) refreshDevice(ctx context.Context, tx pgx.Tx, deviceID int64) error {
	byDevice, err := readAgents(ctx, tx.Query, "WHERE device_id = $2 ORDER BY id FOR UPDATE", deviceID)
	if err != nil {
		return err
	}
	agents := byDevice[deviceID]
	if len(agents) == 0 {
		return nil
	}
	assign := assignCapabilities(agents)
	facts := mergeFacts(agents, assign)
	var owner agentRow
	var machineID string
	var lastSeenAt *time.Time
	for _, a := range agents {
		if a.PendingReplacement {
			continue
		}
		if a.ID == assign[CapabilityHost] {
			owner = a
		}
		if !a.MergeBlocked && a.MachineID != "" && (machineID == "" || a.ID == assign[CapabilityHost]) {
			machineID = a.MachineID
		}
		if a.LastSeenAt != nil && (lastSeenAt == nil || a.LastSeenAt.After(*lastSeenAt)) {
			lastSeenAt = a.LastSeenAt
		}
	}
	rawFacts, err := json.Marshal(facts)
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, a := range agents {
		batch.Queue("UPDATE edge_agents SET capabilities = $2 WHERE id = $1", a.ID, capabilitiesFor(assign, a.ID))
	}
	// The sample projection uses the new host owner, including on a split or handover.
	batch.Queue(`UPDATE devices SET name = COALESCE(NULLIF($2, ''), name), facts = $3,
		machine_id = $4, edge_version = $5, metrics = `+latestMetricsSQL+`, last_seen_at = $6 WHERE id = $1`,
		deviceID, facts.Hostname, rawFacts, machineID, owner.EdgeVersion, lastSeenAt)
	return tx.SendBatch(ctx, batch).Close()
}

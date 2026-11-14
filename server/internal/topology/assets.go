package topology

import (
	"context"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// What the resource pages read of the graph (package assets). It is the graph the console draws,
// folded the same way and judged the same way, read at most once per assetsTTL and then asked
// about one asset: what runs on a host, the middleware instances, the services, which nodes an
// incident names.

// Liveness of a middleware instance.
const (
	LivenessUp      = "up"
	LivenessDown    = "down"
	LivenessUnknown = "unknown"

	// Reasons of an unknown liveness that the port check does not have.
	LivenessNoHost = "no_host" // known only from traces: no source says which machine it listens on
	LivenessNotTCP = "not_tcp" // the port check only reads TCP listeners
)

// AssetNode is a node as the resource pages show it.
type AssetNode struct {
	ID      int64   `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Subtype string  `json:"subtype"`
	Status  string  `json:"status"`
	Reason  *reason `json:"reason"`
	Stale   bool    `json:"stale"`
	// DeviceID is the id in package devices of a host running an Edge, else 0.
	DeviceID int64 `json:"device_id,omitempty"`
}

// AssetRelation is one edge of an asset and the node at its other end.
type AssetRelation struct {
	Node      AssetNode `json:"node"`
	Relation  string    `json:"relation"`
	Direction string    `json:"direction"` // "in": the node points at the asset; "out": the asset points at it
	Stale     bool      `json:"stale"`
	// Via is how the edge's first source knows it ("listen", "trace", ...), "" when it does not say.
	Via        string     `json:"via"`
	LastSeenAt *time.Time `json:"last_seen_at"` // nil for a manual edge
}

// MiddlewareInstance is a database or middleware node with where it runs and who depends on it.
type MiddlewareInstance struct {
	AssetNode
	// Address, Protocol, Port and Process describe the listening socket an Edge found it by; they
	// are "" and 0 for an instance known only from traces.
	Address  string `json:"address"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Process  string `json:"process"`
	// PeerAddress and PeerPort are the server.address and server.port the calls carried, for an
	// instance known only from traces ("" and 0 when they did not). Locality is set when that
	// address does not mean the same everywhere (discover.LocalityNetwork; LocalityCallerHost with
	// CallerHost; LocalityIndistinct with CallerService).
	PeerAddress   string `json:"peer_address"`
	PeerPort      int    `json:"peer_port"`
	Locality      string `json:"locality"`
	CallerHost    string `json:"caller_host"`
	CallerService string `json:"caller_service"`
	// Host is the machine it runs on (its runs_on edge), nil when no source says.
	Host *AssetNode `json:"host"`
	// Dependents are the nodes with a depends_on edge to it, by name.
	Dependents []AssetNode `json:"dependents"`
	// Liveness is LivenessUp, LivenessDown or LivenessUnknown, from telemetry.PortChecker on the
	// host and port: "ok" is up; "fail" is down, except that a listener bound to loopback only is
	// up with the reason kept; "unknown" keeps its reason. Without a host it is unknown with
	// LivenessNoHost, on a protocol other than tcp with LivenessNotTCP.
	Liveness       string     `json:"liveness"`
	LivenessReason string     `json:"liveness_reason"`
	Sources        []string   `json:"sources"`
	LastSeenAt     *time.Time `json:"last_seen_at"`
	// Joined are the instances known only from traces that this one stands for (see joinTraced).
	// Their dependents are this instance's, and Status and Reason (whether it is being called
	// successfully) are the worst of theirs.
	Joined []JoinedInstance `json:"joined"`
	// Origins says which source each fact comes from when this instance was found by an Edge and
	// Joined is not empty: host, liveness -> "edge"; dependents, calls -> "traces".
	Origins map[string]string `json:"origins,omitempty"`
}

// JoinedInstance is a traced instance folded into an Edge-found one, with the address that ties them.
type JoinedInstance struct {
	AssetNode
	PeerAddress string `json:"peer_address"`
	PeerPort    int    `json:"peer_port"`
}

// ServiceEntry is a service node with its identity.
type ServiceEntry struct {
	AssetNode
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
}

// ServiceFigures are the /services verdict's figures for one service.
type ServiceFigures struct {
	Source     string   `json:"source"`
	Status     string   `json:"status"`
	RPS        *float64 `json:"rps"`
	ErrorRate  *float64 `json:"error_rate"`
	P99Seconds *float64 `json:"p99_seconds"`
	Instances  *int     `json:"instances"`
}

// ServiceDetail is a service node with what the graph says around it. Status and Reason are the
// topology's verdict (the /services one, or why there is none).
type ServiceDetail struct {
	ServiceEntry
	// Figures is nil when the metrics store has no row for the service or could not be read.
	Figures *ServiceFigures `json:"figures"`
	// Application is the node it belongs to, nil when the service has no namespace.
	Application *AssetNode `json:"application"`
	// Hosts are the machines it runs on; Workloads the other things it runs in (workloads, containers).
	Hosts     []AssetRelation `json:"hosts"`
	Workloads []AssetRelation `json:"workloads"`
	// Upstream call it; Downstream are what it calls or depends on. Each by name.
	Upstream   []AssetRelation `json:"upstream"`
	Downstream []AssetRelation `json:"downstream"`
	Sources    []string        `json:"sources"`
	LastSeenAt *time.Time      `json:"last_seen_at"`
}

type serviceKey struct{ name, namespace, environment string }

// Assets is one reading of the graph for the resource pages. It is shared by every request within
// assetsTTL and must not be changed after newAssets.
type Assets struct {
	g       *graph
	aliases []aliasRow // of every node, for IncidentNodes
	// check is telemetry.PortChecker over what the Edges last reported.
	check func(host string, port int) (state, reason string)
	// services are the /services verdicts the graph was judged with; tracesOK is false when they
	// could not be read.
	services map[serviceKey]telemetry.ServiceState
	tracesOK bool
	// absorbed maps a traced middleware node to the Edge-found instance it is joined to; joined
	// is the reverse, each list ascending.
	absorbed map[int64]int64
	joined   map[int64][]int64
}

func newAssets(g *graph, aliases []aliasRow, check func(string, int) (string, string), data statusData) *Assets {
	a := &Assets{g: g, aliases: aliases, check: check, services: map[serviceKey]telemetry.ServiceState{}, tracesOK: data.tracesOK}
	for _, s := range data.services {
		a.services[serviceKey{s.Name, s.Namespace, s.Environment}] = s
	}
	a.joinTraced()
	return a
}

// assetsTTL is how long one reading answers the resource pages. A page asks for several blocks at
// once and polls every 30 seconds; within this window they share one reading of the graph.
const assetsTTL = 5 * time.Second

// assetsCache keeps the last reading for assetsTTL, the way package kube keeps its listings (see
// kube.cached): concurrent askers share one load, which runs under its own context so one asker
// going away does not fail the others, and a failed load is not kept. There is one key because
// Assets takes no parameters, and the reading does not depend on who asks: every route that reads
// it is open to viewer and none filters by role.
type assetsCache struct {
	mu    sync.Mutex
	entry *assetsEntry
	ttl   time.Duration // assetsTTL; tests change it
}

type assetsEntry struct {
	ready chan struct{} // closed when the load ended
	value *Assets
	err   error
	at    time.Time
}

func (e *assetsEntry) done() bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

func (c *assetsCache) get(ctx context.Context, load func(context.Context) (*Assets, error)) (*Assets, error) {
	ttl := c.ttl
	if ttl == 0 {
		ttl = assetsTTL
	}
	c.mu.Lock()
	e := c.entry
	if e == nil || e.done() && (e.err != nil || time.Since(e.at) >= ttl) {
		e = &assetsEntry{ready: make(chan struct{})}
		c.entry = e
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), assetsLoadTimeout)
		go func() {
			defer cancel()
			value, err := load(loadCtx)
			c.mu.Lock()
			e.value, e.err, e.at = value, err, time.Now()
			c.mu.Unlock()
			close(e.ready)
		}()
	}
	c.mu.Unlock()
	select {
	case <-e.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return e.value, e.err
}

// assetsLoadTimeout bounds one load, which no single request owns.
const assetsLoadTimeout = 30 * time.Second

// Assets returns the graph as the console shows it by default (interfaces and containers folded),
// every alias, and the Edges' listening sockets (HostSockets; a failure there is logged and only
// leaves the liveness unknown), from a reading at most assetsTTL old.
func (m *Module) Assets(ctx context.Context) (*Assets, error) {
	return m.assets.get(ctx, m.loadAssets)
}

func (m *Module) loadAssets(ctx context.Context) (*Assets, error) {
	g, _, _, data, err := m.loadGraph(ctx, true, false)
	if err != nil {
		return nil, err
	}
	aliases, err := m.store.aliases(ctx, nil)
	if err != nil {
		return nil, err
	}
	hosts, err := m.HostSockets(ctx)
	if err != nil {
		m.log.Warn("load host sockets for assets", "error", err)
	}
	return newAssets(g, aliases, telemetry.PortChecker(hosts, err), data), nil
}

// joinTraced ties a middleware node known only from traces to the instance an Edge found
// listening, only when the calls leave no doubt which one it is:
//
//	the traced node's calls carried server.address and server.port, and the address means the
//	  same everywhere (no discover.AttrLocality: not loopback, not a short or cluster-internal name);
//	the address is an IP alias, or a host name alias, of exactly one host;
//	that host's Edge found a tcp listener on that port recognized as middleware, and still sees it
//	  (a stale listener is an instance that has stopped);
//	both have the same subtype (a call without db.system is "database" and matches nothing);
//	exactly one Edge-found instance passes all of the above.
//
// Traced nodes whose addresses are aliases of the same single host (its IP and its DNS name) with
// the same port and subtype, but where no Edge sees a listener, are one instance too: they are
// folded into the lowest id. Anything short of that leaves each shown on its own.
func (a *Assets) joinTraced() {
	a.absorbed, a.joined = map[int64]int64{}, map[int64][]int64{}
	type alias struct{ kind, value string }
	hostsBy := map[alias][]int64{}
	for _, row := range a.aliases {
		if n := a.g.nodes[row.NodeID]; n != nil && n.kind() == string(discover.KindHost) {
			key := alias{row.Type, row.Value}
			if !slices.Contains(hostsBy[key], row.NodeID) {
				hostsBy[key] = append(hostsBy[key], row.NodeID)
			}
		}
	}
	type socket struct {
		host    int64
		port    int
		subtype any
	}
	listening := map[socket][]int64{}
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		if n.kind() != string(discover.KindMiddleware) || n.row.OwnerID == 0 || n.stale {
			continue
		}
		protocol, raw, _ := strings.Cut(n.row.Key, "/")
		if port, err := strconv.Atoi(raw); err == nil && protocol == "tcp" {
			key := socket{n.row.OwnerID, port, n.row.Attrs[discover.AttrSubtype]}
			listening[key] = append(listening[key], id)
		}
	}
	unheard := map[socket]int64{} // a host's socket no Edge sees -> the first traced node naming it
	join := func(id, into int64) {
		a.absorbed[id] = into
		a.joined[into] = append(a.joined[into], id)
	}
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		if n.kind() != string(discover.KindMiddleware) || n.row.OwnerID != 0 {
			continue
		}
		address, _ := n.row.Attrs[discover.AttrPeerAddress].(string)
		port := int(attrInt(n.row.Attrs, discover.AttrPeerPort))
		_, local := n.row.Attrs[discover.AttrLocality]
		if address == "" || port == 0 || local {
			continue
		}
		kind := string(discover.AliasHostname)
		if _, err := netip.ParseAddr(address); err == nil {
			kind = string(discover.AliasIP)
		}
		hosts := hostsBy[alias{kind, address}]
		if len(hosts) != 1 {
			continue
		}
		key := socket{hosts[0], port, n.row.Attrs[discover.AttrSubtype]}
		switch found := listening[key]; {
		case len(found) == 1:
			join(id, found[0])
		case len(found) == 0 && unheard[key] == 0:
			unheard[key] = id
		case len(found) == 0:
			join(id, unheard[key])
		}
	}
}

// Now is the database time the graph was read at.
func (a *Assets) Now() time.Time { return a.g.now }

// Node returns the node with this id as shown (a folded interface shows as its owner).
func (a *Assets) Node(id int64) (AssetNode, bool) {
	id = a.g.visible(id)
	n := a.g.nodes[id]
	if n == nil {
		return AssetNode{}, false
	}
	v := presentNode(n)
	return AssetNode{
		ID: v.ID, Kind: v.Kind, Name: v.Name, Subtype: v.Subtype,
		Status: v.Status, Reason: v.Reason, Stale: v.Stale,
		DeviceID: attrInt(n.row.Attrs, discover.AttrDeviceID),
	}, true
}

// HostNode returns the host node of the device with this id.
func (a *Assets) HostNode(deviceID int64) (AssetNode, bool) {
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		if n.kind() == string(discover.KindHost) && attrInt(n.row.Attrs, discover.AttrDeviceID) == deviceID {
			return a.Node(id)
		}
	}
	return AssetNode{}, false
}

// Relations returns every edge touching the node, in the graph's edge order.
func (a *Assets) Relations(id int64) []AssetRelation {
	items := []AssetRelation{}
	for _, e := range a.g.adj[id] {
		node, _ := a.Node(e.other(id))
		direction := "out"
		if e.To == id {
			direction = "in"
		}
		via := ""
		if len(e.Sources) > 0 {
			via = e.Sources[0].Via
		}
		items = append(items, AssetRelation{
			Node: node, Relation: e.Relation, Direction: direction,
			Stale: e.Stale, Via: via, LastSeenAt: e.LastSeen,
		})
	}
	return items
}

// Middleware returns every middleware instance, by name and then id; a traced node joined to an
// Edge-found instance is listed only as that instance.
func (a *Assets) Middleware() []MiddlewareInstance {
	items := []MiddlewareInstance{}
	for _, id := range a.g.order {
		if _, gone := a.absorbed[id]; gone {
			continue
		}
		if instance, ok := a.MiddlewareByID(id); ok {
			items = append(items, instance)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	return items
}

// MiddlewareByID returns one middleware instance. The id of a traced node joined to an
// Edge-found instance returns that instance (with its own id).
func (a *Assets) MiddlewareByID(id int64) (MiddlewareInstance, bool) {
	if into, ok := a.absorbed[id]; ok {
		id = into
	}
	instance, ok := a.middleware(id)
	if !ok || len(a.joined[id]) == 0 {
		return instance, ok
	}
	seen := map[int64]bool{}
	for _, dependent := range instance.Dependents {
		seen[dependent.ID] = true
	}
	// Whether it is being called is the traced nodes' to say; the worst of them stands.
	edgeFound := a.g.nodes[id].row.OwnerID != 0
	for i, tracedID := range a.joined[id] {
		traced, _ := a.middleware(tracedID)
		instance.Joined = append(instance.Joined, JoinedInstance{AssetNode: traced.AssetNode, PeerAddress: traced.PeerAddress, PeerPort: traced.PeerPort})
		if (i == 0 && edgeFound) || worse(traced.Status, instance.Status) {
			instance.Status, instance.Reason = traced.Status, traced.Reason
		}
		for _, dependent := range traced.Dependents {
			if !seen[dependent.ID] {
				seen[dependent.ID] = true
				instance.Dependents = append(instance.Dependents, dependent)
			}
		}
		for _, source := range traced.Sources {
			if !slices.Contains(instance.Sources, source) {
				instance.Sources = append(instance.Sources, source)
			}
		}
		if traced.LastSeenAt != nil && (instance.LastSeenAt == nil || traced.LastSeenAt.After(*instance.LastSeenAt)) {
			instance.LastSeenAt = traced.LastSeenAt
		}
	}
	sort.SliceStable(instance.Dependents, func(i, j int) bool {
		return instance.Dependents[i].Name < instance.Dependents[j].Name
	})
	if edgeFound {
		instance.Origins = map[string]string{
			"host": string(discover.SourceEdge), "liveness": string(discover.SourceEdge),
			"dependents": string(discover.SourceTraces), "calls": string(discover.SourceTraces),
		}
	}
	return instance, true
}

// worse says whether call status x is worse than y: bad, then warn, then ok; unknown (no recent
// calls) only beats nothing.
func worse(x, y string) bool {
	rank := map[string]int{statusBad: 3, statusWarn: 2, statusOK: 1}
	return rank[x] > rank[y]
}

// middleware is one middleware node on its own.
func (a *Assets) middleware(id int64) (MiddlewareInstance, bool) {
	n := a.g.nodes[id]
	if n == nil || n.kind() != string(discover.KindMiddleware) {
		return MiddlewareInstance{}, false
	}
	node, _ := a.Node(id)
	instance := MiddlewareInstance{
		AssetNode: node, Dependents: []AssetNode{}, Liveness: LivenessUnknown, Joined: []JoinedInstance{},
		Sources: slices.Clone(n.sources), LastSeenAt: n.lastSeen,
	}
	instance.Address, _ = n.row.Attrs[discover.AttrAddress].(string)
	instance.PeerAddress, _ = n.row.Attrs[discover.AttrPeerAddress].(string)
	instance.PeerPort = int(attrInt(n.row.Attrs, discover.AttrPeerPort))
	instance.Locality, _ = n.row.Attrs[discover.AttrLocality].(string)
	instance.CallerHost, _ = n.row.Attrs[discover.AttrCallerHost].(string)
	instance.CallerService, _ = n.row.Attrs[discover.AttrCallerService].(string)
	if n.row.OwnerID != 0 {
		if protocol, raw, ok := strings.Cut(n.row.Key, "/"); ok && protocol != "" {
			if port, err := strconv.Atoi(raw); err == nil {
				instance.Protocol, instance.Port = protocol, port
			}
		}
	}
	seen := map[int64]bool{}
	for _, e := range a.g.adj[id] {
		switch {
		case e.From == id && e.Relation == relationRunsOn && instance.Host == nil:
			host, _ := a.Node(e.To)
			if host.Kind == string(discover.KindHost) {
				instance.Host = &host
				for _, source := range e.Sources {
					if process, _ := source.row.Detail["process"].(string); process != "" {
						instance.Process = process
						break
					}
				}
			}
		case e.To == id && e.Relation == relationDependsOn && !seen[e.From]:
			dependent, _ := a.Node(e.From)
			instance.Dependents = append(instance.Dependents, dependent)
			seen[e.From] = true
		}
	}
	sort.SliceStable(instance.Dependents, func(i, j int) bool {
		return instance.Dependents[i].Name < instance.Dependents[j].Name
	})
	switch {
	case instance.Host == nil:
		instance.LivenessReason = LivenessNoHost
	case instance.Protocol != "tcp":
		instance.LivenessReason = LivenessNotTCP
	default:
		state, reason := a.check(instance.Host.Name, instance.Port)
		instance.LivenessReason = reason
		switch state {
		case "ok":
			instance.Liveness = LivenessUp
		case "fail":
			instance.Liveness = LivenessDown
			if reason == "loopback_only" {
				instance.Liveness = LivenessUp
			}
		}
	}
	return instance, true
}

// Services returns every service node, by name, namespace, environment.
func (a *Assets) Services() []ServiceEntry {
	items := []ServiceEntry{}
	for _, id := range a.g.order {
		if entry, ok := a.service(id); ok {
			items = append(items, entry)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		x, y := items[i], items[j]
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		if x.Namespace != y.Namespace {
			return x.Namespace < y.Namespace
		}
		return x.Environment < y.Environment
	})
	return items
}

func (a *Assets) service(id int64) (ServiceEntry, bool) {
	n := a.g.nodes[id]
	if n == nil || n.kind() != string(discover.KindService) {
		return ServiceEntry{}, false
	}
	node, _ := a.Node(id)
	entry := ServiceEntry{AssetNode: node}
	entry.Namespace, _ = n.row.Attrs[discover.AttrNamespace].(string)
	entry.Environment, _ = n.row.Attrs[discover.AttrEnvironment].(string)
	return entry, true
}

// ServiceByID returns one service with what runs it, what calls it and what it calls.
func (a *Assets) ServiceByID(id int64) (ServiceDetail, bool) {
	entry, ok := a.service(id)
	if !ok {
		return ServiceDetail{}, false
	}
	n := a.g.nodes[id]
	detail := ServiceDetail{
		ServiceEntry: entry, Hosts: []AssetRelation{}, Workloads: []AssetRelation{},
		Upstream: []AssetRelation{}, Downstream: []AssetRelation{},
		Sources: slices.Clone(n.sources), LastSeenAt: n.lastSeen,
	}
	if s, ok := a.services[serviceKey{entry.Name, entry.Namespace, entry.Environment}]; ok && a.tracesOK {
		detail.Figures = &ServiceFigures{Source: s.Source, Status: s.Status, RPS: s.RPS, ErrorRate: s.ErrorRate, P99Seconds: s.P99Seconds, Instances: s.Instances}
	}
	for _, relation := range a.Relations(id) {
		out := relation.Direction == "out"
		switch {
		case relation.Relation == relationRunsOn && out && relation.Node.Kind == string(discover.KindHost):
			detail.Hosts = append(detail.Hosts, relation)
		case relation.Relation == relationRunsOn && out:
			detail.Workloads = append(detail.Workloads, relation)
		case relation.Relation == relationBelongsTo && out && detail.Application == nil:
			node := relation.Node
			detail.Application = &node
		case relation.Relation == relationCalls && !out:
			detail.Upstream = append(detail.Upstream, relation)
		case (relation.Relation == relationCalls || relation.Relation == relationDependsOn) && out:
			// A joined traced node is shown as the instance it is part of, once, judged by the worst call.
			if into, ok := a.absorbed[relation.Node.ID]; ok {
				status, reason := relation.Node.Status, relation.Node.Reason
				relation.Node, _ = a.Node(into)
				relation.Node.Status, relation.Node.Reason = status, reason
			}
			if i := slices.IndexFunc(detail.Downstream, func(r AssetRelation) bool { return r.Node.ID == relation.Node.ID }); i >= 0 {
				if worse(relation.Node.Status, detail.Downstream[i].Node.Status) {
					detail.Downstream[i].Node.Status, detail.Downstream[i].Node.Reason = relation.Node.Status, relation.Node.Reason
				}
				continue
			}
			detail.Downstream = append(detail.Downstream, relation)
		}
	}
	for _, list := range [][]AssetRelation{detail.Hosts, detail.Workloads, detail.Upstream, detail.Downstream} {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Node.Name < list[j].Node.Name })
	}
	return detail, true
}

// IncidentNodes returns the ids of the nodes an incident names (graph.matchIncident), ascending.
func (a *Assets) IncidentNodes(inc incidents.Incident) []int64 {
	return a.g.matchIncident(inc.Service, inc.Labels, a.aliases)
}

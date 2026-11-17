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
	// It listens inside a container and no port of the host leads to it (not published, or no
	// container list to say so): the host's listening ports say nothing about it.
	LivenessInContainer = "in_container"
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
	// Environment is the deployment.environment of the callers of an instance known from traces.
	// PeerEndpoints are the server.address and server.port its calls carried, as Tempo reported
	// them; empty when none did.
	Environment   string         `json:"environment"`
	PeerEndpoints []PeerEndpoint `json:"peer_endpoints"`
	// Host is the machine it runs on (its runs_on edge), nil when no source says.
	Host *AssetNode `json:"host"`
	// Dependents are the nodes with a depends_on edge to it, by name.
	Dependents []AssetNode `json:"dependents"`
	// Liveness is LivenessUp, LivenessDown or LivenessUnknown, from telemetry.PortChecker on the
	// host and port: "ok" is up; "fail" is down, except that a listener bound to loopback only is
	// up with the reason kept; "unknown" keeps its reason. Without a host it is unknown with
	// LivenessNoHost, inside a container no host port leads to with LivenessInContainer, on a protocol
	// other than tcp with LivenessNotTCP.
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

// PeerEndpoint is one server.address and server.port a traced instance was called at.
type PeerEndpoint struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// JoinedInstance is a traced instance shown as an Edge-found one, with the addresses that tie them
// and the environment of its callers.
type JoinedInstance struct {
	AssetNode
	Environment   string         `json:"environment"`
	PeerEndpoints []PeerEndpoint `json:"peer_endpoints"`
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
	mu       sync.Mutex
	entry    *assetsEntry
	ttl      time.Duration // assetsTTL; tests change it
	gap      time.Duration // assetsMissGap; tests change it
	forcedAt time.Time     // when a miss last forced a load
}

type assetsEntry struct {
	ready chan struct{} // closed when the load ended
	value *Assets
	err   error
	at    time.Time
}

// assetsMissGap is how often, at most, a node missing from the reading forces a new one, whatever
// ids are asked for; a node made just after a reading waits at most this long for its page.
const assetsMissGap = time.Second

func (e *assetsEntry) done() bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

func (c *assetsCache) window() time.Duration {
	if c.ttl == 0 {
		return assetsTTL
	}
	return c.ttl
}

// getHaving is get for a page about node id. A node made after the cached reading is missing
// from it, so instead of answering "not found" until the reading expires, a miss reads the graph
// again: at most once per gap however many ids miss, and only once the reading is a gap old, so
// asking for ids that do not exist costs at most one load a second. Askers missing together share
// that load, and if it fails they and everyone after them keep the reading it was to replace.
func (c *assetsCache) getHaving(ctx context.Context, id int64, load func(context.Context) (*Assets, error)) (*Assets, error) {
	a, err := c.get(ctx, load)
	if err != nil || a.g.nodes[id] != nil {
		return a, err
	}
	gap := c.gap
	if gap == 0 {
		gap = assetsMissGap
	}
	c.mu.Lock()
	e := c.entry
	if e != nil && e.done() && e.value == a && time.Since(e.at) >= gap && time.Since(c.forcedAt) >= gap {
		c.forcedAt = time.Now()
		c.start(ctx, load, e)
	}
	c.mu.Unlock()
	// This joins the forced load, or answers the reading that is current.
	return c.get(ctx, load)
}

func (c *assetsCache) get(ctx context.Context, load func(context.Context) (*Assets, error)) (*Assets, error) {
	ttl := c.window()
	c.mu.Lock()
	e := c.entry
	if e == nil || e.done() && (e.err != nil || time.Since(e.at) >= ttl) {
		e = c.start(ctx, load, nil)
	}
	c.mu.Unlock()
	select {
	case <-e.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return e.value, e.err
}

// start begins a load as the current entry; c.mu is held. A failed load with a fallback answers
// the fallback's reading, which still expires when it would have.
func (c *assetsCache) start(ctx context.Context, load func(context.Context) (*Assets, error), fallback *assetsEntry) *assetsEntry {
	e := &assetsEntry{ready: make(chan struct{})}
	c.entry = e
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), assetsLoadTimeout)
	go func() {
		defer cancel()
		value, err := load(loadCtx)
		at := time.Now()
		if err != nil && fallback != nil {
			value, err, at = fallback.value, nil, fallback.at
		}
		c.mu.Lock()
		e.value, e.err, e.at = value, err, at
		c.mu.Unlock()
		close(e.ready)
	}()
	return e
}

// assetsLoadTimeout bounds one load, which no single request owns.
const assetsLoadTimeout = 30 * time.Second

// Assets returns the graph as the console shows it by default (interfaces and containers folded),
// every alias, and the Edges' listening sockets (HostSockets; a failure there is logged and only
// leaves the liveness unknown), from a reading at most assetsTTL old.
func (m *Module) Assets(ctx context.Context) (*Assets, error) {
	return m.assets.get(ctx, m.loadAssets)
}

// AssetsHaving is Assets for a page about the node id: a node made since the cached reading is
// read again rather than missing (see assetsCache.getHaving).
func (m *Module) AssetsHaving(ctx context.Context, id int64) (*Assets, error) {
	return m.assets.getHaving(ctx, id, m.loadAssets)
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

// joinTraced shows a middleware node known only from traces as the instance an Edge found
// listening, only when its calls leave no doubt which one it is. It only changes what the
// resource pages show; nothing is stored. A traced node is one per address and port (see
// discover.FromServiceGraph), so several may stand for one instance:
//
//	its calls carried server.address and server.port (discover.AttrPeerUnaddressed is false);
//	the address is an IP alias or a host name alias of exactly one host; an address that only means something where the caller is
//	  (peerScoped) never counts, nor does one no host has as an alias (a pod IP, a service VIP);
//	that host's Edge still sees a tcp listener on that port, recognized as the same middleware
//	  (a call without db.system is "database" and matches nothing);
//	exactly one Edge-found instance passes all of the above.
//
// Anything short of that leaves both shown on their own.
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
		host int64
		port int
	}
	listening := map[socket][]int64{}
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		if n.kind() != string(discover.KindMiddleware) || n.row.OwnerID == 0 || n.stale {
			continue
		}
		protocol, raw, _ := strings.Cut(n.row.Key, "/")
		port, err := strconv.Atoi(raw)
		if err != nil || protocol != "tcp" {
			continue
		}
		ports := []int{port}
		if list, ok := n.row.Attrs[discover.AttrListenPorts].([]any); ok {
			for _, v := range list {
				p, _ := v.(float64)
				if !slices.Contains(ports, int(p)) {
					ports = append(ports, int(p))
				}
			}
		}
		for _, port := range ports {
			key := socket{n.row.OwnerID, port}
			listening[key] = append(listening[key], id)
		}
	}
	for _, id := range a.g.order {
		n := a.g.nodes[id]
		// A traced node not seen lately keeps the addresses of its last run: it no longer says where the peer is.
		if n.kind() != string(discover.KindMiddleware) || n.row.OwnerID != 0 || n.stale || n.row.Attrs[discover.AttrPeerUnaddressed] != false {
			continue
		}
		var target socket
		var peers []netip.Addr // the IPs called; a name says nothing about which address it reached
		for _, endpoint := range peerEndpoints(n.row.Attrs) {
			kind, address, ok := peerAlias(endpoint.Address)
			if ip, err := netip.ParseAddr(address); err == nil {
				peers = append(peers, ip)
			}
			hosts := hostsBy[alias{kind, address}]
			if !ok || endpoint.Port <= 0 || len(hosts) != 1 || (target != socket{} && target != socket{hosts[0], endpoint.Port}) {
				target = socket{}
				break
			}
			target = socket{hosts[0], endpoint.Port}
		}
		if target == (socket{}) {
			continue
		}
		var found []int64
		for _, candidate := range listening[target] {
			subtype := a.g.nodes[candidate].row.Attrs[discover.AttrSubtype]
			if subtype == n.row.Attrs[discover.AttrSubtype] && a.reachable(target.host, target.port, subtype, peers) {
				found = append(found, candidate)
			}
		}
		if len(found) == 1 {
			a.absorbed[id] = found[0]
			a.joined[found[0]] = append(a.joined[found[0]], id)
		}
	}
}

// reachable says whether the host's listener of that subtype on port takes the calls: it is bound to
// every address (0.0.0.0, ::) or to the one called. One bound to loopback or another address only
// does not answer at the address called, where something else (docker-proxy, a NAT rule) may be
// forwarding to another instance. The host's listener list says how each socket is bound; without
// it, the bound address the instance itself records stands in.
func (a *Assets) reachable(hostID int64, port int, subtype any, peers []netip.Addr) bool {
	var bound []string
	if list, ok := a.g.nodes[hostID].row.Attrs["listeners"].([]any); ok {
		for _, item := range list {
			l, _ := item.(map[string]any)
			if l[discover.AttrRole] == discover.RoleMiddleware && l[discover.AttrSubtype] == subtype && l["protocol"] == "tcp" && int(attrInt(l, "port")) == port {
				address, _ := l["address"].(string)
				bound = append(bound, address)
			}
		}
	}
	if bound == nil {
		return false
	}
	for _, raw := range bound {
		ip, err := netip.ParseAddr(strings.Trim(raw, "[]"))
		if err != nil {
			continue
		}
		if ip.IsUnspecified() {
			return true
		}
		for _, peer := range peers {
			if ip.Unmap() == peer.Unmap() {
				return true
			}
		}
	}
	return false
}

// dockerBridge is Docker's default bridge network: the same addresses exist on every Docker host.
var dockerBridge = netip.MustParsePrefix("172.17.0.0/16")

// clusterSuffixes are domains that only resolve inside a cluster or a private network.
var clusterSuffixes = []string{".svc", ".cluster.local", ".internal", ".local", ".localdomain", ".localhost"}

// peerAlias is the alias a server.address can name a host by: an IP or a host name, normalized as
// aliases are. ok is false for an address that only means something where the caller is: loopback,
// unspecified, link-local, Docker's default bridge, localhost, a single-label name (a compose or
// Kubernetes service), a cluster or internal domain.
func peerAlias(raw string) (kind, address string, ok bool) {
	s := strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(raw), "[]")), ".")
	if ip, err := netip.ParseAddr(s); err == nil {
		ip = ip.Unmap()
		scoped := ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || dockerBridge.Contains(ip)
		return string(discover.AliasIP), ip.String(), !scoped
	}
	if s == "localhost" || !strings.Contains(s, ".") {
		return "", "", false
	}
	for _, suffix := range clusterSuffixes {
		if strings.HasSuffix(s, suffix) {
			return "", "", false
		}
	}
	return string(discover.AliasHostname), s, true
}

// peerEndpoints reads discover.AttrPeerEndpoints as stored.
func peerEndpoints(attrs map[string]any) []PeerEndpoint {
	items := []PeerEndpoint{}
	list, _ := attrs[discover.AttrPeerEndpoints].([]any)
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			address, _ := m["address"].(string)
			items = append(items, PeerEndpoint{Address: address, Port: int(attrInt(m, "port"))})
		}
	}
	return items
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
	for i, tracedID := range a.joined[id] {
		traced, _ := a.middleware(tracedID)
		instance.Joined = append(instance.Joined, JoinedInstance{AssetNode: traced.AssetNode, Environment: traced.Environment, PeerEndpoints: traced.PeerEndpoints})
		if i == 0 || worse(traced.Status, instance.Status) {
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
	instance.Origins = map[string]string{
		"host": string(discover.SourceEdge), "liveness": string(discover.SourceEdge),
		"dependents": string(discover.SourceTraces), "calls": string(discover.SourceTraces),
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
	if n.row.OwnerID == 0 {
		instance.Environment, _ = n.row.Attrs[discover.AttrSeriesEnvironment].(string)
	}
	instance.PeerEndpoints = peerEndpoints(n.row.Attrs)
	inContainer := false
	if n.row.OwnerID != 0 {
		// "<protocol>/<port>", or "<protocol>/<port>/<container id>" for a socket only a container's networks reach.
		if protocol, raw, ok := strings.Cut(n.row.Key, "/"); ok && protocol != "" {
			raw, container, _ := strings.Cut(raw, "/")
			if port, err := strconv.Atoi(raw); err == nil {
				instance.Protocol, instance.Port, inContainer = protocol, port, container != ""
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
	case inContainer:
		instance.LivenessReason = LivenessInContainer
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

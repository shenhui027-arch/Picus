package topology

import (
	"context"
	"crypto/sha256"
	"maps"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"picus/internal/devices"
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
	// No current private listener was observed and no host port leads to the container.
	LivenessInContainer = "in_container"
)

// AssetNode is a node as the resource pages show it.
type AssetNode struct {
	ID          int64   `json:"id"`
	Kind        string  `json:"kind"`
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name,omitempty"`
	Subtype     string  `json:"subtype"`
	Status      string  `json:"status"`
	Reason      *reason `json:"reason"`
	Stale       bool    `json:"stale"`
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
	// LivenessNoHost. Private TCP sockets need a current Edge sighting in the same container,
	// otherwise LivenessInContainer. Other protocols have LivenessNotTCP.
	Liveness       string     `json:"liveness"`
	LivenessReason string     `json:"liveness_reason"`
	Sources        []string   `json:"sources"`
	LastSeenAt     *time.Time `json:"last_seen_at"`
	// Joined are the peers known only from traces that this instance stands for (see traceJoins).
	// Their calls and dependents belong to this instance in the graph.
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
	Proxy         bool           `json:"proxy,omitempty"`
}

// ServiceEntry is a service node with its identity.
type ServiceEntry struct {
	AssetNode
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
}

// ServiceIdentity identifies a service in the topology.
type ServiceIdentity struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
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
	g             *graph
	incidentIndex *incidentIndex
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
	a := &Assets{g: g, incidentIndex: newIncidentIndex(g, aliases), check: check, services: map[serviceKey]telemetry.ServiceState{}, tracesOK: data.tracesOK}
	for _, s := range data.services {
		a.services[serviceKey{s.Name, s.Namespace, s.Environment}] = s
	}
	a.absorbed = make(map[int64]int64, len(g.joins))
	for id, join := range g.joins {
		if !join.service {
			a.absorbed[id] = join.into
		}
	}
	a.joined = make(map[int64][]int64, len(g.joinedRows))
	for id, rows := range g.joinedRows {
		for _, row := range rows {
			a.joined[id] = append(a.joined[id], row.ID)
		}
	}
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
	mu         sync.Mutex
	entry      *assetsEntry
	ttl        time.Duration // assetsTTL; tests change it
	gap        time.Duration // assetsMissGap; tests change it
	forcedAt   time.Time     // when a miss last forced a load
	stored     *assetSnapshot
	storedAt   time.Time
	generation uint64             // isolate in-flight reads started before a topology change
	reading    singleflight.Group // asset and navigation requests share a cold database read
}

type assetSnapshot struct {
	snapshot
	middlewareCount   func() int
	serviceIdentities func() []ServiceIdentity

	offlineMu  sync.Mutex
	offlineKey string
	offline    map[string]int
}

func deviceStatusDigest(devs map[int64]devices.Device) string {
	ids := make([]int64, 0, len(devs))
	for id := range devs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	h := sha256.New()
	for _, id := range ids {
		h.Write([]byte(strconv.FormatInt(id, 10)))
		h.Write([]byte{':'})
		h.Write([]byte(devs[id].Status))
		h.Write([]byte{';'})
	}
	return string(h.Sum(nil))
}

func (s *assetSnapshot) offlineCounts(devs map[int64]devices.Device, compute func() map[string]int) map[string]int {
	key := deviceStatusDigest(devs)
	s.offlineMu.Lock()
	if s.offline != nil && s.offlineKey == key {
		out := maps.Clone(s.offline)
		s.offlineMu.Unlock()
		return out
	}
	s.offlineMu.Unlock()

	counts := compute()
	s.offlineMu.Lock()
	s.offlineKey, s.offline = key, maps.Clone(counts)
	s.offlineMu.Unlock()
	return counts
}

func (c *assetsCache) invalidate() {
	c.mu.Lock()
	c.stored = nil
	c.storedAt = time.Time{}
	c.entry = nil
	c.generation++
	c.mu.Unlock()
}

func (c *assetsCache) matchSnapshot(snap snapshot) *assetSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stored != nil && c.stored.now.Equal(snap.now) && c.stored.cursor == snap.cursor {
		return c.stored
	}
	return nil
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
	if err != nil || a.g.nodes[id] != nil || a.absorbed[id] != 0 {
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
		c.stored = nil
		c.generation++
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
	return e.wait(ctx)
}

func (e *assetsEntry) wait(ctx context.Context) (*Assets, error) {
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
		c.mu.Lock()
		if err != nil && fallback != nil {
			value, err, at = fallback.value, nil, fallback.at
		} else if err == nil && value != nil && value.g != nil && c.stored != nil {
			switch {
			case value.Now().Equal(c.stored.now):
				// Reusing a navigation snapshot does not extend its lifetime.
				at = c.storedAt
			case value.Now().Before(c.stored.now):
				// Navigation refreshed the stored graph while asset details were loading.
				at = time.Time{}
			}
		}
		e.value, e.err, e.at = value, err, at
		c.mu.Unlock()
		close(e.ready)
	}()
	return e
}

// readSnapshot shares the stored graph before telemetry verdicts and host sockets are loaded.
func (c *assetsCache) readSnapshot(ctx context.Context, load func(context.Context) (snapshot, error), staleAfter func(string) time.Duration) (*assetSnapshot, error) {
	ttl := c.window()
	cached := func() *assetSnapshot {
		c.mu.Lock()
		defer c.mu.Unlock()
		if time.Since(c.storedAt) < ttl {
			return c.stored
		}
		return nil
	}
	if stored := cached(); stored != nil {
		return stored, nil
	}

	c.mu.Lock()
	generation := c.generation
	c.mu.Unlock()
	result := c.reading.DoChan(strconv.FormatUint(generation, 10), func() (any, error) {
		if stored := cached(); stored != nil {
			return stored, nil
		}

		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), assetsLoadTimeout)
		defer cancel()
		snap, err := load(loadCtx)
		if err != nil {
			return nil, err
		}
		stored := &assetSnapshot{
			snapshot: snap,
			middlewareCount: sync.OnceValue(func() int {
				return len(build(snap, staleAfter, true, false).middlewareIDs)
			}),
			serviceIdentities: sync.OnceValue(func() []ServiceIdentity {
				g := build(snap, staleAfter, true, false)
				services := (&Assets{g: g}).Services()
				identities := make([]ServiceIdentity, len(services))
				for i, service := range services {
					identities[i] = ServiceIdentity{
						ID: service.ID, Name: service.Name,
						Namespace: service.Namespace, Environment: service.Environment,
					}
				}
				return identities
			}),
		}
		c.mu.Lock()
		if c.generation == generation {
			c.stored, c.storedAt = stored, time.Now()
		}
		c.mu.Unlock()
		return stored, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*assetSnapshot), nil
	}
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
	reading, err := m.assets.readSnapshot(ctx, m.store.load, m.staleAfterFor)
	if err != nil {
		return nil, err
	}
	snap := reading.snapshot
	data, _ := m.statusFor(ctx, &snap)
	g := m.presentGraph(snap, data, true, false)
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
		ID: v.ID, Kind: v.Kind, Name: v.Name, DisplayName: a.g.instanceDisplayName(n), Subtype: v.Subtype,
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

// MiddlewareCount counts visible instances without probing their status or assembling details.
func (m *Module) MiddlewareCount(ctx context.Context) (int, time.Time, error) {
	c := &m.assets
	c.mu.Lock()
	e := c.entry
	c.mu.Unlock()
	if e != nil && e.done() && time.Since(e.at) < c.window() {
		a, err := e.wait(ctx)
		if err != nil {
			return 0, time.Time{}, err
		}
		return a.MiddlewareCount(), a.Now(), nil
	}

	reading, err := c.readSnapshot(ctx, m.store.load, m.staleAfterFor)
	if err != nil {
		return 0, time.Time{}, err
	}
	return reading.middlewareCount(), reading.now, nil
}

// MiddlewareCount counts all visible middleware instances in this reading.
func (a *Assets) MiddlewareCount() int { return len(a.g.middlewareIDs) }

// Middleware returns every middleware instance, by name and then id; a traced node joined to an
// Edge-found instance is listed only as that instance.
func (a *Assets) Middleware() []MiddlewareInstance {
	items := make([]MiddlewareInstance, 0, len(a.g.middlewareIDs))
	for _, id := range a.g.middlewareIDs {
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
	for _, row := range a.g.joinedRows[id] {
		subtype, _ := row.Attrs[discover.AttrSubtype].(string)
		environment, ok := row.Attrs[discover.AttrEnvironment].(string)
		if !ok {
			environment, _ = row.Attrs[discover.AttrSeriesEnvironment].(string)
		}
		instance.Joined = append(instance.Joined, JoinedInstance{
			AssetNode: AssetNode{ID: row.ID, Kind: row.Kind, Name: row.Name, Subtype: subtype,
				Status: instance.Status, Reason: instance.Reason, DeviceID: attrInt(row.Attrs, discover.AttrDeviceID)},
			Environment: environment, PeerEndpoints: peerEndpoints(row.Attrs), Proxy: a.g.joins[row.ID].proxy,
		})
		if row.Manual && !slices.Contains(instance.Sources, string(discover.SourceManual)) {
			instance.Sources = append(instance.Sources, string(discover.SourceManual))
		}
		for i := range row.Sources {
			source := &row.Sources[i]
			if !slices.Contains(instance.Sources, source.Source) {
				instance.Sources = append(instance.Sources, source.Source)
			}
			if instance.LastSeenAt == nil || source.LastSeen.After(*instance.LastSeenAt) {
				instance.LastSeenAt = &source.LastSeen
			}
		}
	}
	instance.Origins = map[string]string{
		"host": string(discover.SourceEdge), "liveness": string(discover.SourceEdge),
		"dependents": string(discover.SourceTraces), "calls": string(discover.SourceTraces),
	}
	return instance, true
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
	var socket instanceEndpoint
	if n.row.OwnerID != 0 {
		socket = instanceSocket(n.row.Attrs, n.row.Key)
		instance.Protocol, instance.Port = socket.protocol, socket.port
	}
	var privateListening bool
	seen := map[int64]bool{}
	for _, e := range a.g.adj[id] {
		switch {
		case e.From == id && e.Relation == relationRunsOn && instance.Host == nil:
			host, _ := a.Node(e.To)
			if host.Kind == string(discover.KindHost) {
				instance.Host = &host
				for _, source := range e.Sources {
					if process, _ := source.row.Detail["process"].(string); instance.Process == "" {
						instance.Process = process
					}
					if socket.scope == discover.ScopeContainer && source.Source == string(discover.SourceEdge) &&
						source.Via == "listen" && !source.Stale && source.row.Detail["container"] == socket.containerID {
						attrs := a.g.nodes[e.To].row.Attrs
						private, _ := attrs[discover.AttrContainerListeners].(map[string]any)
						privateListening = attrs[discover.AttrListenersMissing] == false && slices.Contains(instancePorts(private, socket.containerID), socket.port)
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
	ports := socket.reachablePorts(n.row.Attrs)
	switch {
	case instance.Host == nil:
		instance.LivenessReason = LivenessNoHost
	case instance.Protocol != "tcp":
		instance.LivenessReason = LivenessNotTCP
	case socket.scope == discover.ScopeContainer:
		instance.LivenessReason = LivenessInContainer
		if privateListening {
			instance.Liveness, instance.LivenessReason = LivenessUp, ""
		}
	case len(ports) > 0:
		state, reason := a.check(instance.Host.Name, ports[0])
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

// ServiceIdentities lists the visible service identities by name, namespace, and environment.
func (m *Module) ServiceIdentities(ctx context.Context) ([]ServiceIdentity, error) {
	reading, err := m.assets.readSnapshot(ctx, m.store.load, m.staleAfterFor)
	if err != nil {
		return nil, err
	}
	return slices.Clone(reading.serviceIdentities()), nil
}

// ServiceNodeIDs uses the same visible identities as the asset links endpoint.
func (m *Module) ServiceNodeIDs(ctx context.Context) (map[telemetry.ServiceID]int64, error) {
	reading, err := m.assets.readSnapshot(ctx, m.store.load, m.staleAfterFor)
	if err != nil {
		return nil, err
	}
	identities := reading.serviceIdentities()
	ids := make(map[telemetry.ServiceID]int64, len(identities))
	for _, item := range identities {
		ids[telemetry.ServiceID{Name: item.Name, Namespace: item.Namespace, Environment: item.Environment}] = item.ID
	}
	return ids, nil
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
			if slices.ContainsFunc(detail.Downstream, func(r AssetRelation) bool { return r.Node.ID == relation.Node.ID }) {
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

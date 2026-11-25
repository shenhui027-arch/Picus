package topology

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// The component map: one model behind the flow (链路) and architecture (架构) views, and the
// component layer of the deployment (部署) view (docs/设计/拓扑三视图重设计.md §5.3).
//
//	GET /api/v1/topology/map?app=<system id>   -> MapView
//
// A component is a service (by namespace, environment and name) or a logical unit of middleware
// (units.go). Links are the calls, dependencies and TCP connections between components, with the
// strongest evidence kept. Read-only over the existing graph; nothing is stored.

type MapView struct {
	Systems    []MapSystem    `json:"systems"`
	Components []MapComponent `json:"components"`
	Links      []MapLink      `json:"links"`
	Orphans    []MapOrphan    `json:"orphans"`  // components with no link at all
	Coverage   MapCoverage    `json:"coverage"` // components with health data / all
	Hosts      []MapHost      `json:"hosts"`    // a fixed order for the deployment view
}

// MapSystem is a business system: an application node, or derived (B4) from an entry service and
// the weakly connected part of the call graph it reaches.
type MapSystem struct {
	ID       string   `json:"id"` // "app:<id>" or "derived:<entry component key>"
	Name     string   `json:"name"`
	Derived  bool     `json:"derived"`
	EntryIDs []string `json:"entry_ids"` // component keys
}

// Component kinds, tiers, roles and statuses.
const (
	MapKindService    = "service"
	MapKindMiddleware = "middleware"
	MapKindExternal   = "external"
	MapKindWorkload   = "workload"

	MapTierAccess        = "access"
	MapTierApp           = "app"
	MapTierMiddleware    = "middleware"
	MapTierData          = "data"
	MapTierObservability = "observability"

	MapRoleEntry   = "entry"
	MapRoleGateway = "gateway"
	MapRoleShared  = "shared"
)

type MapComponent struct {
	Key       string   `json:"key"` // "service:<ns>/<env>/<name>" or "unit:<smallest instance id>"
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Family    string   `json:"family"`
	Abbr      string   `json:"abbr"`
	Tier      string   `json:"tier"`
	Role      string   `json:"role"`       // entry | gateway | shared | ""
	SystemIDs []string `json:"system_ids"` // empty: shared by several systems (or none)
	Depth     int      `json:"depth"`      // longest path from an entry, after breaking cycles
	Instances int      `json:"instances"`
	Topology  string   `json:"topology"` // unit shape code: single | primary_replica | cluster | split (e.g. FE+CN)
	HostIDs   []int64  `json:"host_ids"`
	NodeIDs   []int64  `json:"node_ids"`
	Status    string   `json:"status"` // ok | warn | bad | unknown
	Reason    *reason  `json:"reason,omitempty"`
}

// Link modes and evidence, strongest evidence first.
const (
	MapModeSync  = "sync"
	MapModeAsync = "async" // messaging: From is the producer side of the data flow

	MapEvidenceManual   = "manual"
	MapEvidenceTrace    = "trace"
	MapEvidenceDeclared = "declared"
	MapEvidenceTCP      = "tcp"
)

type MapLink struct {
	From     string   `json:"from"`
	To       string   `json:"to"`
	Mode     string   `json:"mode"`
	Evidence string   `json:"evidence"`
	Protocol string   `json:"protocol"` // from the target family and port
	Port     int      `json:"port,omitempty"`
	RPS      *float64 `json:"rps,omitempty"`
	ErrRate  *float64 `json:"err_rate,omitempty"`
	P95Ms    *float64 `json:"p95_ms,omitempty"`
	Status   string   `json:"status"`
	EdgeIDs  []string `json:"edge_ids"` // the /topology/graph edges it stands for
}

// Orphan reasons.
const (
	OrphanNoTraffic      = "no_traffic"      // traced, but no call seen in the window
	OrphanNotTraced      = "not_traced"      // found by Edge only, no trace or TCP evidence
	OrphanInfraOnly      = "infra_only"      // monitoring, exporters, collectors
	OrphanUnresolvedPeer = "unresolved_peer" // a trace peer that matched no instance
)

type MapOrphan struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type MapCoverage struct {
	WithHealth int `json:"with_health"`
	Total      int `json:"total"`
}

type MapHost struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (m *Module) mapHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	g, _, _, _, err := m.loadGraph(r.Context(), true, false)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	app := r.URL.Query().Get("app")
	view := buildMapFor(g, nil, app)
	if app != "" && len(view.Systems) == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.app_not_found", "应用不存在")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, view)
}

// buildMap derives the component map from the graph (keep limits it; nil = all). Steps, each a
// separate function with its own tests:
//  1. units: buildUnits (units.go) for middleware; services keyed by namespace/env/name;
//  2. links: calls, depends_on and talks_to between components, strongest evidence, self-links dropped;
//     messaging targets give async links in data-flow direction;
//  3. systems: application nodes, else derived from entry services (B4); middleware used by
//     several systems is shared (SystemIDs empty, Role shared);
//  4. tier from the catalog family's Tier (empty: middleware); services app; exporters and
//     collectors observability; role entry from AttrEntry, gateway for proxy families;
//  5. depth: longest path from entries after breaking cycles deterministically;
//  6. orphans and coverage; hosts in name order.
//
// Output order is deterministic (sorted keys) so the console layout is stable.
func buildMap(g *graph, keep keepSet) MapView {
	return buildMapFor(g, keep, "")
}

func buildMapFor(g *graph, keep keepSet, app string) MapView {
	components, keys := mapComponents(g, keep)
	links := mapLinks(g, components, keys)
	systems, selected := mapSystems(g, keep, components, keys, links, app)
	if app != "" {
		maps.DeleteFunc(components, func(key string, _ *MapComponent) bool { return !selected[key] })
		links = slices.DeleteFunc(links, func(link MapLink) bool { return !selected[link.From] || !selected[link.To] })
		systems = slices.DeleteFunc(systems, func(system MapSystem) bool { return system.ID != app })
	}
	mapDepth(components, links)
	view := MapView{Systems: systems, Links: links, Components: make([]MapComponent, 0, len(components))}
	for _, key := range slices.Sorted(maps.Keys(components)) {
		view.Components = append(view.Components, *components[key])
	}
	mapSummary(g, keep, app != "", &view)
	return view
}

func mapComponents(g *graph, keep keepSet) (map[string]*MapComponent, map[int64]string) {
	defs := catalog.Active()
	families := map[string]catalog.Family{}
	for _, family := range defs.Families() {
		families[family.Family] = family
	}
	components, keys := map[string]*MapComponent{}, map[int64]string{}
	severity := map[string]int{statusOK: 1, statusWarn: 2, statusBad: 3}
	add := func(key, name, kind, family, topology string, id int64) {
		n := g.nodes[id]
		c := components[key]
		if c == nil {
			c = &MapComponent{Key: key, Name: name, Kind: kind, Family: family, Topology: topology,
				SystemIDs: []string{}, HostIDs: []int64{}, Status: statusUnknown}
			components[key] = c
		}
		c.Tier, c.Abbr = mapTier(n, families[family]), families[family].Abbr
		if role := mapNodeRole(n); c.Role == "" || role == MapRoleEntry {
			c.Role = role
		}
		c.Instances++
		c.NodeIDs = append(c.NodeIDs, id)
		keys[id] = key
		status := n.status
		switch status {
		case statusOffline:
			status = statusBad
		case statusIdle:
			status = statusOK
		case statusOK, statusWarn, statusBad:
		default:
			status = statusUnknown
		}
		if len(c.NodeIDs) == 1 || severity[status] > severity[c.Status] {
			c.Status, c.Reason = status, n.reason
		}
		if host := g.ownerHost(id); host != nil {
			c.HostIDs = append(c.HostIDs, host.row.ID)
		}
		for _, e := range g.adj[id] {
			if e.From == id && e.Relation == relationRunsOn && !e.Stale && g.nodes[e.To] != nil {
				if h := g.nodes[e.To]; h.kind() == string(discover.KindHost) {
					c.HostIDs = append(c.HostIDs, e.To)
				} else if owner := g.ownerHost(e.To); owner != nil {
					c.HostIDs = append(c.HostIDs, owner.row.ID)
				}
			}
		}
	}
	for _, u := range buildUnits(g, keep) {
		name := g.nodes[u.Members[0]].row.Name
		if display := families[u.Family].Display; len(u.Members) > 1 && display != "" {
			name = display
		}
		for _, id := range u.Members {
			add(u.Key, name, MapKindMiddleware, u.Family, u.Topology, id)
		}
	}
	for _, id := range g.order {
		if keep != nil && !keep[id] {
			continue
		}
		n := g.nodes[id]
		kind, name := n.kind(), n.row.Name
		key := kind + ":" + strconv.FormatInt(id, 10)
		switch kind {
		case MapKindService:
			ns, _ := n.row.Attrs[discover.AttrNamespace].(string)
			env, _ := n.row.Attrs[discover.AttrEnvironment].(string)
			key = "service:" + discover.ServiceKey(ns, env, name)
		case string(discover.KindProcess):
			kind = MapKindWorkload
		case MapKindWorkload, MapKindExternal:
		default:
			continue
		}
		add(key, name, kind, defs.RoleFamily(mapSubtype(n)), "single", id)
	}
	for _, e := range g.edges {
		if e.Relation != relationBelongsTo || e.Stale || (keep != nil && !keep[e.To]) ||
			keys[e.From] == "" || g.nodes[e.To] == nil {
			continue
		}
		if family := mapClusterFamily(g.nodes[e.To]); family != "" && family == defs.RoleFamily(mapSubtype(g.nodes[e.From])) &&
			slices.Contains(families[family].Cluster, "membership") {
			keys[e.To] = keys[e.From]
		}
	}
	for _, c := range components {
		slices.Sort(c.HostIDs)
		c.HostIDs = slices.Compact(c.HostIDs)
	}
	return components, keys
}

func mapSubtype(n *gnode) string {
	subtype, _ := n.row.Attrs[discover.AttrSubtype].(string)
	return strings.ToLower(subtype)
}

func mapNodeRole(n *gnode) string {
	if n.row.Attrs[discover.AttrEntry] == true {
		return MapRoleEntry
	}
	defs := catalog.Active()
	subtype := mapSubtype(n)
	if subtype == "" && n.kind() == MapKindService {
		subtype = defs.ComponentFamily(strings.ToLower(n.row.Name))
	}
	if defs.HasTrait(subtype, catalog.TraitProxy) || defs.HasTrait(subtype, catalog.TraitServiceEntry) {
		return MapRoleGateway
	}
	return ""
}

func mapTier(n *gnode, family catalog.Family) string {
	switch n.kind() {
	case MapKindService, MapKindWorkload:
		return MapTierApp
	case string(discover.KindProcess):
		process, _ := n.row.Attrs[discover.AttrProcess].(string)
		if process == "" {
			process, _, _ = strings.Cut(n.row.Name, "@")
		}
		if n.row.Attrs[discover.AttrRole] == discover.RoleCollector ||
			catalog.Active().CollectorWordSuffix(strings.ToLower(process)) {
			return MapTierObservability
		}
		return MapTierApp
	}
	return cmp.Or(family.Tier, MapTierMiddleware)
}

func mapEdgePorts(e *gedge) []int {
	var ports []int
	if port, _ := strconv.Atoi(e.ToPort); port > 0 {
		ports = append(ports, port)
	}
	for _, s := range e.Sources {
		if s.row == nil || (s.Stale && !e.Stale) {
			continue
		}
		ports = append(ports, instancePorts(s.row.Detail, "ports")...)
		if port := instancePortNumber(s.row.Detail["port"]); port > 0 {
			ports = append(ports, port)
		}
	}
	return ports
}

func mapLinks(g *graph, components map[string]*MapComponent, keys map[int64]string) []MapLink {
	defs := catalog.Active()
	queues := map[string]bool{}
	for _, f := range defs.Families() {
		queues[f.Family] = f.Icon == "queue"
	}
	ranks := []string{MapEvidenceTCP, MapEvidenceDeclared, MapEvidenceTrace, MapEvidenceManual}
	links := map[[2]string]*MapLink{}
	failures := map[[2]string]float64{}
	for _, e := range g.edges {
		from, to := keys[e.From], keys[e.To]
		if from == "" || to == "" || from == to ||
			(e.Relation != relationCalls && e.Relation != relationDependsOn && e.Relation != relationTalksTo) {
			continue
		}
		pair := [2]string{from, to}
		link := links[pair]
		if link == nil {
			link = &MapLink{From: from, To: to, Mode: MapModeSync, Status: statusUnknown}
			links[pair] = link
		}
		link.EdgeIDs = append(link.EdgeIDs, e.ID)
		// Trace messaging edges already point downstream. TCP preserves the observed socket direction.
		fromFamily, toFamily := components[from].Family, components[to].Family
		if queues[fromFamily] || queues[toFamily] || mapEdgeVia(e, "messaging") {
			link.Mode = MapModeAsync
		}
		evidence := MapEvidenceDeclared
		if e.Relation == relationTalksTo {
			evidence = MapEvidenceTCP
		}
		for _, s := range e.Sources {
			if s.Source != string(discover.SourceTraces) {
				continue
			}
			evidence = MapEvidenceTrace
			if s.Stale || s.row == nil || s.Via == "trace_parent" {
				continue
			}
			if rate, ok := s.row.Detail["rate"].(float64); ok {
				if link.RPS == nil {
					link.RPS = new(float64)
				}
				*link.RPS += rate
				failed, _ := s.row.Detail["failed_rate"].(float64)
				failures[pair] += failed
			}
		}
		if e.Manual {
			evidence = MapEvidenceManual
		}
		if e.presence.State == presenceDisconnected || e.presence.State == presenceKnownOffline {
			link.Status = statusBad
		}
		if slices.Index(ranks, evidence) > slices.Index(ranks, link.Evidence) {
			link.Evidence = evidence
		}
		ports := mapEdgePorts(e)
		if len(ports) > 0 {
			port := slices.Min(ports)
			if link.Port == 0 || port < link.Port {
				link.Port = port
			}
		}
	}
	out := make([]MapLink, 0, len(links))
	for pair, link := range links {
		if link.RPS != nil && *link.RPS > 0 {
			ratio := failures[pair] / *link.RPS
			link.ErrRate = &ratio
			if link.Status != statusBad {
				link.Status = tone(ratio, failedWarn, failedBad)
			}
		}
		family := components[link.To].Family
		if queues[components[link.From].Family] {
			family = components[link.From].Family
		}
		link.Protocol = defs.ProtocolFamily(family)
		switch {
		case !queues[family] && (link.Port == 80 || link.Port == 8080):
			link.Protocol = "http"
		case !queues[family] && (link.Port == 443 || link.Port == 8443):
			link.Protocol = "https"
		case link.Protocol == "" && link.Evidence == MapEvidenceTCP:
			link.Protocol = "tcp"
		case link.Protocol == "" && link.Mode == MapModeAsync:
			link.Protocol = "messaging"
		}
		slices.Sort(link.EdgeIDs)
		out = append(out, *link)
	}
	slices.SortFunc(out, func(a, b MapLink) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return out
}

func mapSystems(g *graph, keep keepSet, components map[string]*MapComponent, keys map[int64]string, links []MapLink, app string) ([]MapSystem, map[string]bool) {
	systems := []MapSystem{}
	downstream := map[string][]string{}
	for _, e := range links {
		downstream[e.From] = append(downstream[e.From], e.To)
		if e.Mode == MapModeAsync && components[e.From].Kind == MapKindMiddleware && components[e.To].Kind == MapKindService {
			downstream[e.To] = append(downstream[e.To], e.From)
		}
	}
	var selected map[string]bool
	add := func(system MapSystem, seeds []string) {
		system.EntryIDs = []string{}
		slices.Sort(seeds)
		queue := slices.Compact(seeds)
		seen := map[string]bool{}
		for _, key := range queue {
			if components[key].Role == MapRoleEntry {
				system.EntryIDs = append(system.EntryIDs, key)
			}
			seen[key] = true
		}
		for len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			c := components[key]
			c.SystemIDs = append(c.SystemIDs, system.ID)
			for _, to := range downstream[key] {
				if !seen[to] && components[to].Kind != MapKindService {
					seen[to] = true
					queue = append(queue, to)
				}
			}
		}
		if system.ID == app {
			selected = seen
		}
		systems = append(systems, system)
	}
	for _, id := range g.order {
		n := g.nodes[id]
		if (keep != nil && !keep[id]) || n.kind() != string(discover.KindApplication) {
			continue
		}
		var seeds []string
		for _, e := range g.adj[id] {
			if e.To == id && e.Relation == relationBelongsTo && keys[e.From] != "" {
				seeds = append(seeds, keys[e.From])
			}
		}
		add(MapSystem{ID: "app:" + strconv.FormatInt(id, 10), Name: n.row.Name}, seeds)
	}
	if len(systems) == 0 {
		// Shared dependencies cannot join two otherwise independent service call graphs.
		weak := map[string][]string{}
		for _, e := range g.edges {
			a, b := keys[e.From], keys[e.To]
			if e.Relation == relationCalls && a != "" && b != "" &&
				components[a].Kind == MapKindService && components[b].Kind == MapKindService {
				weak[a], weak[b] = append(weak[a], b), append(weak[b], a)
			}
		}
		seen := map[string]bool{}
		for _, entry := range slices.Sorted(maps.Keys(components)) {
			c := components[entry]
			if seen[entry] || c.Kind != MapKindService || c.Role != MapRoleEntry {
				continue
			}
			seeds := []string{entry}
			seen[entry] = true
			for i := 0; i < len(seeds); i++ {
				for _, key := range weak[seeds[i]] {
					if !seen[key] {
						seen[key] = true
						seeds = append(seeds, key)
					}
				}
			}
			add(MapSystem{ID: "derived:" + entry, Name: c.Name, Derived: true}, seeds)
		}
	}
	for _, c := range components {
		slices.Sort(c.SystemIDs)
		if c.Kind == MapKindMiddleware && len(c.SystemIDs) > 1 {
			c.SystemIDs, c.Role = []string{}, MapRoleShared
		}
	}
	slices.SortFunc(systems, func(a, b MapSystem) int { return cmp.Compare(a.ID, b.ID) })
	return systems, selected
}

func mapDepth(components map[string]*MapComponent, links []MapLink) {
	out := map[string][]string{}
	for _, link := range links {
		out[link.From] = append(out[link.From], link.To)
	}
	for _, next := range out {
		slices.Sort(next)
	}
	state, back := map[string]uint8{}, map[[2]string]bool{}
	var order []string
	var visit func(string)
	visit = func(from string) {
		state[from] = 1
		for _, to := range out[from] {
			switch state[to] {
			case 0:
				visit(to)
			case 1:
				back[[2]string{from, to}] = true
			}
		}
		state[from] = 2
		order = append(order, from)
	}
	for _, key := range slices.Sorted(maps.Keys(components)) {
		if components[key].Role == MapRoleEntry && state[key] == 0 {
			visit(key)
		}
	}
	for i := len(order) - 1; i >= 0; i-- {
		from := order[i]
		for _, to := range out[from] {
			if !back[[2]string{from, to}] {
				components[to].Depth = max(components[to].Depth, components[from].Depth+1)
			}
		}
	}
}

func mapSummary(g *graph, keep keepSet, filtered bool, view *MapView) {
	view.Orphans, view.Hosts = []MapOrphan{}, []MapHost{}
	view.Coverage.Total = len(view.Components)
	linked, hosts := map[string]bool{}, keepSet{}
	for _, link := range view.Links {
		linked[link.From], linked[link.To] = true, true
	}
	for _, c := range view.Components {
		if c.Status != statusUnknown {
			view.Coverage.WithHealth++
		}
		for _, id := range c.HostIDs {
			hosts[id] = true
		}
		if linked[c.Key] {
			continue
		}
		code := OrphanNotTraced
		switch {
		case c.Tier == MapTierObservability:
			code = OrphanInfraOnly
		case c.Kind == MapKindExternal:
			code = OrphanUnresolvedPeer
		default:
			for _, id := range c.NodeIDs {
				n := g.nodes[id]
				if _, peer := n.row.Attrs[discover.AttrPeerUnaddressed]; peer {
					code = OrphanUnresolvedPeer
					break
				}
				if slices.Contains(n.sources, string(discover.SourceTraces)) {
					code = OrphanNoTraffic
				}
			}
		}
		view.Orphans = append(view.Orphans, MapOrphan{Key: c.Key, Reason: code})
	}
	for _, id := range g.order {
		if n := g.nodes[id]; n.kind() == string(discover.KindHost) && (keep == nil || keep[id]) && (!filtered || hosts[id]) {
			view.Hosts = append(view.Hosts, MapHost{ID: id, Name: n.row.Name})
		}
	}
	slices.SortFunc(view.Hosts, func(a, b MapHost) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
}

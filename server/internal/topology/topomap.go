package topology

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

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
	Orphans    []MapOrphan    `json:"orphans"`  // components with no map link
	Coverage   MapCoverage    `json:"coverage"` // components with health data / all
	Hosts      []MapHost      `json:"hosts"`    // a fixed order for the deployment view
	// StaleOverrides are the ids of manual overrides (overrides.go) whose component is gone.
	StaleOverrides []int64 `json:"stale_overrides,omitempty"`
}

// MapSystem is a business system: an application node, or derived (B4) from an entry service and
// the weakly connected part of the call graph it reaches.
type MapSystem struct {
	ID       string   `json:"id"` // "app:<id>" or "derived:<original root component key>"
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
	ShortName string   `json:"short_name,omitempty"`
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
	Overrides []string `json:"overrides,omitempty"` // manual override actions that changed it

	orphan         string
	instanceSuffix string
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
	From          string         `json:"from"`
	To            string         `json:"to"`
	Mode          string         `json:"mode"`
	Evidence      string         `json:"evidence"`
	Protocol      string         `json:"protocol"` // from the target family and port
	Port          int            `json:"port,omitempty"`
	RPS           *float64       `json:"rps,omitempty"`
	ErrRate       *float64       `json:"err_rate,omitempty"`
	P95Ms         *float64       `json:"p95_ms,omitempty"`
	Status        string         `json:"status"`
	EdgeIDs       []string       `json:"edge_ids"` // the /topology/graph edges it stands for
	Detail        map[string]any `json:"detail,omitempty"`
	NoRecentCalls bool           `json:"no_recent_calls,omitempty"`

	messagingDestinations map[string]struct{} // names from current, directed messaging evidence
}

// Orphan reasons.
const (
	OrphanNoTraffic      = "no_traffic"      // traced, but no call seen in the window
	OrphanNotTraced      = "not_traced"      // found by Edge only, no trace or TCP evidence
	OrphanInfraOnly      = "infra_only"      // monitoring, exporters, collectors
	OrphanUnresolvedPeer = "unresolved_peer" // no unique instance or published port target
	OrphanClientOnly     = "client_only"     // outbound-only process with no listener or service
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
	Code string `json:"code"`
}

func (m *Module) mapHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var (
		g         *graph
		snap      snapshot
		data      statusData
		overrides []mapOverride
	)
	eg, gctx := errgroup.WithContext(r.Context())
	eg.Go(func() error {
		var err error
		g, snap, _, data, err = m.loadGraph(gctx, true, false)
		return err
	})
	eg.Go(func() error {
		var err error
		overrides, err = m.store.overrides(gctx)
		return err
	})
	if err := eg.Wait(); err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	app := r.URL.Query().Get("app")
	view := buildMapWith(g, nil, app, overrides)
	if app != "" && len(view.Systems) == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "topology.app_not_found", "应用不存在")
		return
	}
	summary := m.graphSummary(g, snap, data)
	httpapi.WriteLargeJSON(w, r, struct {
		MapView
		Summary map[string]any `json:"summary,omitempty"`
	}{view, summary})
}

// buildMap derives the component map from the graph (keep limits it; nil = all). Steps, each a
// separate function with its own tests:
//  1. units: buildUnits (units.go) for middleware; services keyed by namespace/env/name;
//  2. links: calls, depends_on and talks_to between components, strongest evidence, self-links dropped;
//     messaging targets give async links in data-flow direction;
//  3. systems: application nodes, else derived from entry services (B4); attach asynchronous
//     consumers and namespace members, then merge service aliases into their middleware units;
//  4. tier from the catalog family's Tier (empty: middleware); services app; exporters and
//     collectors observability; role entry from AttrEntry, gateway for proxy families;
//  5. depth: longest path from entries after breaking cycles deterministically;
//  6. orphans and coverage; hosts in name order.
//
// buildMapWith also applies people's overrides (overrides.go): merges and hides right after step 1,
// manual systems after step 3 and before the app filter, renames last.
//
// Output order is deterministic (sorted keys) so the console layout is stable.
func buildMap(g *graph, keep keepSet) MapView {
	return buildMapFor(g, keep, "")
}

func buildMapFor(g *graph, keep keepSet, app string) MapView {
	return buildMapWith(g, keep, app, nil)
}

func buildMapWith(g *graph, keep keepSet, app string, overrides []mapOverride) MapView {
	manual := newMapOverrides(overrides)
	components, keys := mapComponents(g, keep)
	manual.fold(components, keys)
	routes := mapTraffic(g, keep, components, keys)
	links := mapLinks(g, components, keys, routes)
	systems := mapSystems(g, keep, components, keys, links)
	if aliases := mapServiceUnits(g, components, keys); len(aliases) > 0 {
		for _, ports := range routes {
			for port, key := range ports {
				ports[port] = cmp.Or(aliases[key], key)
			}
		}
		links = mapLinks(g, components, keys, routes)
		for i := range systems {
			for j, key := range systems[i].EntryIDs {
				systems[i].EntryIDs[j] = cmp.Or(aliases[key], key)
			}
			slices.Sort(systems[i].EntryIDs)
			systems[i].EntryIDs = slices.Compact(systems[i].EntryIDs)
		}
	}
	systems = manual.systems(components, links, systems)
	manual.names(components)
	codes := mapHostCodes(g)
	mapShortNames(g, components, codes)
	stale := manual.stale()
	selected := func(key string) bool { return slices.Contains(components[key].SystemIDs, app) }
	if app != "" {
		links = slices.DeleteFunc(links, func(link MapLink) bool { return !selected(link.From) || !selected(link.To) })
		maps.DeleteFunc(components, func(key string, _ *MapComponent) bool { return !selected(key) })
		systems = slices.DeleteFunc(systems, func(system MapSystem) bool { return system.ID != app })
	}
	for _, c := range components {
		slices.Sort(c.SystemIDs)
		c.SystemIDs = slices.Compact(c.SystemIDs)
		if c.Kind == MapKindMiddleware && len(c.SystemIDs) > 1 {
			c.SystemIDs, c.Role = []string{}, MapRoleShared
		}
	}
	mapDepth(components, links, systems)
	view := MapView{Systems: systems, Links: links, Components: make([]MapComponent, 0, len(components))}
	for _, key := range slices.Sorted(maps.Keys(components)) {
		view.Components = append(view.Components, *components[key])
	}
	mapSummary(g, keep, app != "", codes, &view)
	view.Links = mapCandidateLinks(g, components, keys, links)
	view.StaleOverrides = stale
	return view
}

// Codes follow the device identity across host renames and changes in the visible graph.
// If two rows claim one device, prefer its managed key, then the first in ID-sorted g.order.
func mapHostCodes(g *graph) map[int64]string {
	codes := map[int64]string{}
	owners := map[int64]int64{}
	for _, id := range g.order {
		n := g.nodes[id]
		if n.kind() != string(discover.KindHost) {
			continue
		}
		device := attrInt(n.row.Attrs, discover.AttrDeviceID)
		if device <= 0 {
			codes[id] = "u" + strconv.FormatInt(id, 10)
			continue
		}
		code := fmt.Sprintf("%02d", device)
		prior := owners[device]
		if prior == 0 {
			owners[device], codes[id] = id, code
			continue
		}
		duplicate := id
		if key := discover.DeviceKey(device); n.row.Key == key && g.nodes[prior].row.Key != key {
			owners[device], codes[id], duplicate = id, code, prior
		}
		codes[duplicate] = code + "-n" + strconv.FormatInt(duplicate, 10)
	}
	return codes
}

// Allocate display labels before the application filter. Names and keys stay intact for
// overrides, drill-downs and lookups. A cluster has no single host to put on its label.
func mapShortNames(g *graph, components map[string]*MapComponent, codes map[int64]string) {
	names := map[string]int{}
	for _, c := range components {
		names[c.Name]++
	}
	groups := map[string][]*MapComponent{}
	for _, c := range components {
		if len(c.HostIDs) != 1 || slices.Contains(c.Overrides, OverrideRename) || slices.Contains(c.Overrides, OverrideMergeInto) {
			continue
		}
		code := codes[c.HostIDs[0]]
		n := g.nodes[c.NodeIDs[0]]
		if code == "" || n == nil || n.row.Manual {
			continue
		}
		var base string
		switch c.Kind {
		case MapKindMiddleware:
			if c.Instances == 1 && c.Topology == "single" {
				base = c.Family
			}
		case MapKindWorkload:
			if n.kind() == string(discover.KindProcess) {
				if name, _, ok := strings.Cut(c.Name, "@"); ok {
					process, _ := n.row.Attrs[discover.AttrProcess].(string)
					base = cmp.Or(process, strings.TrimSpace(name))
				}
			}
		case MapKindService:
			if names[c.Name] > 1 {
				base = c.Name
			}
		}
		if base != "" {
			label := base + "-" + code
			groups[label] = append(groups[label], c)
		}
	}
	for _, label := range slices.Sorted(maps.Keys(groups)) {
		group := groups[label]
		slices.SortFunc(group, func(a, b *MapComponent) int { return cmp.Compare(a.NodeIDs[0], b.NodeIDs[0]) })
		for _, c := range group {
			short := label
			if len(group) > 1 {
				row := g.nodes[c.NodeIDs[0]].row
				if port := instanceSocket(row.Attrs, row.Key).port; port > 0 {
					short += ":" + strconv.Itoa(port)
				}
				if c.instanceSuffix != "" {
					short += " · " + c.instanceSuffix
				}
			}
			for names[short] > 0 {
				short += " #" + strconv.FormatInt(c.NodeIDs[0], 10)
			}
			c.ShortName = short
			names[short]++
		}
	}
}

func mapComponents(g *graph, keep keepSet) (map[string]*MapComponent, map[int64]string) {
	defs := catalog.Active()
	families := map[string]catalog.Family{}
	peerFamilies := map[string]string{}
	for _, family := range defs.Families() {
		families[family.Family] = family
		if family.Kind != catalog.Middleware {
			continue
		}
		for _, name := range append([]string{family.Family}, family.Aliases...) {
			name = strings.ToLower(strings.TrimSpace(name))
			if previous, exists := peerFamilies[name]; exists && previous != family.Family {
				peerFamilies[name] = ""
			} else {
				peerFamilies[name] = family.Family
			}
		}
	}
	components, keys := map[string]*MapComponent{}, map[int64]string{}
	hosts := map[int64]int64{}
	hostIDs := g.byKinds(map[string]bool{string(discover.KindHost): true})
	for _, view := range graphNodes(g, g.aliases, nil, hostIDs) {
		if view.SameMachineAs != 0 {
			hosts[view.ID] = view.SameMachineAs
		}
	}
	addHost := func(c *MapComponent, id int64) {
		c.HostIDs = append(c.HostIDs, cmp.Or(hosts[id], id))
	}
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
			addHost(c, host.row.ID)
		}
		for _, e := range g.adj[id] {
			if e.From == id && e.Relation == relationRunsOn && !e.Stale && g.nodes[e.To] != nil {
				if h := g.nodes[e.To]; h.kind() == string(discover.KindHost) {
					addHost(c, e.To)
				} else if owner := g.ownerHost(e.To); owner != nil {
					addHost(c, owner.row.ID)
				}
			}
		}
	}
	byFamily := map[string][]string{}
	type hostLabel struct {
		host  int64
		label string
	}
	singletons := map[hostLabel][]*MapComponent{}
	for _, u := range buildUnits(g, keep) {
		for _, id := range u.Members {
			add(u.Key, "", MapKindMiddleware, u.Family, u.Topology, id)
		}
		c := components[u.Key]
		c.Instances = u.Instances
		c.Name = cmp.Or(families[u.Family].Display, u.Family, g.nodes[u.Members[0]].row.Name)
		if u.Instances == 1 && len(c.HostIDs) > 0 {
			host := slices.Min(c.HostIDs)
			hostName := g.nodes[host].row.Name
			c.Name = cmp.Or(instanceLabel(g.nodes[u.Members[0]], hostName), c.Name+" · "+hostName)
			if u.Family != "" {
				group := hostLabel{host, c.Name}
				singletons[group] = append(singletons[group], c)
			}
		}
		if slices.ContainsFunc(u.Members, func(id int64) bool {
			_, peer := g.nodes[id].row.Attrs[discover.AttrPeerUnaddressed]
			return !peer
		}) {
			byFamily[u.Family] = append(byFamily[u.Family], u.Key)
		}
	}
	var containers map[string]*gnode
	for _, group := range singletons {
		if len(group) < 2 {
			continue
		}
		if containers == nil {
			containers = make(map[string]*gnode, len(g.containers))
			for _, n := range g.containers {
				key := n.row.Key
				if prior := containers[key]; prior == nil || (prior.stale && !n.stale) ||
					(prior.stale == n.stale && n.row.ID < prior.row.ID) {
					containers[key] = n
				}
			}
		}
		mapNameInstances(g, group, containers)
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
		case MapKindExternal:
			if n.row.Attrs[discover.AttrPeerUnaddressed] == true {
				family := peerFamilies[strings.ToLower(strings.TrimSpace(name))]
				if candidates := byFamily[family]; family != "" && len(candidates) == 1 {
					keys[id] = candidates[0]
					continue
				}
			}
		case MapKindWorkload:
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
		if c.Status == statusOK {
			var unknownTraffic, idleReason *reason
			var otherIdle bool
			for _, id := range c.NodeIDs {
				n := g.nodes[id]
				if n.status != statusIdle {
					continue
				}
				if n.reason != nil && n.reason.Code == reasonTrafficUnknown {
					unknownTraffic = n.reason
				} else if !otherIdle {
					otherIdle, idleReason = true, n.reason
				}
			}
			if unknownTraffic != nil && !otherIdle {
				c.Reason = unknownTraffic
			} else if c.Reason != nil && c.Reason.Code == reasonTrafficUnknown {
				c.Reason = idleReason
			}
		}
		slices.Sort(c.HostIDs)
		c.HostIDs = slices.Compact(c.HostIDs)
	}
	return components, keys
}

// mapNameInstances adds a suffix when several instances still have the same label on a host.
func mapNameInstances(g *graph, group []*MapComponent, containers map[string]*gnode) {
	type label struct {
		container, service string
	}
	labels := make([]label, len(group))
	containerNames := map[string]int{}
	for i, component := range group {
		l := &labels[i]
		for _, id := range component.NodeIDs {
			row := g.nodes[id].row
			socket := instanceSocket(row.Attrs, row.Key)
			name, _ := row.Attrs[discover.AttrContainerName].(string)
			runtimeNames := discover.NewContainerNames([]string{socket.containerID}, nil)
			serviceID := g.placements[id]
			if container := containers[socket.containerID]; container != nil {
				if runtimeName := container.row.Name; runtimeName != "" && !runtimeNames.Has(runtimeName) {
					name = runtimeName
				}
				serviceID = cmp.Or(g.placements[container.row.ID], serviceID)
			}
			if name = strings.TrimSpace(name); name != "" && !runtimeNames.Has(name) {
				l.container = cmp.Or(l.container, name)
			}
			if service := g.nodes[serviceID]; service != nil {
				l.service = cmp.Or(l.service, service.row.Name)
			}
		}
		containerNames[l.container]++
	}
	used, serviceNames := map[string]bool{}, map[string]int{}
	for _, l := range labels {
		if l.container != "" && containerNames[l.container] == 1 {
			used[l.container] = true
		} else {
			serviceNames[l.service]++
		}
	}
	for i, l := range labels {
		suffix := l.container
		switch {
		case suffix != "" && containerNames[suffix] == 1:
		case l.service != "" && serviceNames[l.service] == 1 && !used[l.service]:
			suffix = l.service
		default:
			suffix = "#" + strconv.FormatInt(group[i].NodeIDs[0], 10)
		}
		group[i].instanceSuffix = suffix
		group[i].Name += " · " + suffix
	}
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

// mapTraffic resolves port forwarders before building business links. One process can
// expose several containers, so redirects belong to the edge and published port.
func mapTraffic(g *graph, keep keepSet, components map[string]*MapComponent, keys map[int64]string) map[*gedge]map[int]string {
	defs := catalog.Active()
	var forwarders []int64
	for _, id := range g.order {
		n, c := g.nodes[id], components[keys[id]]
		if c == nil || c.Kind != MapKindWorkload {
			continue
		}
		process, _ := n.row.Attrs[discover.AttrProcess].(string)
		name, _, _ := strings.Cut(n.row.Name, "@")
		process = strings.ToLower(cmp.Or(process, name))
		family, strong := defs.ProcessFamily(process, nil)
		switch {
		case n.kind() == string(discover.KindProcess) && strong && defs.HasTrait(family, catalog.TraitPublishedPort):
			forwarders = append(forwarders, id)
		case strong && defs.Kind(family) == catalog.InfraDaemon:
			c.orphan, c.Tier = OrphanInfraOnly, MapTierObservability
		case n.kind() == string(discover.KindProcess) && c.Tier != MapTierObservability && mapClientOnly(g, n, process):
			c.orphan = OrphanClientOnly
		}
	}
	if len(forwarders) == 0 {
		return nil
	}
	routes := map[*gedge]map[int]string{}
	published := map[int64]map[int][]mapPortBinding{}
	for id, n := range g.containers {
		if n.stale || n.row.Attrs[discover.AttrRuntime] != "docker" ||
			n.row.Attrs[discover.AttrContainerState] != "running" || (keep != nil && !keep[id]) {
			continue
		}
		ports, _ := n.row.Attrs[discover.AttrPorts].([]any)
		rawStart, _ := n.row.Attrs[discover.AttrStartedAt].(string)
		start, _ := time.Parse(time.RFC3339, rawStart)
		host := n.row.OwnerID
		for _, item := range ports {
			port, _ := item.(map[string]any)
			hostPort, containerPort := instancePortNumber(port["host_port"]), instancePortNumber(port["container_port"])
			if port["protocol"] != "tcp" || hostPort <= 0 || containerPort <= 0 {
				continue
			}
			if published[host] == nil {
				published[host] = map[int][]mapPortBinding{}
			}
			address, _ := port["host_ip"].(string)
			ip, err := netip.ParseAddr(address)
			if address != "" && err != nil {
				continue
			}
			published[host][hostPort] = append(published[host][hostPort], mapPortBinding{id, containerPort, ip.Unmap(), start})
		}
	}
	instances := map[string][]int64{}
	for id, key := range keys {
		n := g.nodes[id]
		if n.kind() == MapKindMiddleware && components[key] != nil && !n.stale {
			if container := instanceSocket(n.row.Attrs, n.row.Key).containerID; container != "" {
				instances[container] = append(instances[container], id)
			}
		}
	}
	containerKey := func(id int64, port int) string {
		if key := keys[g.placements[id]]; key != "" {
			return key
		}
		n := g.containers[id]
		var candidates []string
		for _, instance := range instances[n.row.Key] {
			if instanceHasPort(g.nodes[instance].row, port) && !slices.Contains(candidates, keys[instance]) {
				candidates = append(candidates, keys[instance])
			}
		}
		if len(candidates) == 1 {
			return candidates[0]
		}
		key := "container:" + strconv.FormatInt(id, 10)
		if components[key] == nil {
			c := &MapComponent{Key: key, Name: n.row.Name, Kind: MapKindWorkload, Tier: MapTierApp,
				Topology: "single", Instances: 1, HostIDs: []int64{n.row.OwnerID}, NodeIDs: []int64{id},
				SystemIDs: []string{}, Status: statusUnknown}
			image, _ := n.row.Attrs[discover.AttrImage].(string)
			repository, fullRepository, name, tag := catalog.ImageParts(image)
			c.Family, _ = defs.Image(repository, fullRepository, name, tag)
			if defs.Kind(c.Family) == catalog.Collector || discover.CollectorProcess("", image) {
				c.Tier = MapTierObservability
			}
			c.Status, c.Reason = containerStatus(n.row.Attrs)
			components[key] = c
		}
		return key
	}
	for _, id := range forwarders {
		key := keys[id]
		host := g.nodes[id].row.OwnerID
		resolved, unresolved := false, false
		for _, edge := range g.adj[id] {
			from := components[keys[edge.From]]
			if edge.candidate || edge.To != id || edge.Relation != relationTalksTo || from == nil || from.orphan != "" {
				continue
			}
			ports := mapEdgePorts(edge)
			slices.Sort(ports)
			ports = slices.Compact(ports)
			unresolved = unresolved || len(ports) == 0
			for _, port := range ports {
				target := mapPortTarget(edge, port, published[host][port])
				if target.node == 0 {
					unresolved = true
					continue
				}
				if routes[edge] == nil {
					routes[edge] = map[int]string{}
				}
				routes[edge][port] = containerKey(target.node, target.port)
				resolved = true
			}
		}
		if resolved && !unresolved {
			delete(components, key)
			delete(keys, id)
		} else {
			components[key].orphan = OrphanUnresolvedPeer
		}
	}
	return routes
}

type mapPortBinding struct {
	node  int64
	port  int
	ip    netip.Addr
	start time.Time
}

func mapPortTarget(edge *gedge, port int, bindings []mapPortBinding) mapPortBinding {
	if len(bindings) == 0 {
		return mapPortBinding{}
	}
	remotes := map[netip.Addr]bool{}
	for _, s := range edge.Sources {
		if s.row == nil || (s.Stale && !edge.Stale) {
			continue
		}
		for _, raw := range tcpStrings(s.row.Detail["tcp_remotes"]) {
			if endpoint, err := netip.ParseAddrPort(raw); err == nil && int(endpoint.Port()) == port {
				remotes[endpoint.Addr().Unmap()] = true
			}
		}
	}
	if len(remotes) == 0 {
		remotes[netip.Addr{}] = true
	}
	var target mapPortBinding
	for remote := range remotes {
		matched := false
		for _, b := range bindings {
			if (edge.LastSeen != nil && b.start.After(*edge.LastSeen)) ||
				(remote.IsValid() && b.ip.IsValid() && b.ip != remote &&
					(!b.ip.IsUnspecified() || b.ip.Is4() != remote.Is4())) {
				continue
			}
			if target.node != 0 && (target.node != b.node || target.port != b.port) {
				return mapPortBinding{}
			}
			target, matched = b, true
		}
		if !matched {
			return mapPortBinding{}
		}
	}
	return target
}

func mapClientOnly(g *graph, n *gnode, process string) bool {
	if n.row.Manual || instanceSocket(n.row.Attrs, n.row.Key).port > 0 {
		return false
	}
	outbound := false
	for _, e := range g.adj[n.row.ID] {
		if e.candidate {
			continue
		}
		switch e.Relation {
		case relationTalksTo:
			if e.To == n.row.ID {
				return false
			}
			outbound = true
		case relationCalls, relationDependsOn:
			return false
		case relationRunsOn, relationBelongsTo:
			if peer := g.nodes[e.other(n.row.ID)]; peer != nil &&
				(peer.kind() == MapKindService || peer.kind() == string(discover.KindApplication)) {
				return false
			}
		}
	}
	if host := g.ownerHost(n.row.ID); host != nil {
		if host.row.Attrs[discover.AttrListenersMissing] == true || host.row.Attrs["listeners_truncated"] == true ||
			instancePortNumber(host.row.Attrs[discover.AttrUnrecognizedDropped]) > 0 {
			return false
		}
		for _, field := range []string{"listeners", discover.AttrUnrecognizedListeners} {
			listeners, _ := host.row.Attrs[field].([]any)
			for _, item := range listeners {
				listener, _ := item.(map[string]any)
				if name, _ := listener[discover.AttrProcess].(string); strings.EqualFold(name, process) {
					return false
				}
			}
		}
	}
	return outbound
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

func mapLinks(g *graph, components map[string]*MapComponent, keys map[int64]string, routes map[*gedge]map[int]string) []MapLink {
	defs := catalog.Active()
	queues := map[string]bool{}
	for _, f := range defs.Families() {
		queues[f.Family] = f.Icon == "queue"
	}
	ranks := []string{MapEvidenceTCP, MapEvidenceDeclared, MapEvidenceTrace, MapEvidenceManual}
	links := map[[2]string]*MapLink{}
	current := map[[2]string]bool{}
	failures := map[[2]string]float64{}
	add := func(e *gedge, from, to string, ports []int) {
		if from == "" || to == "" || from == to || components[from].orphan != "" || components[to].orphan != "" {
			return
		}
		pair := [2]string{from, to}
		link := links[pair]
		if link == nil {
			link = &MapLink{From: from, To: to, Mode: MapModeSync, Status: statusUnknown}
			links[pair] = link
		}
		// A silent trace-only endpoint is not proof of a failed call. Only soften a
		// whole projected link if every underlying edge carries that same evidence.
		link.NoRecentCalls = (len(link.EdgeIDs) == 0 || link.NoRecentCalls) &&
			e.Relation == relationCalls && e.Stale && !e.Manual &&
			e.presence.State == presenceDisconnected && e.presence.Reason == "endpoint_down" && e.presence.Basis == basisTraces &&
			len(e.Sources) > 0 && !slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
			return s.Source != string(discover.SourceTraces) || !s.Stale
		})
		link.EdgeIDs = append(link.EdgeIDs, e.ID)
		if e.presence.State == presenceDisconnected || e.presence.State == presenceKnownOffline {
			link.Status = statusBad
		}
		// Pending presence can clear edge staleness while every source is stale.
		historical := e.Stale || (len(e.Sources) > 0 && !slices.ContainsFunc(e.Sources, func(s edgeSource) bool { return !s.Stale }))
		if historical && current[pair] {
			return
		}
		if !historical && !current[pair] {
			// Keep historical evidence only when no current edge reaches this pair.
			link.Evidence, link.Mode, link.Port = "", MapModeSync, 0
			current[pair] = true
		}
		// Trace messaging edges already point downstream. TCP preserves the observed socket direction.
		fromFamily, toFamily := components[from].Family, components[to].Family
		async := queues[fromFamily] || queues[toFamily] || mapEdgeVia(e, "messaging")
		if async {
			link.Mode = MapModeAsync
		}
		evidence := MapEvidenceDeclared
		if e.Relation == relationTalksTo {
			evidence = MapEvidenceTCP
		}
		for _, s := range e.Sources {
			if async && e.Relation != relationTalksTo && !s.Stale && s.row != nil && s.Via != "trace_parent" {
				if name, _ := s.row.Detail["messaging.destination.name"].(string); strings.TrimSpace(name) != "" {
					if link.messagingDestinations == nil {
						link.messagingDestinations = map[string]struct{}{}
					}
					link.messagingDestinations[name] = struct{}{}
				}
			}
			if s.Source != string(discover.SourceTraces) || (s.Stale && !historical) {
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
		if slices.Index(ranks, evidence) > slices.Index(ranks, link.Evidence) {
			link.Evidence = evidence
		}
		if len(ports) > 0 {
			port := slices.Min(ports)
			if link.Port == 0 || port < link.Port {
				link.Port = port
			}
		}
	}
	for _, e := range g.edges {
		if e.candidate || (e.Relation != relationCalls && e.Relation != relationDependsOn && e.Relation != relationTalksTo) {
			continue
		}
		from := keys[e.From]
		if ports := routes[e]; len(ports) > 0 {
			for port, to := range ports {
				add(e, from, to, []int{port})
			}
		} else {
			add(e, from, keys[e.To], mapEdgePorts(e))
		}
	}
	out := make([]MapLink, 0, len(links))
	for pair, link := range links {
		if link.NoRecentCalls {
			link.Status = statusUnknown
		}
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
		link.EdgeIDs = slices.Compact(link.EdgeIDs)
		out = append(out, *link)
	}
	slices.SortFunc(out, func(a, b MapLink) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return out
}

// mapCandidateLinks adds display-only backend links after the component map has been calculated.
func mapCandidateLinks(g *graph, components map[string]*MapComponent, keys map[int64]string, links []MapLink) []MapLink {
	var pairs map[[2]string]int
	original := len(links)
	for _, e := range g.edges {
		if !e.candidate || e.Relation != relationTalksTo {
			continue
		}
		from, to := keys[e.From], keys[e.To]
		if from == to || components[from] == nil || components[to] == nil {
			continue
		}
		if pairs == nil {
			pairs = make(map[[2]string]int, original)
			for i, link := range links {
				pairs[[2]string{link.From, link.To}] = i
			}
		}
		pair := [2]string{from, to}
		if i, ok := pairs[pair]; ok {
			if i >= original {
				links[i].EdgeIDs = append(links[i].EdgeIDs, e.ID)
			}
			continue
		}
		pairs[pair] = len(links)
		links = append(links, MapLink{From: from, To: to, Mode: MapModeSync, Status: statusUnknown,
			EdgeIDs: []string{e.ID}, Detail: map[string]any{discover.EdgeCandidate: true}})
	}
	if len(links) > original {
		for i := original; i < len(links); i++ {
			slices.Sort(links[i].EdgeIDs)
		}
		slices.SortFunc(links, func(a, b MapLink) int {
			return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
		})
	}
	return links
}

func mapSystems(g *graph, keep keepSet, components map[string]*MapComponent, keys map[int64]string, links []MapLink) []MapSystem {
	systems := []MapSystem{}
	downstream := map[string][]string{}
	for _, e := range links {
		if components[e.From].Tier == MapTierObservability || components[e.To].Tier == MapTierObservability {
			continue
		}
		downstream[e.From] = append(downstream[e.From], e.To)
		if e.Mode == MapModeAsync && components[e.From].Kind == MapKindMiddleware && components[e.To].Kind == MapKindService {
			downstream[e.To] = append(downstream[e.To], e.From)
		}
	}
	calls, weak := map[string][]string{}, map[string][]string{}
	direct := map[string]bool{}
	for _, e := range g.edges {
		a, b := keys[e.From], keys[e.To]
		if a == "" || b == "" || a == b || components[a].orphan != "" || components[b].orphan != "" ||
			components[a].Tier == MapTierObservability || components[b].Tier == MapTierObservability ||
			(e.Relation != relationCalls && e.Relation != relationDependsOn) {
			continue
		}
		inferred := slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
			return s.Source == string(discover.SourceTraces) && s.Via == "trace_parent"
		})
		observed := e.Manual || slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
			return s.Source == string(discover.SourceTraces) && s.Via != "trace_parent" || s.Via == "declared"
		})
		if !observed && !inferred && e.Relation != relationCalls {
			continue
		}
		direct[a] = direct[a] || observed || !inferred
		calls[a] = append(calls[a], b)
		if components[a].Kind == MapKindService && components[b].Kind == MapKindService {
			weak[a], weak[b] = append(weak[a], b), append(weak[b], a)
		}
	}
	reachable := func(seeds []string, members map[string]bool) map[string]bool {
		queue, seen := slices.Clone(seeds), map[string]bool{}
		for _, seed := range seeds {
			seen[seed] = true
		}
		for i := 0; i < len(queue); i++ {
			for _, to := range calls[queue[i]] {
				if members[to] && !seen[to] {
					seen[to] = true
					queue = append(queue, to)
				}
			}
		}
		return seen
	}
	entries := func(seeds []string, members map[string]bool) []string {
		incoming := map[string]bool{}
		for from := range members {
			for _, to := range calls[from] {
				if members[to] {
					incoming[to] = true
				}
			}
		}
		roots := []string{}
		var observed []string
		for _, key := range seeds {
			c := components[key]
			if !incoming[key] && (c.Kind == MapKindService || c.Role == MapRoleGateway || c.Role == MapRoleEntry) {
				roots = append(roots, key)
				if direct[key] {
					observed = append(observed, key)
				}
			}
		}
		// Inferred parents that only call into an already observed path add no entry to it.
		if len(observed) > 0 {
			covered := reachable(observed, members)
			roots = slices.DeleteFunc(roots, func(key string) bool {
				return len(calls[key]) > 0 && !direct[key] && !slices.ContainsFunc(calls[key], func(to string) bool {
					return members[to] && !covered[to]
				})
			})
		}
		return roots
	}
	entryKeys := map[string]bool{}
	dependencies := func(seeds []string) map[string]bool {
		queue := slices.Clone(seeds)
		seen := map[string]bool{}
		for _, key := range queue {
			seen[key] = true
		}
		for len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			for _, to := range downstream[key] {
				if !seen[to] && components[to].Kind != MapKindService {
					seen[to] = true
					queue = append(queue, to)
				}
			}
		}
		return seen
	}
	add := func(system MapSystem, seeds []string) {
		slices.Sort(seeds)
		seeds = slices.Compact(seeds)
		seen := dependencies(seeds)
		system.EntryIDs = entries(seeds, seen)
		for _, key := range system.EntryIDs {
			entryKeys[key] = true
		}
		if system.Derived {
			entry := seeds[0]
			most := -1
			for _, root := range system.EntryIDs {
				if count := len(reachable([]string{root}, seen)); count > most {
					entry, most = root, count
				}
			}
			system.ID = "derived:" + entry
			system.Name = components[entry].Name
			for _, id := range components[entry].NodeIDs {
				attrs := g.nodes[id].row.Attrs
				namespace, _ := attrs[discover.AttrNamespace].(string)
				resourceNamespace, _ := attrs["service.namespace"].(string)
				if name := cmp.Or(namespace, resourceNamespace); name != "" {
					system.Name = name
					break
				}
			}
		}
		for key := range seen {
			c := components[key]
			c.SystemIDs = append(c.SystemIDs, system.ID)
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
			if e.To == id && e.Relation == relationBelongsTo && keys[e.From] != "" && components[keys[e.From]].orphan == "" {
				seeds = append(seeds, keys[e.From])
			}
		}
		add(MapSystem{ID: "app:" + strconv.FormatInt(id, 10), Name: n.row.Name}, seeds)
	}
	if len(systems) == 0 {
		// Shared dependencies cannot join two otherwise independent service call graphs.
		seen := map[string]bool{}
		for _, entry := range slices.Sorted(maps.Keys(components)) {
			c := components[entry]
			if seen[entry] || c.Kind != MapKindService || (len(weak[entry]) == 0 && len(calls[entry]) == 0) {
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
			add(MapSystem{Derived: true}, seeds)
		}
	}
	// A broker can carry unrelated flows. Pair only named destinations on the same broker.
	type brokerDestination struct{ broker, name string }
	producers, consumers := map[brokerDestination][]string{}, map[string][]brokerDestination{}
	for _, link := range links {
		from, to := components[link.From], components[link.To]
		switch {
		case from.Kind == MapKindService && to.Kind == MapKindMiddleware:
			for name := range link.messagingDestinations {
				destination := brokerDestination{to.Key, name}
				producers[destination] = append(producers[destination], from.SystemIDs...)
			}
		case from.Kind == MapKindMiddleware && to.Kind == MapKindService:
			for name := range link.messagingDestinations {
				consumers[to.Key] = append(consumers[to.Key], brokerDestination{from.Key, name})
			}
		}
	}
	namespaces := map[string][]string{}
	for _, system := range systems {
		namespaces[system.Name] = append(namespaces[system.Name], system.ID)
	}
	for _, c := range components {
		if c.Kind != MapKindService || len(c.SystemIDs) > 0 {
			continue
		}
		candidates := map[string]bool{}
		for _, destination := range consumers[c.Key] {
			for _, system := range producers[destination] {
				candidates[system] = true
			}
		}
		for _, id := range c.NodeIDs {
			attrs := g.nodes[id].row.Attrs
			namespace, _ := attrs[discover.AttrNamespace].(string)
			resourceNamespace, _ := attrs["service.namespace"].(string)
			if name := cmp.Or(resourceNamespace, namespace); name != "" {
				for _, system := range namespaces[name] {
					candidates[system] = true
				}
			}
		}
		if len(candidates) == 1 {
			for system := range candidates {
				for key := range dependencies([]string{c.Key}) {
					components[key].SystemIDs = append(components[key].SystemIDs, system)
				}
			}
		}
	}
	for _, c := range components {
		if entryKeys[c.Key] {
			c.Role = MapRoleEntry
		} else if c.Role == MapRoleEntry {
			c.Role = ""
			if defs := catalog.Active(); defs.HasTrait(defs.ComponentFamily(strings.ToLower(c.Name)), catalog.TraitServiceEntry) {
				c.Role = MapRoleGateway
			}
		}
	}
	slices.SortFunc(systems, func(a, b MapSystem) int { return cmp.Compare(a.ID, b.ID) })
	return systems
}

func mapDepth(components map[string]*MapComponent, links []MapLink, systems []MapSystem) {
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
	entries := map[string]bool{}
	for _, system := range systems {
		for _, key := range system.EntryIDs {
			entries[key] = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(components)) {
		if (entries[key] || components[key].Role == MapRoleEntry) && state[key] == 0 {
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

func mapSummary(g *graph, keep keepSet, filtered bool, codes map[int64]string, view *MapView) {
	view.Orphans, view.Hosts = []MapOrphan{}, []MapHost{}
	view.Coverage.Total = len(view.Components)
	linked, hosts := map[string]bool{}, keepSet{}
	for _, link := range view.Links {
		linked[link.From], linked[link.To] = true, true
	}
	for _, c := range view.Components {
		if c.Status != statusUnknown && (c.Reason == nil || c.Reason.Code != reasonTrafficUnknown) {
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
		case c.orphan != "":
			code = c.orphan
		case c.Tier == MapTierObservability:
			code = OrphanInfraOnly
		case c.Kind == MapKindExternal:
			code = OrphanUnresolvedPeer
		default:
			for _, id := range c.NodeIDs {
				n := cmp.Or(g.nodes[id], g.containers[id])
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
			view.Hosts = append(view.Hosts, MapHost{ID: id, Name: n.row.Name, Code: codes[id]})
		}
	}
	slices.SortFunc(view.Hosts, func(a, b MapHost) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
}

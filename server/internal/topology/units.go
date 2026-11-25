package topology

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// Logical units (docs/设计/拓扑三视图重设计.md §1.4 B3) group instances that have a proven
// operational relationship. Unrelated instances of the same family stay separate.
//
// Only hard evidence joins instances, and only the kinds the family declares in catalog Cluster:
//   - replication: a replication/primary-of relation between the instances (metrics or Edge);
//   - membership:  both belong to the same cluster node;
//   - peer_port:   a TCP connection between them on the family's peer port (Port use "peer");
//   - monitors:<family>: attach to one monitored unit of the declared family;
//   - vip:         they share a VIP — later, B12.
// The split flag describes the shape of an already connected unit with distinct roles.
// The unit's key is "unit:<smallest instance node id>" so it stays stable while instances come and go.

// unit is one logical unit.
type unit struct {
	Key       string
	Family    string
	Members   []int64 // instance node ids, sorted
	Topology  string  // single | primary_replica | cluster | split
	Instances int     // distinct instances, including attached monitoring instances
}

// buildUnits groups the graph's middleware instances (keep limits them; nil = all) into units.
// Instances whose family declares no Cluster evidence, or with no joining evidence, are single units.
func buildUnits(g *graph, keep keepSet) []unit {
	defs := catalog.Active()
	families := map[string]catalog.Family{}
	for _, family := range defs.Families() {
		families[family.Family] = family
	}
	containerIDs := map[string]bool{}
	for _, n := range g.containers {
		containerIDs[n.row.Key] = true
	}
	parent, familyOf := map[int64]int64{}, map[int64]string{}
	for _, id := range g.order {
		n := g.nodes[id]
		if (keep == nil || keep[id]) && n.kind() == MapKindMiddleware && mapClusterFamily(n) == "" &&
			!mapRetiredInstance(g, n, containerIDs) {
			parent[id], familyOf[id] = id, defs.RoleFamily(mapSubtype(n))
		}
	}
	root := func(id int64) int64 {
		for parent[id] != id {
			parent[id] = parent[parent[id]]
			id = parent[id]
		}
		return id
	}
	join := func(a, b int64) {
		a, b = root(a), root(b)
		parent[max(a, b)] = min(a, b)
	}
	for id, same := range mapInstanceAliases(g, parent) {
		join(id, same)
	}
	instances := make(map[int64]int64, len(parent))
	for id := range parent {
		instances[id] = root(id)
	}
	replication := keepSet{}
	members := map[int64]int64{}
	var monitorEdges []*gedge
	liveSockets := map[[2]int64]bool{}
	for _, e := range g.edges {
		if e.Stale || e.Relation != relationTalksTo || parent[e.From] == 0 || parent[e.To] == 0 {
			continue
		}
		from, to := g.nodes[e.From].row, g.nodes[e.To].row
		src, dst := instanceSocket(from.Attrs, from.Key), instanceSocket(to.Attrs, to.Key)
		if src.containerID != "" && dst.containerID != "" && dst.port > 0 && slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
			if s.Stale || s.row == nil || s.Source != string(discover.SourceEdge) {
				return false
			}
			return slices.ContainsFunc(tcpStrings(s.row.Detail["tcp_remotes"]), func(raw string) bool {
				endpoint, err := netip.ParseAddrPort(raw)
				return err == nil && int(endpoint.Port()) == dst.port
			})
		}) {
			liveSockets[[2]int64{instances[e.From], instances[e.To]}] = true
		}
	}
	for _, e := range g.edges {
		if parent[e.From] == 0 {
			continue
		}
		family := familyOf[e.From]
		rules := families[family].Cluster
		if parent[e.To] == 0 {
			if !e.Stale && e.Relation == relationBelongsTo && family != "" && slices.Contains(rules, "membership") &&
				g.nodes[e.To] != nil && mapClusterFamily(g.nodes[e.To]) == family {
				if first := members[e.To]; first != 0 {
					join(first, e.From)
				} else {
					members[e.To] = e.From
				}
			}
			continue
		}
		target := familyOf[e.To]
		if !e.Stale && e.Relation == relationMonitors && target != "" && slices.Contains(rules, "monitors:"+target) {
			monitorEdges = append(monitorEdges, e)
		}
		if family != target {
			continue
		}
		// A historic replication relation can still describe the unit if the same container
		// instances have a current connection to the recorded primary's listener.
		if e.Relation == relationDependsOn && instances[e.From] != instances[e.To] &&
			slices.Contains(rules, "replication") && mapEdgeVia(e, "replication") &&
			(!e.Stale || liveSockets[[2]int64{instances[e.From], instances[e.To]}]) {
			join(e.From, e.To)
			replication[instances[e.From]] = true
		}
		if !e.Stale && e.Relation == relationTalksTo && slices.Contains(rules, "peer_port") {
			ports := mapEdgePorts(e)
			for _, p := range defs.ListeningPorts(mapSubtype(g.nodes[e.To])) {
				if p.Use == "peer" && slices.Contains(ports, p.Port) {
					join(e.From, e.To)
					break
				}
			}
		}
	}
	// Resolve monitoring against the units already joined by same-family evidence. A monitoring
	// unit with more than one target cannot identify a single owner.
	monitored := map[int64]int64{}
	for _, e := range monitorEdges {
		from, to := root(e.From), root(e.To)
		if from == to {
			continue
		}
		if previous, exists := monitored[from]; !exists {
			monitored[from] = to
		} else if previous != to {
			monitored[from] = 0
		}
	}
	owners := map[int64]int64{}
	var owner func(int64) int64
	owner = func(id int64) int64 {
		if at, done := owners[id]; done {
			return at
		}
		owners[id] = 0 // An ownership cycle leaves each of its units separate.
		at := id
		if to := monitored[id]; to != 0 {
			at = owner(to)
		}
		owners[id] = at
		return at
	}

	groups, roles := map[int64]int{}, map[int64]string{}
	units := []unit{}
	for _, id := range g.order {
		if parent[id] == 0 {
			continue
		}
		base := root(id)
		at := owner(base)
		if at == 0 {
			at = base
		}
		index, exists := groups[at]
		if !exists {
			index = len(units)
			groups[at] = index
			units = append(units, unit{Key: "unit:" + strconv.FormatInt(id, 10), Family: familyOf[at], Topology: "single"})
		}
		u := &units[index]
		u.Members = append(u.Members, id)
		if instances[id] != id {
			continue
		}
		u.Instances++
		if u.Instances > 1 && u.Topology == "single" {
			u.Topology = "cluster"
		}
		if at != base {
			continue
		}
		if replication[id] {
			u.Topology = "primary_replica"
		} else if u.Topology != "primary_replica" && slices.Contains(families[u.Family].Cluster, "split") {
			if role, _ := defs.RoleDetails(mapSubtype(g.nodes[id])); role != "" {
				if first := roles[at]; first != "" && first != role {
					u.Topology = "split"
				}
				roles[at] = role
			}
		}
	}
	return units
}

// mapInstanceAliases matches repeated reports of one runtime instance before cluster evidence
// is considered. A host-scoped report without a container ID needs a matching host listener
// that explicitly names the container.
func mapInstanceAliases(g *graph, members map[int64]int64) map[int64]int64 {
	type identity struct {
		container, subtype, protocol string
		port                         int
	}
	byContainer := map[identity]int64{}
	hosts := map[int64]map[identity]int64{}
	resolved := map[int64]int64{}
	for _, id := range g.order {
		if members[id] == 0 {
			continue
		}
		n := g.nodes[id]
		socket := instanceSocket(n.row.Attrs, n.row.Key)
		if socket.containerID == "" {
			continue
		}
		key := identity{socket.containerID, mapSubtype(n), socket.protocol, socket.port}
		first := byContainer[key]
		if first == 0 {
			first = id
			byContainer[key] = id
		} else {
			resolved[id] = first
		}
		if !n.stale && socket.scope == discover.ScopeHost {
			if hosts[n.row.OwnerID] == nil {
				hosts[n.row.OwnerID] = map[identity]int64{}
			}
			hosts[n.row.OwnerID][key] = first
		}
	}
	for _, id := range g.order {
		if members[id] == 0 {
			continue
		}
		n := g.nodes[id]
		socket := instanceSocket(n.row.Attrs, n.row.Key)
		host := g.nodes[n.row.OwnerID]
		if socket.containerID != "" || socket.scope != discover.ScopeHost || host == nil || host.stale {
			continue
		}
		listeners, _ := host.row.Attrs["listeners"].([]any)
		address, _ := n.row.Attrs[discover.AttrAddress].(string)
		bind, _, err := net.SplitHostPort(address)
		if err != nil {
			continue
		}
		subtype := mapSubtype(n)
		var candidates []int64
		for _, item := range listeners {
			listener, _ := item.(map[string]any)
			if listener["protocol"] != socket.protocol || listener[discover.AttrSubtype] != subtype ||
				instancePortNumber(listener["port"]) != socket.port || listener["address"] != bind {
				continue
			}
			container, _ := listener["container"].(string)
			target := hosts[n.row.OwnerID][identity{container, subtype, socket.protocol, socket.port}]
			if !slices.Contains(candidates, target) {
				candidates = append(candidates, target)
			}
		}
		if len(candidates) == 1 && candidates[0] != 0 {
			resolved[id] = candidates[0]
		}
	}
	return resolved
}

// A complete, current inventory can retire an old container endpoint from the map. Keep
// stale rows when collection is partial or the owner still reports the container.
func mapRetiredInstance(g *graph, n *gnode, containers map[string]bool) bool {
	containerID := instanceSocket(n.row.Attrs, n.row.Key).containerID
	if !n.stale || n.row.Manual || containerID == "" || containers[containerID] {
		return false
	}
	host := g.nodes[n.row.OwnerID]
	if host == nil || host.stale {
		return false
	}
	inventory, _ := host.row.Attrs[discover.AttrContainers].(map[string]any)
	return inventory["state"] == discover.ContainersCollected && instancePortNumber(inventory["dropped"]) == 0
}

func mapClusterFamily(n *gnode) string {
	if n.kind() == MapKindMiddleware && strings.HasPrefix(n.row.Key, "cluster/") {
		return strings.TrimSuffix(mapSubtype(n), "-cluster")
	}
	return ""
}

func mapEdgeVia(e *gedge, via string) bool {
	return slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
		return (!s.Stale || e.Stale) && (s.Via == via || (s.row != nil && s.row.Detail["via"] == via))
	})
}

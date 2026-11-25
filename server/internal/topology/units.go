package topology

import (
	"slices"
	"strconv"
	"strings"

	"picus/internal/topology/catalog"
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
	Key      string
	Family   string
	Members  []int64 // instance node ids, sorted
	Topology string  // single | primary_replica | cluster | split
}

// buildUnits groups the graph's middleware instances (keep limits them; nil = all) into units.
// Instances whose family declares no Cluster evidence, or with no joining evidence, are single units.
func buildUnits(g *graph, keep keepSet) []unit {
	defs := catalog.Active()
	families := map[string]catalog.Family{}
	for _, family := range defs.Families() {
		families[family.Family] = family
	}
	parent, familyOf := map[int64]int64{}, map[int64]string{}
	for _, id := range g.order {
		n := g.nodes[id]
		if (keep == nil || keep[id]) && n.kind() == MapKindMiddleware && mapClusterFamily(n) == "" {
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
	replication := keepSet{}
	members := map[int64]int64{}
	var monitorEdges []*gedge
	for _, e := range g.edges {
		if e.Stale || parent[e.From] == 0 {
			continue
		}
		family := familyOf[e.From]
		rules := families[family].Cluster
		if parent[e.To] == 0 {
			if e.Relation == relationBelongsTo && family != "" && slices.Contains(rules, "membership") &&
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
		if e.Relation == relationMonitors && target != "" && slices.Contains(rules, "monitors:"+target) {
			monitorEdges = append(monitorEdges, e)
		}
		if family != target {
			continue
		}
		if e.Relation == relationDependsOn && slices.Contains(rules, "replication") && mapEdgeVia(e, "replication") {
			join(e.From, e.To)
			replication[e.From] = true
		}
		if e.Relation == relationTalksTo && slices.Contains(rules, "peer_port") {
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
		if len(u.Members) > 1 && u.Topology == "single" {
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

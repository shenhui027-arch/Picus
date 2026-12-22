package topology

import (
	"maps"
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

// mapServiceUnits keeps the unit's runtime identity and rekeys its traced service aliases.
// Look up all aliases before changing membership so the result is independent of merge order.
func mapServiceUnits(g *graph, components map[string]*MapComponent, keys map[int64]string) map[string]string {
	names := map[string][]string{}
	for _, family := range catalog.Active().Families() {
		if family.Kind == catalog.Middleware {
			names[family.Family] = append([]string{family.Family}, family.Aliases...)
		}
	}
	// Index every way mapServiceInstance or the deployment and system fallbacks
	// can match. Evidence only narrows the search; all candidates still compete.
	units := map[string]*MapComponent{}
	byInstance := map[string][]*MapComponent{}
	byContainer := map[string][]*MapComponent{}
	byAddress := map[string][]*MapComponent{}
	byHost := map[int64][]*MapComponent{}
	byFamily := map[string][]*MapComponent{}
	for _, c := range components {
		if c.Kind != MapKindMiddleware || len(names[c.Family]) == 0 || !slices.ContainsFunc(c.NodeIDs, func(id int64) bool {
			return g.nodes[id].row.Attrs[discover.AttrPeerUnaddressed] != true
		}) {
			continue
		}
		units[c.Key] = c
		byFamily[c.Family] = append(byFamily[c.Family], c)
		for _, id := range c.HostIDs {
			byHost[id] = append(byHost[id], c)
		}
		for _, id := range c.NodeIDs {
			member := g.nodes[id]
			if member.stale || member.row.Attrs[discover.AttrPeerUnaddressed] == true {
				continue
			}
			if instance, _ := member.row.Attrs["service.instance.id"].(string); instance != "" {
				byInstance[instance] = append(byInstance[instance], c)
			}
			if container := instanceSocket(member.row.Attrs, member.row.Key).containerID; container != "" {
				byContainer[container] = append(byContainer[container], c)
			}
			if address, _ := member.row.Attrs[discover.AttrAddress].(string); address != "" {
				byAddress[address] = append(byAddress[address], c)
			}
		}
	}
	if len(units) == 0 {
		return nil
	}
	containers := map[string]map[string]bool{}
	for id, service := range g.placements {
		if container := g.containers[id]; container != nil && !container.stale && keys[service] != "" {
			key := keys[service]
			if containers[key] == nil {
				containers[key] = map[string]bool{}
			}
			containers[key][container.row.Key] = true
		}
	}
	placement := map[string]map[*MapComponent]bool{}
	for _, e := range g.edges {
		if e.Relation != relationRunsOn || e.Stale {
			continue
		}
		key, unit := keys[e.From], units[keys[e.To]]
		if key == "" || unit == nil {
			continue
		}
		if placement[key] == nil {
			placement[key] = map[*MapComponent]bool{}
		}
		placement[key][unit] = true
	}
	aliases := map[string]string{}
	for _, service := range components {
		if service.Kind != MapKindService {
			continue
		}
		placed := placement[service.Key]
		possible := make(map[*MapComponent]bool, len(placed))
		maps.Copy(possible, placed)
		add := func(units []*MapComponent) {
			for _, unit := range units {
				possible[unit] = true
			}
		}
		serviceContainers := containers[service.Key]
		for _, id := range service.NodeIDs {
			row := g.nodes[id].row
			instance, _ := row.Attrs["service.instance.id"].(string)
			address, _ := row.Attrs[discover.AttrAddress].(string)
			add(byInstance[instance])
			add(byContainer[instanceSocket(row.Attrs, row.Key).containerID])
			add(byAddress[address])
		}
		for container := range serviceContainers {
			add(byContainer[container])
		}
		for _, id := range service.HostIDs {
			add(byHost[id])
		}
		serviceName := strings.TrimSpace(service.Name)
		matchesName := func(name string) bool {
			return strings.EqualFold(serviceName, strings.TrimSpace(name))
		}
		if len(service.HostIDs) == 0 {
			for family, members := range byFamily {
				if slices.ContainsFunc(names[family], matchesName) {
					add(members)
				}
			}
		}
		var runtime, colocated, onPath []string
		for unit := range possible {
			named := slices.ContainsFunc(names[unit.Family], matchesName)
			sameHost := slices.ContainsFunc(service.HostIDs, func(id int64) bool { return slices.Contains(unit.HostIDs, id) })
			exact, local := placed[unit], false
			for _, serviceID := range service.NodeIDs {
				src := g.nodes[serviceID].row
				for _, memberID := range unit.NodeIDs {
					member := g.nodes[memberID]
					if member.stale || member.row.Attrs[discover.AttrPeerUnaddressed] == true {
						continue
					}
					identity, scoped := mapServiceInstance(src, member.row, serviceContainers, sameHost, named)
					exact, local = exact || identity, local || scoped
				}
			}
			switch {
			case exact:
				runtime = append(runtime, unit.Key)
			case local:
				colocated = append(colocated, unit.Key)
			case named && (sameHost || len(service.HostIDs) == 0) &&
				slices.ContainsFunc(service.SystemIDs, func(id string) bool { return slices.Contains(unit.SystemIDs, id) }):
				onPath = append(onPath, unit.Key)
			}
		}
		candidates := runtime
		if len(candidates) == 0 {
			candidates = colocated
		}
		if len(candidates) == 0 {
			candidates = onPath
		}
		if len(candidates) == 1 {
			aliases[service.Key] = candidates[0]
		}
	}
	for _, key := range slices.Sorted(maps.Keys(aliases)) {
		src, unit := components[key], components[aliases[key]]
		unit.SystemIDs = append(unit.SystemIDs, src.SystemIDs...)
		for _, id := range src.NodeIDs {
			keys[id] = unit.Key
		}
		delete(components, key)
	}
	return aliases
}

func mapServiceInstance(service, member *nodeRow, containers map[string]bool, sameHost, named bool) (exact, local bool) {
	instance, _ := service.Attrs["service.instance.id"].(string)
	other, _ := member.Attrs["service.instance.id"].(string)
	if instance != "" && other != "" {
		return instance == other, false
	}
	source, target := instanceSocket(service.Attrs, service.Key), instanceSocket(member.Attrs, member.Key)
	if source.port > 0 && !instanceHasPort(member, source.port) ||
		source.protocol != "" && target.protocol != "" && source.protocol != target.protocol {
		return false, false
	}
	if source.containerID != "" || len(containers) > 0 {
		return target.containerID != "" && (source.containerID == target.containerID || containers[target.containerID]), false
	}
	process, _ := service.Attrs[discover.AttrProcess].(string)
	memberProcess, _ := member.Attrs[discover.AttrProcess].(string)
	sameProcess := process != "" && strings.EqualFold(process, memberProcess)
	address, _ := service.Attrs[discover.AttrAddress].(string)
	memberAddress, _ := member.Attrs[discover.AttrAddress].(string)
	if socket, err := netip.ParseAddrPort(address); err == nil && !socket.Addr().IsUnspecified() && address == memberAddress {
		return true, false
	}
	hostPort := source.port > 0 && target.scope == discover.ScopeHost
	return false, sameHost && (sameProcess || (named && (process == "" || memberProcess == "")) || hostPort)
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

func completeContainerInventory(host *gnode) bool {
	if host == nil || host.stale {
		return false
	}
	inventory, _ := host.row.Attrs[discover.AttrContainers].(map[string]any)
	dropped := inventory["dropped"]
	return inventory["state"] == discover.ContainersCollected && (dropped == 0 || dropped == float64(0))
}

// A complete, current inventory can retire an old container endpoint from the map. Keep
// stale rows when collection is partial or the owner still reports the container.
func mapRetiredInstance(g *graph, n *gnode, containers map[string]bool) bool {
	containerID := instanceSocket(n.row.Attrs, n.row.Key).containerID
	return n.stale && !n.row.Manual && containerID != "" && !containers[containerID] && completeContainerInventory(g.nodes[n.row.OwnerID])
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

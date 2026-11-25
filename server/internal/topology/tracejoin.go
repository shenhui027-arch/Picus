package topology

import (
	"net/netip"
	"slices"
	"strings"
	"time"

	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// A traceJoin redirects a middleware node to the instance or service that represents it.
type traceJoin struct {
	into    int64
	proxy   bool // The peer was reached through a proxy.
	service bool // The surviving node is a service.
	address bool // The peer was resolved using a host address.
}

// freshEdge requires a recent Edge sighting because other sources can retain an old instance.
func freshEdge(n *nodeRow, cutoff time.Time) bool {
	return slices.ContainsFunc(n.Sources, func(s sourceSeen) bool {
		return s.Source == string(discover.SourceEdge) && !s.LastSeen.Before(cutoff)
	})
}

// traceJoins resolves trace-only peers from their recorded endpoints and current Edge evidence.
// A new address join requires a unique host and a fresh, reachable listener. An existing join
// survives until a fresh report from its host drops the address and a new target is available.
// A single-label peer can match a fresh instance in the caller's own host and network scope.
func traceJoins(snap snapshot, staleAfter func(source string) time.Duration) map[int64]traceJoin {
	components := catalog.Active()
	cutoff := snap.now.Add(-staleAfter(string(discover.SourceEdge)))
	hosts := map[int64]*nodeRow{}
	services := map[int64]bool{}
	for i := range snap.nodes {
		n := &snap.nodes[i]
		switch discover.Kind(n.Kind) {
		case discover.KindHost:
			hosts[n.ID] = n
		case discover.KindService:
			services[n.ID] = true
		}
	}
	type alias struct{ kind, value string }
	hostsBy := map[alias][]int64{}
	for _, row := range snap.aliases {
		if hosts[row.NodeID] != nil {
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
	listening := map[socket][]*nodeRow{}
	middleware := map[int64]*nodeRow{}
	type containerKey struct {
		host int64
		key  string
	}
	instances := map[containerKey][]*nodeRow{}
	containers := map[int64]*nodeRow{}
	byName := map[string][]*nodeRow{}
	networks := map[int64][]string{}
	for i := range snap.nodes {
		n := &snap.nodes[i]
		if n.Kind == string(discover.KindMiddleware) {
			middleware[n.ID] = n
		}
		if hosts[n.OwnerID] == nil {
			continue
		}
		fresh := freshEdge(n, cutoff)
		switch discover.Kind(n.Kind) {
		case discover.KindContainer:
			aliases, names := containerNetworkNames(n.Attrs)
			containers[n.ID], networks[n.ID] = n, names
			if fresh {
				aliases = append(aliases, strings.ToLower(n.Name))
				slices.Sort(aliases)
				for _, name := range slices.Compact(aliases) {
					byName[name] = append(byName[name], n)
				}
			}
			continue
		case discover.KindMiddleware:
			if !fresh {
				continue
			}
			if id := instanceSocket(n.Attrs, n.Key).containerID; id != "" {
				key := containerKey{n.OwnerID, id}
				instances[key] = append(instances[key], n)
			}
		default:
			continue
		}
		endpoint := instanceSocket(n.Attrs, n.Key)
		if endpoint.protocol != "tcp" || endpoint.scope != discover.ScopeHost {
			continue
		}
		for _, port := range endpoint.reachablePorts(n.Attrs) {
			key := socket{n.OwnerID, port}
			listening[key] = append(listening[key], n)
		}
	}

	callers := map[int64][]int64{}
	placements := map[int64][]*nodeRow{}
	for _, edge := range snap.edges {
		if !services[edge.From] {
			continue
		}
		switch edge.Relation {
		case relationCalls, relationDependsOn:
			callers[edge.To] = append(callers[edge.To], edge.From)
		case relationRunsOn:
			if ct := containers[edge.To]; ct != nil {
				placements[edge.From] = append(placements[edge.From], ct)
			}
		}
	}

	joins := map[int64]traceJoin{}
	for i := range snap.nodes {
		n := &snap.nodes[i]
		if n.OwnerID != 0 {
			continue
		}
		unaddressed, traced := n.Attrs[discover.AttrPeerUnaddressed].(bool)
		subtype, _ := n.Attrs[discover.AttrSubtype].(string)
		switch discover.Kind(n.Kind) {
		case discover.KindMiddleware:
			if !traced {
				continue
			}
		case discover.KindExternal:
			// Older trace observations stored the external name without peer attributes.
			if !traced && slices.ContainsFunc(n.Sources, func(s sourceSeen) bool {
				return s.Source == string(discover.SourceTraces)
			}) {
				subtype = components.ComponentFamily(strings.ToLower(n.Name))
				unaddressed = subtype != ""
			}
			if !unaddressed {
				continue
			}
		default:
			continue
		}
		family := discover.SubtypeFamily(subtype)
		endpoints := peerEndpoints(n.Attrs)
		if unaddressed {
			endpoints = []PeerEndpoint{{Address: n.Name}}
		}
		if len(endpoints) == 1 {
			endpoint := endpoints[0]
			if name := containerPeerName(endpoint.Address); name != "" {
				callerNetworks := map[int64][]string{}
				for _, service := range callers[n.ID] {
					for _, ct := range placements[service] {
						callerNetworks[ct.OwnerID] = append(callerNetworks[ct.OwnerID], networks[ct.ID]...)
					}
				}
				// Single-label DNS only has meaning from a caller on the same host and network.
				if len(callerNetworks) != 1 {
					continue
				}
				var matches []int64
				for _, ct := range byName[name] {
					callerNames, sameHost := callerNetworks[ct.OwnerID]
					names := networks[ct.ID]
					if !sameHost || len(callerNames) > 0 && len(names) > 0 && !slices.ContainsFunc(names, func(name string) bool {
						return slices.Contains(callerNames, name)
					}) {
						continue
					}
					for _, candidate := range instances[containerKey{ct.OwnerID, ct.Key}] {
						subtype, _ := candidate.Attrs[discover.AttrSubtype].(string)
						if discover.SubtypeFamily(subtype) == family &&
							(endpoint.Port <= 0 || instanceHasPort(candidate, endpoint.Port)) {
							matches = append(matches, candidate.ID)
						}
					}
				}
				if len(matches) == 1 {
					joins[n.ID] = traceJoin{into: matches[0]}
				}
				continue
			}
		}
		if unaddressed {
			continue
		}
		var target socket
		var peers []netip.Addr // A hostname does not identify which address the call reached.
		addressed, resolves := len(endpoints) > 0, true
		for _, endpoint := range endpoints {
			kind, address, ok := peerAlias(endpoint.Address)
			if !ok || endpoint.Port <= 0 {
				addressed = false
				break
			}
			if ip, err := netip.ParseAddr(address); err == nil {
				peers = append(peers, ip)
			}
			hostIDs := hostsBy[alias{kind, address}]
			if len(hostIDs) != 1 {
				resolves = false
				continue
			}
			peer := socket{hostIDs[0], endpoint.Port}
			if target != (socket{}) && target != peer {
				resolves = false
			}
			target = peer
		}
		if !addressed {
			continue
		}

		var current traceJoin
		if host := hosts[target.host]; resolves && host != nil && freshEdge(host, cutoff) {
			var matches, proxies []int64
			hasFamily := false
			for _, candidate := range listening[target] {
				subtype, _ := candidate.Attrs[discover.AttrSubtype].(string)
				switch {
				case discover.SubtypeFamily(subtype) == family:
					hasFamily = true
					if reachable(host, target.port, subtype, peers) {
						matches = append(matches, candidate.ID)
					}
				case components.HasTrait(subtype, catalog.TraitProxy):
					if reachable(host, target.port, subtype, peers) {
						proxies = append(proxies, candidate.ID)
					}
				}
			}
			switch {
			case len(matches) == 1:
				current = traceJoin{into: matches[0]}
			case !hasFamily && len(proxies) == 1:
				current = traceJoin{into: proxies[0], proxy: true}
			}
		}

		if previous := snap.prevJoins[n.ID]; previous.into != current.into {
			if instance := middleware[previous.into]; instance != nil {
				host := hosts[instance.OwnerID]
				// Wait for the last holder to report that it released the address. The alias
				// may already have moved during split brain or after an out-of-order report.
				if current.into == 0 || host == nil || !freshEdge(host, cutoff) || reportsPeerIP(host, peers) {
					current = previous
				}
			}
		}
		if current.into != 0 {
			current.address = true
			joins[n.ID] = current
		}
	}
	return joins
}

func reportsPeerIP(host *nodeRow, peers []netip.Addr) bool {
	ips, _ := host.Attrs[discover.AttrIPs].([]any)
	return slices.ContainsFunc(ips, func(item any) bool {
		address, _ := item.(string)
		ip, err := netip.ParseAddr(address)
		return err == nil && slices.Contains(peers, ip.Unmap())
	})
}

// containerJoins merges an entry process into the service placed on its container when that
// placement is current and names exactly one service. Stateful middleware keeps its own identity.
// The second result maps placement targets to their sole service, with zero for ambiguous targets.
func containerJoins(snap snapshot, staleAfter func(source string) time.Duration) (map[int64]traceJoin, map[int64]int64) {
	components := catalog.Active()
	type containerKey struct {
		host int64
		key  string
	}
	containers := map[containerKey]int64{}
	services := map[int64]bool{}
	for _, n := range snap.nodes {
		switch discover.Kind(n.Kind) {
		case discover.KindContainer:
			containers[containerKey{n.OwnerID, n.Key}] = n.ID
		case discover.KindService:
			services[n.ID] = true
		}
	}
	placed := map[int64]int64{}
	for _, e := range snap.edges {
		if e.Relation != relationRunsOn || !services[e.From] ||
			e.Source != string(discover.SourceManual) && e.LastSeen.Before(snap.now.Add(-staleAfter(e.Source))) {
			continue
		}
		switch e.Detail["via"] {
		case "otel", "declared", "trace", "container_name":
			if service, seen := placed[e.To]; !seen {
				placed[e.To] = e.From
			} else if service != e.From {
				placed[e.To] = 0
			}
		}
	}

	joins := map[int64]traceJoin{}
	cutoff := snap.now.Add(-staleAfter(string(discover.SourceEdge)))
	for i := range snap.nodes {
		n := &snap.nodes[i]
		if n.Kind != string(discover.KindMiddleware) || n.OwnerID == 0 || !freshEdge(n, cutoff) {
			continue
		}
		subtype, _ := n.Attrs[discover.AttrSubtype].(string)
		container, _ := n.Attrs[discover.AttrContainerID].(string)
		if container == "" || !components.HasTrait(subtype, catalog.TraitServiceEntry) {
			continue
		}
		if service := placed[containers[containerKey{n.OwnerID, container}]]; service != 0 {
			joins[n.ID] = traceJoin{into: service, service: true}
		}
	}
	return joins, placed
}

// containerPeerName accepts a whole single-label name. A cluster DNS label is scoped by its
// namespace and suffix, so stripping either could send the call to a different container.
func containerPeerName(address string) string {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), ".")
	if name == "" || name == "localhost" || name == "localhost6" || strings.ContainsAny(name, ".:/[] \t\r\n") {
		return ""
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return ""
	}
	return name
}

func containerNetworkNames(attrs map[string]any) (aliases, names []string) {
	networks, _ := attrs[discover.AttrNetworks].([]any)
	for _, item := range networks {
		network, _ := item.(map[string]any)
		if name, _ := network["name"].(string); name != "" {
			names = append(names, name)
		}
		values, _ := network["aliases"].([]any)
		for _, value := range values {
			if alias, _ := value.(string); alias != "" {
				aliases = append(aliases, alias)
			}
		}
	}
	return aliases, names
}

func instanceHasPort(n *nodeRow, port int) bool {
	ports := instancePorts(n.Attrs, discover.AttrContainerPorts)
	if len(ports) == 0 {
		ports = instanceSocket(n.Attrs, n.Key).reachablePorts(n.Attrs)
	}
	return slices.Contains(ports, port)
}

// reachable checks whether the host reports a matching TCP middleware listener bound to
// every address or to an address the peer was called at.
func reachable(host *nodeRow, port int, subtype string, peers []netip.Addr) bool {
	list, _ := host.Attrs["listeners"].([]any)
	for _, item := range list {
		l, _ := item.(map[string]any)
		if l[discover.AttrRole] != discover.RoleMiddleware || l[discover.AttrSubtype] != subtype || l["protocol"] != "tcp" || int(attrInt(l, "port")) != port {
			continue
		}
		address, _ := l["address"].(string)
		ip, err := netip.ParseAddr(strings.Trim(address, "[]"))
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

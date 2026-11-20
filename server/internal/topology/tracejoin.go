package topology

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/topology/discover"
)

// A traceJoin redirects a middleware node to the instance or service that represents it.
type traceJoin struct {
	into    int64
	proxy   bool // The peer was reached through a proxy.
	service bool // The surviving node is a service.
}

// proxySubtypes are the middleware that pass calls on to others: a call to one of their ports is a call through them.
var proxySubtypes = []string{"haproxy", "nginx", "envoy", "traefik", "pgbouncer"}

// freshEdge requires a recent Edge sighting because other sources can retain an old instance.
func freshEdge(n *nodeRow, cutoff time.Time) bool {
	return slices.ContainsFunc(n.Sources, func(s sourceSeen) bool {
		return s.Source == string(discover.SourceEdge) && !s.LastSeen.Before(cutoff)
	})
}

// traceJoins resolves trace-only peers from their recorded endpoints and current Edge evidence.
// A host address must resolve uniquely and have a fresh, reachable listener. The peer's own
// staleness does not change the address it called, and a VIP follows its current alias owner.
// Single-label peers can instead match a fresh container and an instance of the same family.
func traceJoins(snap snapshot, staleAfter func(source string) time.Duration) map[int64]traceJoin {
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
			if id, _ := n.Attrs[discover.AttrContainerID].(string); id != "" {
				key := containerKey{n.OwnerID, id}
				instances[key] = append(instances[key], n)
			}
		default:
			continue
		}
		protocol, raw, _ := strings.Cut(n.Key, "/")
		raw, _, _ = strings.Cut(raw, "/")
		port, err := strconv.Atoi(raw)
		if err != nil || protocol != "tcp" {
			continue
		}
		ports := []int{port}
		if list, ok := n.Attrs[discover.AttrListenPorts].([]any); ok {
			for _, v := range list {
				p, _ := v.(float64)
				if !slices.Contains(ports, int(p)) {
					ports = append(ports, int(p))
				}
			}
		}
		for _, port := range ports {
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
		unaddressed, traced := n.Attrs[discover.AttrPeerUnaddressed].(bool)
		if n.Kind != string(discover.KindMiddleware) || n.OwnerID != 0 || !traced {
			continue
		}
		subtype, _ := n.Attrs[discover.AttrSubtype].(string)
		family := discover.SubtypeFamily(subtype)
		endpoints := peerEndpoints(n.Attrs)
		if unaddressed {
			endpoints = []PeerEndpoint{{Address: n.Name}}
		}
		if len(endpoints) == 1 {
			endpoint := endpoints[0]
			if name := containerPeerName(endpoint.Address); name != "" {
				matches := map[int64]*nodeRow{}
				for _, ct := range byName[name] {
					for _, candidate := range instances[containerKey{ct.OwnerID, ct.Key}] {
						subtype, _ := candidate.Attrs[discover.AttrSubtype].(string)
						if discover.SubtypeFamily(subtype) == family &&
							(endpoint.Port <= 0 || instanceHasPort(candidate, endpoint.Port)) {
							matches[candidate.ID] = ct
						}
					}
				}
				if len(matches) > 1 {
					// Container names and network names can repeat on other hosts.
					callerNetworks := map[int64][]string{}
					for _, service := range callers[n.ID] {
						for _, ct := range placements[service] {
							callerNetworks[ct.OwnerID] = append(callerNetworks[ct.OwnerID], networks[ct.ID]...)
						}
					}
					for id, ct := range matches {
						names, sameHost := callerNetworks[ct.OwnerID]
						if !sameHost || len(names) > 0 && !slices.ContainsFunc(networks[ct.ID], func(name string) bool {
							return slices.Contains(names, name)
						}) {
							delete(matches, id)
						}
					}
				}
				if len(matches) == 1 {
					for id := range matches {
						joins[n.ID] = traceJoin{into: id}
					}
				}
				continue
			}
		}
		if unaddressed {
			continue
		}
		var target socket
		var peers []netip.Addr // the IPs called; a name says nothing about which address it reached
		for _, endpoint := range endpoints {
			kind, address, ok := peerAlias(endpoint.Address)
			hostIDs := hostsBy[alias{kind, address}]
			if !ok || endpoint.Port <= 0 || len(hostIDs) != 1 {
				target = socket{}
				break
			}
			peer := socket{hostIDs[0], endpoint.Port}
			if target != (socket{}) && target != peer {
				target = socket{}
				break
			}
			target = peer
			if ip, err := netip.ParseAddr(address); err == nil {
				peers = append(peers, ip)
			}
		}
		if target == (socket{}) {
			continue
		}
		var matches, proxies []int64
		hasFamily := false
		for _, candidate := range listening[target] {
			subtype, _ := candidate.Attrs[discover.AttrSubtype].(string)
			switch {
			case discover.SubtypeFamily(subtype) == family:
				hasFamily = true
				if reachable(hosts[target.host], target.port, subtype, peers) {
					matches = append(matches, candidate.ID)
				}
			case slices.Contains(proxySubtypes, subtype):
				if reachable(hosts[target.host], target.port, subtype, peers) {
					proxies = append(proxies, candidate.ID)
				}
			}
		}
		switch {
		case len(matches) == 1:
			joins[n.ID] = traceJoin{into: matches[0]}
		case !hasFamily && len(proxies) == 1:
			joins[n.ID] = traceJoin{into: proxies[0], proxy: true}
		}
	}
	return joins
}

// containerJoins merges an entry process into the service placed on its container when that
// placement is current and names exactly one service. Stateful middleware keeps its own identity.
func containerJoins(snap snapshot, staleAfter func(source string) time.Duration) map[int64]traceJoin {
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
	placed := map[int64][]int64{}
	for _, e := range snap.edges {
		if e.Relation != relationRunsOn || !services[e.From] ||
			e.Source != string(discover.SourceManual) && e.LastSeen.Before(snap.now.Add(-staleAfter(e.Source))) {
			continue
		}
		switch e.Detail["via"] {
		case "otel", "declared", "trace", "container_name":
			if !slices.Contains(placed[e.To], e.From) {
				placed[e.To] = append(placed[e.To], e.From)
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
		if container == "" || subtype != "apache" && !slices.Contains(proxySubtypes, subtype) {
			continue
		}
		if matches := placed[containers[containerKey{n.OwnerID, container}]]; len(matches) == 1 {
			joins[n.ID] = traceJoin{into: matches[0], service: true}
		}
	}
	return joins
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
	for _, key := range [...]string{discover.AttrContainerPorts, discover.AttrListenPorts} {
		ports, _ := n.Attrs[key].([]any)
		if slices.Contains(ports, any(float64(port))) {
			return true
		}
	}
	return false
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

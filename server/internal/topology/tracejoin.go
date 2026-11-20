package topology

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/topology/discover"
)

// traceJoin is the Edge-found instance a middleware node known only from traces is part of.
type traceJoin struct {
	into  int64 // the instance
	proxy bool  // the instance is a proxy in front of the peer (via=proxy), not the peer itself
}

// proxySubtypes are the middleware that pass calls on to others: a call to one of their ports is a call through them.
var proxySubtypes = []string{"haproxy", "nginx", "envoy", "traefik", "pgbouncer"}

// subtypeFamily maps a subtype to the family calls name it by: Redis forks speak one protocol and
// a client reports any of them as redis.
func subtypeFamily(subtype string) string {
	switch subtype {
	case "redis", "valkey", "keydb":
		return "redis"
	default:
		return subtype
	}
}

// traceJoins matches a fresh trace-only middleware peer to a unique fresh listener on a host.
// All of the peer's endpoints must identify the same host and port. A listener of the peer's
// family takes precedence. When that family is absent, a unique reachable proxy can stand in.
func traceJoins(snap snapshot, staleAfter func(source string) time.Duration) map[int64]traceJoin {
	fresh := func(n *nodeRow) bool {
		if n.Manual {
			return true
		}
		for _, s := range n.Sources {
			if s.Source == string(discover.SourceManual) || !s.LastSeen.Before(snap.now.Add(-staleAfter(s.Source))) {
				return true
			}
		}
		return false
	}
	hosts := map[int64]*nodeRow{}
	for i := range snap.nodes {
		n := &snap.nodes[i]
		if n.Kind == string(discover.KindHost) {
			hosts[n.ID] = n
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
	for i := range snap.nodes {
		n := &snap.nodes[i]
		if n.Kind != string(discover.KindMiddleware) || hosts[n.OwnerID] == nil || !fresh(n) {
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

	joins := map[int64]traceJoin{}
	for i := range snap.nodes {
		n := &snap.nodes[i]
		// A stale peer's last reported endpoints no longer say where it is.
		if n.Kind != string(discover.KindMiddleware) || n.OwnerID != 0 || n.Attrs[discover.AttrPeerUnaddressed] != false || !fresh(n) {
			continue
		}
		var target socket
		var peers []netip.Addr // the IPs called; a name says nothing about which address it reached
		for _, endpoint := range peerEndpoints(n.Attrs) {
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
		subtype, _ := n.Attrs[discover.AttrSubtype].(string)
		family := subtypeFamily(subtype)
		var matches, proxies []int64
		hasFamily := false
		for _, candidate := range listening[target] {
			subtype, _ := candidate.Attrs[discover.AttrSubtype].(string)
			switch {
			case subtypeFamily(subtype) == family:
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

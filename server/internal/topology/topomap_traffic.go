package topology

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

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
		if host.row.Attrs[discover.AttrListenersMissing] == true || host.row.Attrs[discover.AttrListenersTruncated] == true ||
			host.row.Attrs[discover.AttrListenersIncomplete] == true ||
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
				link.Status = failureLevel(ratio, statusOK)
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

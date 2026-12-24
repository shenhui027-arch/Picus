package discover

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
	"picus/internal/topology/catalog"
)

// Conn is one outbound connection as FromConnections reads it. An empty Scope is the host namespace.
type Conn struct {
	PID        int32
	Process    string
	RemoteAddr string
	RemotePort uint16
	Count      int
	LocalAddr  string // the local address; "" when not reported
	Scope      string // edgeproto.Connection.NetScope: "" for the host's network namespace, else "netns:<inode>"
	Container  string // full id of the process's container, in its own network namespace (Scope) or the host's
	Local      bool   // both ends are in this scope of this machine (loopback, or an address talking to itself)
}

// HostLinks is what one Edge reported this round, for linking instances across machines.
type HostLinks struct {
	Host  ManagedHost
	Seen  edgeproto.HostObservation
	Conns []Conn
}

// ConnsOf returns outbound connections. Inbound ones do not identify the process that initiated
// the connection.
func ConnsOf(seen edgeproto.HostObservation) []Conn {
	var conns []Conn
	for _, c := range seen.Connections {
		if c.Inbound {
			continue
		}
		conns = append(conns, Conn{PID: c.PID, Process: c.Process, RemoteAddr: c.RemoteAddr, RemotePort: c.RemotePort, Count: c.Count,
			LocalAddr: c.LocalAddr, Scope: c.NetScope, Container: c.Container, Local: c.Local})
	}
	return conns
}

// FromConnections links the instances the Edges of one round see talking to each other.
//
// A connection made in the host's network namespace is matched by destination: its remote address to a
// machine (VIP aliases included), its port to a listener or a published container port there.
// One made inside a container's own network namespace (Conn.Scope) is matched by
// address only where the address is known to reach that target:
//
//   - Local: the listeners of the same scope on the same machine;
//   - an address of another container of the same machine that shares a network with the source
//     container (same ContainerNetwork.Name, both with a NetScope): that container's scope;
//   - a pod address (NetworkMode "pod") from a pod: the one scope that address belongs to among
//     all machines of the round; an address two pods report is ambiguous;
//   - otherwise a machine's address, as above (a container reaching another machine or a VIP).
//   - a ClusterIP and Service port in the source machine's cluster: the sole selected workload,
//     or the Service with its possible backends when several workloads match.
//
// Bridge addresses repeat across machines (172.17.0.2 is on every Docker host), so a container
// address is never looked up on another machine. The source is the middleware instance holding
// the connection, else its container, else a process node.
func FromConnections(hosts []HostLinks, clusters ...Cluster) Observation {
	b := newBuilder(SourceEdge, "links")
	idx := indexConnections(hosts, clusters)
	addCandidate := func(from, to Node, relation Relation, count int) {
		if from.Ref == to.Ref {
			return
		}
		if e := b.edges[edgeID{from.Ref, to.Ref, relation}]; e != nil {
			if !e.Traffic {
				e.Detail["count"] = e.Detail["count"].(int) + count
			}
			return
		}
		b.node(from)
		b.node(to)
		b.edge(from.Ref, to.Ref, relation, map[string]any{"via": "kube", EdgeCandidate: true, "count": count})
	}
	ambiguous := 0
	for i, h := range hosts {
		local := &idx.tables[i]
	nextConnection:
		for _, c := range h.Conns {
			if c.PID <= 0 || c.Process == "" || c.Process == "picus-edge" {
				continue
			}
			remote, ok := parseIP(c.RemoteAddr)
			if !ok {
				continue
			}
			peer := i
			scope := ""
			switch {
			case c.Scope != "" && c.Local:
				scope = c.Scope
			case c.Scope != "":
				if candidates := local.containerIPs[remote]; len(candidates) > 0 {
					var sourceNetworks []edgeproto.ContainerNetwork
					for _, source := range h.Seen.Containers {
						if source.ID == c.Container && source.NetScope != "" {
							sourceNetworks = source.Networks
							break
						}
					}
					for _, candidate := range candidates {
						shared := slices.ContainsFunc(sourceNetworks, func(network edgeproto.ContainerNetwork) bool {
							return slices.Contains(candidate.networks, network.Name)
						})
						if !shared {
							continue
						}
						if scope != "" {
							ambiguous++
							continue nextConnection
						}
						scope = candidate.scope
					}
				}
				if scope == "" && local.pod[c.Container] {
					if pod, found := idx.podIPs[remote]; found {
						if pod.host < 0 {
							ambiguous++
							continue
						}
						peer, scope = pod.host, pod.scope
					}
				}
			}
			endpoint := netip.AddrPortFrom(remote, c.RemotePort)
			var targets []Node
			var service Node
			if scope == "" && !c.Local {
				peer, ok = idx.byIP[remote]
				if !ok {
					match := idx.workloadsByEndpoint[idx.hostClusters[i]][endpoint]
					targets, service = match.workloads, match.service
					if len(targets) == 0 {
						continue
					}
					peer = -1
				} else if peer < 0 {
					ambiguous++
					continue
				}
			}
			if peer >= 0 {
				listeners := idx.tables[peer].listeners
				if scope != "" {
					listeners = idx.tables[peer].scoped[scope]
				}
				var to Node
				for _, addr := range [...]netip.Addr{remote, {}} {
					for _, n := range listeners[netip.AddrPortFrom(addr, c.RemotePort)] {
						if to.Ref != "" && to.Ref != n.Ref {
							ambiguous++
							continue nextConnection
						}
						to = n
					}
				}
				if to.Ref == "" {
					continue
				}
				to = idx.normalizePodTarget(to, remote, peer, scope, c, local)
				targets = []Node{to}
			}

			pid := "/" + strconv.FormatInt(int64(c.PID), 10)
			from := local.instances[c.Container+pid]
			if from.Ref == "" && c.Scope == "" {
				from = local.instances[pid]
			}
			collector := local.collectors[c.Container+pid] || CollectorProcess(c.Process, local.images[c.Container])
			if from.Ref == "" && c.Container != "" {
				from = local.containers[c.Container]
			}
			from = local.normalizePodSource(from, c)
			if from.Ref == "" {
				from = processNode(local.host, c.Process, collector)
			}
			relation := TalksTo
			if collector {
				relation = Monitors
			}
			if len(targets) > 1 {
				if service.Ref == "" {
					b.node(local.host)
					for j, to := range targets {
						count := 0
						if j == 0 {
							count = c.Count
						}
						addCandidate(from, to, relation, count)
					}
					continue
				}
				for _, to := range targets {
					addCandidate(service, to, TalksTo, 0)
				}
				targets = []Node{service}
			}
			port := int(c.RemotePort)
			for _, to := range targets {
				if from.Ref == to.Ref {
					continue
				}
				e := b.edges[edgeID{from.Ref, to.Ref, relation}]
				if e != nil && e.Traffic {
					e.Detail["count"] = e.Detail["count"].(int) + c.Count
					ports := e.Detail["ports"].([]int)
					if !slices.Contains(ports, port) {
						e.Detail["ports"] = append(ports, port)
					}
					remotes := e.Detail[EdgeTCPRemotes].([]string)
					if !slices.Contains(remotes, endpoint.String()) {
						e.Detail[EdgeTCPRemotes] = append(remotes, endpoint.String())
					}
				} else {
					b.node(local.host)
					if peer >= 0 {
						b.node(idx.tables[peer].host)
					}
					b.node(from)
					b.node(to)
					detail := map[string]any{
						"via": "tcp", "port": port, "ports": []int{port}, "process": c.Process, "count": c.Count,
						EdgeTCPRemotes: []string{endpoint.String()},
					}
					if e == nil {
						e = b.edge(from.Ref, to.Ref, relation, detail)
					} else {
						e.Detail = detail
					}
					e.Traffic = true
				}
				// The source socket alone cannot tell us the IP the listener sees after NAT.
				if ip, ok := parseIP(c.LocalAddr); peer >= 0 && scope == edgeproto.NetScopeHost && ok && idx.tables[peer].accepted[acceptedSocket{endpoint, ip}] {
					key := netip.AddrPortFrom(ip, c.RemotePort).String()
					peers, _ := e.Detail[EdgeTCPServerPeers].([]string)
					if !slices.Contains(peers, key) {
						e.Detail[EdgeTCPServerPeers] = append(peers, key)
					}
				}
			}
		}
	}
	if ambiguous > 0 {
		b.note("links_ambiguous", map[string]any{"count": ambiguous})
	}
	return b.finish()
}

func processNode(host Node, process string, collector bool) Node {
	attrs := map[string]any{AttrProcess: process}
	if collector {
		attrs[AttrRole] = RoleCollector
	}
	return Node{Ref: "proc:" + strings.TrimPrefix(host.Ref, "host:") + ":" + process, Kind: KindProcess,
		Owner: host.Ref, Key: "proc/" + process, Name: process + "@" + host.Name, Attrs: attrs}
}

type containerAddr struct {
	scope    string
	networks []string
}

type acceptedSocket struct {
	local netip.AddrPort
	peer  netip.Addr
}

type connectionTable struct {
	host               Node
	containers         map[string]Node
	images             map[string]string
	instances          map[string]Node // by container id and PID, empty node when several instances match
	collectors         map[string]bool
	listeners          map[netip.AddrPort][]Node // a zero address matches any address on that port
	scoped             map[string]map[netip.AddrPort][]Node
	containerIPs       map[netip.Addr][]containerAddr
	pod                map[string]bool
	podWorkloads       map[string]Node // by network namespace
	containerWorkloads map[string]Node // by container ID
	accepted           map[acceptedSocket]bool
}

type endpointTargets struct {
	service   Node
	workloads []Node
}

type podID struct{ namespace, name string }

type podScope struct {
	host  int
	scope string
}

type connectionIndex struct {
	tables              []connectionTable
	byIP                map[netip.Addr]int
	podIPs              map[netip.Addr]podScope
	hostClusters        []int64
	workloadsByEndpoint map[int64]map[netip.AddrPort]endpointTargets
}

func indexConnections(hosts []HostLinks, clusters []Cluster) connectionIndex {
	tables := make([]connectionTable, len(hosts))
	byIP := map[netip.Addr]int{} // -1 denotes an address shared by at least two hosts
	podIPs := map[netip.Addr]podScope{}
	clusterByIP := make(map[netip.Addr]int64)
	workloadsByEndpoint := make(map[int64]map[netip.AddrPort]endpointTargets)
	workloadsByPod := make(map[int64]map[podID]Node)
	for _, cluster := range clusters {
		endpoints := make(map[netip.AddrPort]endpointTargets)
		workloadsByEndpoint[cluster.ID] = endpoints
		for _, machine := range cluster.Nodes {
			for _, address := range machine.InternalIPs {
				if ip, ok := parseIP(address); ok {
					if prior, seen := clusterByIP[ip]; seen && prior != cluster.ID {
						clusterByIP[ip] = 0
					} else {
						clusterByIP[ip] = cluster.ID
					}
				}
			}
		}
		for _, w := range cluster.Workloads {
			key := WorkloadKey(cluster.ID, w.Namespace, w.Kind, w.Name)
			target := Node{Ref: "wl:" + key, Kind: KindWorkload, Key: key, Name: w.Name, Weak: true}
			for _, endpoint := range w.ServiceAddresses {
				targets := endpoints[endpoint]
				targets.workloads = append(targets.workloads, target)
				endpoints[endpoint] = targets
			}
		}
		for endpoint, targets := range endpoints {
			if len(targets.workloads) <= 1 {
				continue
			}
			if service := cluster.ServiceEndpoints[endpoint]; service.Name != "" {
				key := ServiceKey(service.Namespace, "", service.Name)
				targets.service = Node{Ref: "svc:" + key, Kind: KindService, Key: key, Name: service.Name, Weak: true,
					Attrs: map[string]any{AttrNamespace: service.Namespace, AttrEnvironment: ""}}
			} else {
				slices.SortFunc(targets.workloads, func(a, b Node) int { return strings.Compare(a.Ref, b.Ref) })
			}
			endpoints[endpoint] = targets
		}
		workloadsByPod[cluster.ID] = clusterPodWorkloads(cluster)
	}
	hostClusters := make([]int64, len(hosts))
	for i, h := range hosts {
		id := strconv.FormatInt(h.Host.DeviceID, 10)
		table := &tables[i]
		table.host = Node{Ref: "host:" + id, Kind: KindHost, Key: DeviceKey(h.Host.DeviceID), Name: h.Host.Name, Weak: true}
		table.containers = map[string]Node{}
		table.images = map[string]string{}
		table.instances = map[string]Node{}
		table.collectors = map[string]bool{}
		table.listeners = map[netip.AddrPort][]Node{}
		table.scoped = map[string]map[netip.AddrPort][]Node{}
		table.containerIPs = map[netip.Addr][]containerAddr{}
		table.pod = map[string]bool{}
		table.podWorkloads = map[string]Node{}
		table.containerWorkloads = map[string]Node{}
		table.accepted = map[acceptedSocket]bool{}
		for _, c := range h.Seen.Connections {
			if !c.Inbound || c.LocalPort == 0 || c.NetScope != edgeproto.NetScopeHost {
				continue
			}
			local, localOK := parseIP(c.LocalAddr)
			peer, peerOK := parseIP(c.RemoteAddr)
			if localOK && peerOK {
				table.accepted[acceptedSocket{netip.AddrPortFrom(local, c.LocalPort), peer}] = true
			}
		}

		hostCluster := int64(0)
		clusterAmbiguous := false
		for _, iface := range h.Host.Interfaces {
			if virtualIface(iface.Name) {
				continue
			}
			for _, address := range iface.Addrs {
				if ip, ok := parseIP(address); ok && usableIP(ip) {
					if prior, found := byIP[ip]; found && prior != i {
						byIP[ip] = -1
					} else {
						byIP[ip] = i
					}
					if clusterID, found := clusterByIP[ip]; found {
						if clusterID == 0 || (hostCluster != 0 && hostCluster != clusterID) {
							clusterAmbiguous = true
						}
						hostCluster = clusterID
					}
				}
			}
		}
		if !clusterAmbiguous {
			hostClusters[i] = hostCluster
		}

		type middlewareSocket struct {
			container, protocol string
			port                int
		}
		middleware := map[middlewareSocket][]Node{}
		containers := observedContainers(h.Seen)
		for _, n := range FromHost(h.Host, h.Seen, nil).Nodes {
			if n.Owner != "self" {
				continue
			}
			switch n.Kind {
			case KindContainer:
				table.containers[n.Key] = Node{Ref: "ct:" + id + ":" + n.Key, Kind: n.Kind,
					Owner: table.host.Ref, Key: n.Key, Name: n.Name, Weak: true}
			case KindMiddleware:
				protocol, _ := n.Attrs[AttrProtocol].(string)
				container, _ := n.Attrs[AttrContainerID].(string)
				ports, _ := n.Attrs[AttrListenPorts].([]int)
				if own, _ := n.Attrs[AttrContainerPorts].([]int); len(own) > 0 {
					ports = own
				}
				ref := Node{Ref: "mw:" + id + ":" + n.Key, Kind: n.Kind,
					Owner: table.host.Ref, Key: n.Key, Name: n.Name, Weak: true}
				for _, port := range ports {
					key := middlewareSocket{container, protocol, port}
					middleware[key] = append(middleware[key], ref)
				}
			}
		}

		for _, c := range h.Seen.Containers {
			table.images[c.ID] = c.Image
			isPod := c.NetworkMode == "pod"
			if isPod {
				table.pod[c.ID] = true
			}
			table.recordContainerWorkload(c, isPod, workloadsByPod[hostClusters[i]])
			if c.NetScope == "" {
				continue
			}
			entry := containerAddr{scope: c.NetScope}
			addresses := map[netip.Addr]bool{}
			for _, network := range c.Networks {
				if network.Name != "" {
					entry.networks = append(entry.networks, network.Name)
				}
				for _, address := range [...]string{network.IP, network.IPv6} {
					if ip, ok := parseIP(address); ok {
						addresses[ip] = true
					}
				}
			}
			for ip := range addresses {
				table.containerIPs[ip] = append(table.containerIPs[ip], entry)
				if !isPod {
					continue
				}
				pod := podScope{i, c.NetScope}
				if prior, found := podIPs[ip]; found && prior != pod {
					pod.host = -1
					pod.scope = ""
				}
				podIPs[ip] = pod
			}
		}
		for _, l := range observedListeners(h.Seen, containers) {
			pid := l.Container + "/" + strconv.FormatInt(int64(l.PID), 10)
			container := containers[l.Container]
			rec, _ := declaredComponent(catalog.Active(), container.Labels)
			if rec.Role == "" {
				rec = RecognizeListener(ListenerSignals{Process: l.Process, Port: int(l.Port), Image: container.Image})
			}
			if l.PID > 0 && rec.Role == RoleCollector {
				table.collectors[pid] = true
			}
			nodes := middleware[middlewareSocket{l.Container, l.Protocol, int(l.Port)}]
			if l.PID > 0 {
				for _, n := range nodes {
					if prev, found := table.instances[pid]; found && prev.Ref != n.Ref {
						table.instances[pid] = Node{}
					} else {
						table.instances[pid] = n
					}
				}
			}
			if l.Protocol != "tcp" {
				continue
			}
			sockets := hostListenerSockets(container, l)
			// A published listener is also reached from its own namespace at its actual port.
			if l.NetScope != "" {
				sockets = append(sockets, l)
			}
			for _, socket := range sockets {
				var addr netip.Addr
				if socket.Address != "" {
					ip, ok := parseIP(socket.Address)
					if !ok {
						continue
					}
					if !ip.IsUnspecified() {
						addr = ip
					}
				}
				key := netip.AddrPortFrom(addr, socket.Port)
				listeners := table.listeners
				if socket.NetScope != "" {
					listeners = table.scoped[socket.NetScope]
					if listeners == nil {
						listeners = map[netip.AddrPort][]Node{}
						table.scoped[socket.NetScope] = listeners
					}
				}
				switch {
				case len(nodes) > 0:
					listeners[key] = append(listeners[key], nodes...)
				case socket.Container != "":
					if n, ok := table.containers[socket.Container]; ok {
						listeners[key] = append(listeners[key], n)
					}
				case socket.Process != "":
					n := processNode(table.host, socket.Process, rec.Role == RoleCollector)
					listeners[key] = append(listeners[key], n)
				}
			}
		}
	}
	return connectionIndex{
		tables: tables, byIP: byIP, podIPs: podIPs,
		hostClusters: hostClusters, workloadsByEndpoint: workloadsByEndpoint,
	}
}

func (idx *connectionIndex) normalizePodTarget(to Node, remote netip.Addr, peer int, scope string, c Conn, local *connectionTable) Node {
	if c.Local {
		return to
	}
	if scope != "" {
		if w, ok := idx.tables[peer].podWorkloads[scope]; ok {
			if to.Kind == KindContainer || (idx.podIPs[remote].host == peer && idx.podIPs[remote].scope == scope && local.pod[c.Container]) {
				return w
			}
		}
		return to
	}
	if to.Kind == KindContainer {
		if w, ok := idx.tables[peer].containerWorkloads[to.Key]; ok {
			return w
		}
	}
	return to
}

func (t *connectionTable) normalizePodSource(from Node, c Conn) Node {
	if c.Local || from.Kind != KindContainer {
		return from
	}
	if w, ok := t.containerWorkloads[c.Container]; ok {
		return w
	}
	if c.Scope != "" {
		if w, ok := t.podWorkloads[c.Scope]; ok {
			return w
		}
	}
	return from
}

func (t *connectionTable) recordContainerWorkload(c edgeproto.Container, isPod bool, pods map[podID]Node) {
	if c.Pod == "" {
		return
	}
	if w, ok := pods[podID{c.Namespace, c.Pod}]; ok {
		t.containerWorkloads[c.ID] = w
		if isPod && c.NetScope != "" {
			t.podWorkloads[c.NetScope] = w
		}
	}
}

func clusterPodWorkloads(cluster Cluster) map[podID]Node {
	pods := map[podID]Node{}
	for _, w := range cluster.Workloads {
		key := WorkloadKey(cluster.ID, w.Namespace, w.Kind, w.Name)
		target := Node{Ref: "wl:" + key, Kind: KindWorkload, Key: key, Name: w.Name, Weak: true}
		for _, name := range w.Pods {
			pods[podID{w.Namespace, name}] = target
		}
		for _, name := range w.RecentPods {
			if _, exists := pods[podID{w.Namespace, name}]; !exists {
				pods[podID{w.Namespace, name}] = target
			}
		}
	}
	return pods
}

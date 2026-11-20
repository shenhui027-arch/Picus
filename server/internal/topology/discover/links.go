package discover

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

// Conn is one outbound connection as FromConnections reads it. The fields after Count come from
// Edge 1.0.4 and later and are empty from older ones.
type Conn struct {
	PID        int32
	Process    string
	RemoteAddr string
	RemotePort uint16
	Count      int
	LocalAddr  string // the local address; "" when not reported
	Scope      string // "host" or a container network namespace; "" means the host's (older Edges)
	Container  string // full id of the container whose network namespace it is in; "" for the host's
	Local      bool   // both ends are on this machine (loopback or one of its own addresses)
}

// HostLinks is what one Edge reported this round, for linking instances across machines.
type HostLinks struct {
	Host  ManagedHost
	Seen  edgeproto.HostObservation
	Conns []Conn
}

// ConnsOf returns outbound connections. Inbound ones do not identify the process that initiated
// the connection. Map LocalAddr, Scope, Container and Local once edgeproto.Connection has them.
func ConnsOf(seen edgeproto.HostObservation) []Conn {
	var conns []Conn
	for _, c := range seen.Connections {
		if c.Inbound {
			continue
		}
		conns = append(conns, Conn{PID: c.PID, Process: c.Process, RemoteAddr: c.RemoteAddr, RemotePort: c.RemotePort, Count: c.Count})
	}
	return conns
}

// FromConnections links the instances the Edges of one round see talking to each other.
func FromConnections(hosts []HostLinks) Observation {
	b := newBuilder(SourceEdge, "links")
	processNode := func(host Node, process string, collector bool) Node {
		attrs := map[string]any{AttrProcess: process}
		if collector {
			attrs[AttrRole] = RoleCollector
		}
		return Node{Ref: "proc:" + strings.TrimPrefix(host.Ref, "host:") + ":" + process, Kind: KindProcess,
			Owner: host.Ref, Key: "proc/" + process, Name: process + "@" + host.Name, Attrs: attrs}
	}

	tables := make([]struct {
		host       Node
		containers map[string]Node
		instances  map[string]Node // by container id and PID, empty node when several instances match
		collectors map[string]bool
		listeners  map[netip.AddrPort][]Node // a zero address matches any address on that port
	}, len(hosts))
	byIP := map[netip.Addr]int{} // -1 denotes an address shared by at least two hosts
	for i, h := range hosts {
		id := strconv.FormatInt(h.Host.DeviceID, 10)
		table := &tables[i]
		table.host = Node{Ref: "host:" + id, Kind: KindHost, Key: DeviceKey(h.Host.DeviceID), Name: h.Host.Name, Weak: true}
		table.containers = map[string]Node{}
		table.instances = map[string]Node{}
		table.collectors = map[string]bool{}
		table.listeners = map[netip.AddrPort][]Node{}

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
				}
			}
		}

		middleware := map[string]map[int][]Node{} // container id and protocol (and /inside) -> port -> instances
		for _, n := range FromHost(h.Host, h.Seen, nil).Nodes {
			if n.Owner != "self" {
				continue
			}
			switch n.Kind {
			case KindContainer:
				table.containers[n.Key] = Node{Ref: "ct:" + id + ":" + n.Key, Kind: n.Kind,
					Owner: table.host.Ref, Key: n.Key, Name: n.Name, Weak: true}
			case KindMiddleware:
				protocol, portKey, _ := strings.Cut(n.Key, "/")
				container, _ := n.Attrs[AttrContainerID].(string)
				ports, _ := n.Attrs[AttrListenPorts].([]int)
				key := container + "/" + protocol
				if strings.Contains(portKey, "/") {
					key += "/inside"
				}
				if middleware[key] == nil {
					middleware[key] = map[int][]Node{}
				}
				ref := Node{Ref: "mw:" + id + ":" + n.Key, Kind: n.Kind,
					Owner: table.host.Ref, Key: n.Key, Name: n.Name, Weak: true}
				for _, port := range ports {
					middleware[key][port] = append(middleware[key][port], ref)
				}
			}
		}

		images := map[string]string{}
		for _, c := range h.Seen.Containers {
			images[c.ID] = c.Image
		}
		for _, l := range h.Seen.Listeners {
			pid := l.Container + "/" + strconv.FormatInt(int64(l.PID), 10)
			rec := RecognizeListener(ListenerSignals{Process: l.Process, Port: int(l.Port), Image: images[l.Container]})
			if l.PID > 0 && rec.Role == RoleCollector {
				table.collectors[pid] = true
			}
			sockets := []edgeproto.Listener{l}
			inside := false
			if l.Container != "" {
				if published := publishedListeners(h.Seen.Containers, l); len(published) > 0 {
					sockets = published
				} else {
					inside = true
				}
			}
			for _, socket := range sockets {
				portScope := socket.Container + "/" + socket.Protocol
				if inside {
					portScope += "/inside"
				}
				nodes := middleware[portScope][int(socket.Port)]
				if l.PID > 0 {
					for _, n := range nodes {
						if prev, found := table.instances[pid]; found && prev.Ref != n.Ref {
							table.instances[pid] = Node{}
						} else {
							table.instances[pid] = n
						}
					}
				}
				if inside || socket.Protocol != "tcp" {
					continue
				}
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
				switch {
				case len(nodes) > 0:
					table.listeners[key] = append(table.listeners[key], nodes...)
				case socket.Container != "":
					if n, ok := table.containers[socket.Container]; ok {
						table.listeners[key] = append(table.listeners[key], n)
					}
				case socket.Process != "":
					n := processNode(table.host, socket.Process, rec.Role == RoleCollector)
					table.listeners[key] = append(table.listeners[key], n)
				}
			}
		}
	}

	ambiguous := 0
	for i, h := range hosts {
		local := &tables[i]
		for _, c := range h.Conns {
			if c.PID <= 0 || c.Process == "" || c.Process == "picus-edge" {
				continue
			}
			remote, ok := parseIP(c.RemoteAddr)
			if !ok {
				continue
			}
			peer := i
			if !c.Local {
				peer, ok = byIP[remote]
				if !ok {
					continue
				}
				if peer < 0 {
					ambiguous++
					continue
				}
			}

			var to Node
			multiple := false
		matchListeners:
			for _, addr := range [...]netip.Addr{remote, {}} {
				for _, n := range tables[peer].listeners[netip.AddrPortFrom(addr, c.RemotePort)] {
					if to.Ref != "" && to.Ref != n.Ref {
						multiple = true
						break matchListeners
					}
					to = n
				}
			}
			if multiple {
				ambiguous++
				continue
			}
			if to.Ref == "" {
				continue
			}

			from := local.containers[c.Container]
			if from.Ref == "" {
				pid := c.Container + "/" + strconv.FormatInt(int64(c.PID), 10)
				from = local.instances[pid]
				if from.Ref == "" {
					from = processNode(local.host, c.Process, local.collectors[pid])
				}
			}
			if from.Ref == to.Ref {
				continue
			}
			relation := TalksTo
			if from.Attrs[AttrRole] == RoleCollector {
				relation = Monitors
			}
			port := int(c.RemotePort)
			if e := b.edges[edgeID{from.Ref, to.Ref, relation}]; e != nil {
				e.Detail["count"] = e.Detail["count"].(int) + c.Count
				ports := e.Detail["ports"].([]int)
				if !slices.Contains(ports, port) {
					e.Detail["ports"] = append(ports, port)
				}
				continue
			}
			b.node(local.host)
			b.node(tables[peer].host)
			b.node(from)
			b.node(to)
			e := b.edge(from.Ref, to.Ref, relation, map[string]any{
				"via": "tcp", "port": port, "ports": []int{port}, "process": c.Process, "count": c.Count,
			})
			e.Traffic = true
		}
	}
	if ambiguous > 0 {
		b.note("links_ambiguous", map[string]any{"count": ambiguous})
	}
	return b.finish()
}

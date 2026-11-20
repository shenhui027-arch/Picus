package discover

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

// splitReason splits an Edge's "code" or "code: detail" into its two parts.
func splitReason(s string) (code, detail string) {
	code, detail, _ = strings.Cut(s, ": ")
	return code, detail
}

// FromHost derives what one Edge saw of its own network: middleware it recognizes among the
// listening processes, the machines it holds connections with, its LLDP neighbors and its
// containers. Its ARP table supplies MAC identities for connection peers; services, the traced
// services and the host.name they report, tie services to the containers they run in.
//
// Peers that are this machine itself, or that sit behind one of its container or VM bridges
// (172.17.0.0/16 behind docker0 is the same on every Docker host), are left out: they are not
// other machines, and their addresses would tie unrelated hosts together.
func FromHost(host ManagedHost, seen edgeproto.HostObservation, services []ServiceHost) Observation {
	b := newBuilder(SourceEdge, host.Name)
	const selfRef = "self"
	self := b.node(ManagedHostNode(selfRef, host))
	hostContainers(b, self, seen, services)
	identityRunsOn(b, self, seen)

	own := map[netip.Addr]bool{}
	var bridged []netip.Prefix
	for _, it := range host.Interfaces {
		for _, s := range it.Addrs {
			a, ok := parseIP(s)
			if !ok {
				continue
			}
			own[a] = true
			if p, err := netip.ParsePrefix(strings.TrimSpace(s)); err == nil && virtualIface(it.Name) && !a.IsLoopback() {
				bridged = append(bridged, p.Masked())
			}
		}
	}
	behindBridge := func(a netip.Addr) bool {
		for _, p := range bridged {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}

	// Pairings learned on a bridge identify this host's containers or VMs, not network machines.
	macOf := map[netip.Addr]string{}
	bridgedIP := map[netip.Addr]bool{}
	for _, e := range seen.ARP {
		a, okIP := parseIP(e.IP)
		mac, okMAC := normMAC(e.MAC)
		if !okIP || !okMAC || !usableIP(a) {
			continue
		}
		if virtualIface(e.Interface) {
			bridgedIP[a] = true
			continue
		}
		if _, dup := macOf[a]; !dup {
			macOf[a] = mac
		}
	}

	hostListeners(b, host, self, seen)

	// Connections, folded per (initiator, acceptor) pair of machines.
	public := map[netip.Addr]bool{}
	for _, c := range seen.Connections {
		// What stays on this machine, and what a container's own namespace sees, names no other
		// machine by its address: pod and bridge addresses repeat across machines (FromConnections).
		if c.Local || c.NetScope != edgeproto.NetScopeHost {
			continue
		}
		a, ok := parseIP(c.RemoteAddr)
		if !ok || !usableIP(a) || own[a] || bridgedIP[a] || behindBridge(a) {
			continue
		}
		ip := a.String()
		var peer Node
		if mac, ok := macOf[a]; ok {
			peer = Node{Ref: "mac:" + mac, Kind: KindHost, Name: ip, Weak: true,
				Aliases: []Alias{{AliasMAC, mac}, {AliasIP, ip}}}
		} else if a.IsPrivate() {
			peer = Node{Ref: "ip:" + ip, Kind: KindHost, Name: ip, Weak: true,
				Aliases: []Alias{{AliasIP, ip}}}
		} else {
			public[a] = true
			continue
		}
		b.node(peer)
		from, to, port := selfRef, peer.Ref, int(c.RemotePort)
		if c.Inbound {
			from, to, port = peer.Ref, selfRef, int(c.LocalPort)
		}
		ports := []int{}
		if port != 0 {
			ports = []int{port}
		}
		b.edge(from, to, Connects, map[string]any{"via": "tcp", "ports": ports})
	}
	if len(public) > 0 {
		b.note("public_peers_skipped", map[string]any{"count": len(public)})
	}

	// LLDP: the device at the other end of each cable.
	lldp := slices.Clone(seen.LLDP)
	slices.SortStableFunc(lldp, func(x, y edgeproto.LLDPNeighbor) int {
		return strings.Compare(x.LocalInterface, y.LocalInterface)
	})
	anonymous := 0
	for _, n := range lldp {
		nb, ok := lldpNeighborNode(KindNetworkDevice, n.ChassisID, n.ChassisIDType, n.SystemName, n.ManagementAddresses)
		if !ok {
			anonymous++
			continue
		}
		ref := b.node(nb).Ref
		b.edge(selfRef, ref, Connects, map[string]any{"via": "lldp", "from_port": n.LocalInterface,
			"to_port": lldpPortLabel(n.PortID, n.PortIDType, n.PortDescription)})
	}
	if anonymous > 0 {
		b.note("neighbor_unidentified", map[string]any{"protocol": "lldp", "count": anonymous})
	}

	for _, k := range sortedKeys(seen.Missing) {
		reason, detail := splitReason(seen.Missing[k])
		if reason == edgeproto.MissingNotEnabled {
			continue // the owner's choice, not a fault
		}
		b.note("section_missing", map[string]any{"section": k, "reason": reason, "detail": detail})
	}
	for _, k := range sortedKeys(seen.Incomplete) {
		reason, detail := splitReason(seen.Incomplete[k])
		b.note("section_incomplete", map[string]any{"section": k, "reason": reason, "detail": detail})
	}
	for _, k := range sortedKeys(seen.Truncated) {
		if seen.Truncated[k] > 0 {
			b.note("section_truncated", map[string]any{"section": k, "dropped": seen.Truncated[k]})
		}
	}
	return b.finish()
}

// hostListeners records every listening socket of the host on its node, with what its process was
// recognized as (RecognizeListener), and makes one middleware node for each process recognized as
// a middleware: a process listening on several ports (a protocol port, a management interface, a
// cluster port) is one instance, keyed by its main port, with the others in AttrListenPorts.
// Collectors and tools (an exporter, a management console) are marked on their sockets and are
// no instance of the middleware they are about. A separate process on only non-default ephemeral
// ports is also a tool when another instance of its subtype listens on a default port on this host
// and its main socket's process name differs from every such instance's main process name.
// High-port instances with the same process name remain instances.
//
// A socket inside a container's own network namespace (Listener.Container) is the host's socket
// on every port the runtime publishes it on (the container list says which), as that is where it
// is reached; it is recorded and recognized as such, and its middleware also runs on the container.
// When any socket of a process is visible on the host, only those visible sockets identify its
// instance. A process with no published socket is reachable inside the container's networks only:
// its middleware is keyed by the container as well and not recorded among the host's sockets.
func hostListeners(b *builder, host ManagedHost, self *Node, seen edgeproto.HostObservation) {
	self.Attrs[AttrListenersMissing] = seen.Listeners == nil
	self.Attrs[AttrListenersTruncated] = seen.Truncated["listeners"] > 0
	if seen.Listeners == nil {
		return // not read: the attribute stays as it was rather than becoming "nothing listens"
	}
	images := map[string]string{}
	names := map[string]string{}
	for _, c := range seen.Containers {
		images[c.ID] = c.Image
		if c.Name != "" {
			names[c.ID] = c.Name
		}
	}
	groups := map[string][]recognized{}
	var order []string
	for i, l := range seen.Listeners {
		key := l.Container + "/" + strconv.Itoa(int(l.PID))
		if l.PID <= 0 {
			key += "/" + strconv.Itoa(i)
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], recognized{Listener: l, own: int(l.Port)})
	}
	var ls, inside []recognized
	originals := map[edgeproto.Listener][]recognized{}
	for _, key := range order {
		group := groups[key]
		// Role evidence includes every socket of the process, even those a container keeps private.
		process := ""
		ports := make([]int, 0, len(group))
		for _, r := range group {
			if process == "" {
				process = r.Process
			}
			ports = append(ports, r.own)
		}
		rec := recognizeProcess(process, images[group[0].Container], ports)
		for i := range group {
			group[i].rec = rec
		}
		var visible []recognized
		for _, r := range group {
			if r.Container == "" {
				visible = append(visible, r)
			} else {
				for _, p := range publishedListeners(seen.Containers, r.Listener) {
					visible = append(visible, recognized{Listener: p, own: r.own, rec: r.rec})
				}
			}
		}
		if len(visible) > 0 {
			ls = append(ls, visible...)
			for _, r := range visible {
				originals[r.Listener] = group
			}
		} else {
			inside = append(inside, group...)
		}
	}
	slices.SortFunc(ls, func(x, y recognized) int {
		return cmp.Or(strings.Compare(x.Protocol, y.Protocol), cmp.Compare(x.Port, y.Port),
			strings.Compare(x.Address, y.Address), strings.Compare(x.Process, y.Process), strings.Compare(x.Container, y.Container))
	})
	ls = slices.CompactFunc(ls, func(x, y recognized) bool {
		return x.Protocol == y.Protocol && x.Port == y.Port && x.Address == y.Address && x.Process == y.Process && x.Container == y.Container
	})
	visibleInstances, insideInstances := instances(ls), instances(inside)
	allInstances := append(visibleInstances, insideInstances...)
	withDefault := map[string]map[string]bool{}
	for _, group := range allInstances {
		for _, l := range group {
			if DefaultPort(l.rec.Subtype, l.own) {
				if withDefault[l.rec.Subtype] == nil {
					withDefault[l.rec.Subtype] = map[string]bool{}
				}
				withDefault[l.rec.Subtype][group[0].Process] = true
				break
			}
		}
	}
	tools := map[edgeproto.Listener]bool{}
	for _, group := range allInstances {
		defaultProcesses := withDefault[group[0].rec.Subtype]
		if len(defaultProcesses) == 0 || defaultProcesses[group[0].Process] {
			continue
		}
		ephemeral := true
		for _, l := range group {
			if l.own < EphemeralPortFloor || DefaultPort(l.rec.Subtype, l.own) {
				ephemeral = false
				break
			}
		}
		if ephemeral {
			for _, l := range group {
				tools[l.Listener] = true
			}
		}
	}
	attr := make([]map[string]any, 0, len(ls))
	for _, l := range ls {
		entry := map[string]any{"protocol": l.Protocol, "address": l.Address, "port": int(l.Port), "process": l.Process}
		if l.Container != "" {
			entry["container"] = l.Container
		}
		switch {
		case tools[l.Listener]:
			entry[AttrRole], entry[AttrMonitors] = RoleTool, l.rec.Subtype
		case l.rec.Role == RoleMiddleware:
			entry[AttrRole], entry[AttrSubtype] = l.rec.Role, l.rec.Subtype
		case l.rec.Role == RoleCollector || l.rec.Role == RoleTool:
			entry[AttrRole] = l.rec.Role
			if l.rec.Monitors != "" {
				entry[AttrMonitors] = l.rec.Monitors
			}
		case l.rec.Role == RoleUnidentified:
			entry[AttrRole], entry[AttrCandidate] = l.rec.Role, l.rec.Subtype
		}
		attr = append(attr, entry)
	}
	self.Attrs["listeners"] = attr

	for _, group := range visibleInstances {
		main := group[0]
		if tools[main.Listener] {
			continue
		}
		key := main.Protocol + "/" + strconv.Itoa(int(main.Port))
		listenerMiddleware(b, self, "mw:"+key, key, fmt.Sprintf("%s@%s:%d", middlewareInstanceLabel(main.rec.Subtype), host.Name, main.Port), group, originals[main.Listener], names)
	}
	for _, group := range insideInstances {
		main := group[0]
		if tools[main.Listener] {
			continue
		}
		where := main.Container[:min(len(main.Container), containerIDPrefix)]
		if name := names[main.Container]; name != "" {
			where = name
		}
		key := main.Protocol + "/" + strconv.Itoa(int(main.Port)) + "/" + main.Container
		listenerMiddleware(b, self, "mw:"+key, key, fmt.Sprintf("%s@%s:%d", middlewareInstanceLabel(main.rec.Subtype), where, main.Port), group, group, names)
	}
}

// recognized is a listening socket with what its process was recognized as; own is the port as
// the process itself listens, which differs from Port for a socket published by a container.
type recognized struct {
	edgeproto.Listener
	own int
	rec Recognition
}

// instances groups the sockets recognized as a middleware by the process that holds them (its
// container and pid; a socket whose process is not known stands alone), each group with its main
// socket first: tcp before udp, then port priority and the lowest visible port.
func instances(ls []recognized) [][]recognized {
	groups := map[string][]recognized{}
	var order []string
	for _, l := range ls {
		if l.rec.Role != RoleMiddleware {
			continue
		}
		key := l.Container + "/" + strconv.Itoa(int(l.PID)) + "/" + l.rec.Subtype
		if l.PID <= 0 {
			key += "/" + l.Protocol + "/" + strconv.Itoa(int(l.Port))
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], l)
	}
	out := make([][]recognized, 0, len(order))
	for _, key := range order {
		g := groups[key]
		subtype := g[0].rec.Subtype
		family, ports, primary := subtype, defaultPorts[subtype], 0
		role, hasRole := componentRoles[subtype]
		if hasRole {
			family = role.family
		}
		if legacy, ok := legacyDefaultPorts[family]; ok {
			// Keep the existing key: the supersession merge requires identical subtypes.
			ports = legacy
		} else if hasRole && len(ports) > 0 {
			primary = ports[0]
		}
		priority := func(port int) int {
			switch {
			case primary != 0 && port == primary:
				return 0
			case slices.Contains(ports, port):
				return 1
			default:
				return 2
			}
		}
		slices.SortStableFunc(g, func(x, y recognized) int {
			return cmp.Or(strings.Compare(x.Protocol, y.Protocol), cmp.Compare(priority(x.own), priority(y.own)), cmp.Compare(x.Port, y.Port))
		})
		out = append(out, g)
	}
	return out
}

// listenerMiddleware adds the middleware node of a process's sockets (group, the main one first),
// running on the host and, for sockets of a container, on the container too when the container
// list has it. Container instances carry their full container id, its name when listed, and their
// own ports in the main socket's protocol from original, before publication, including unpublished
// ports. Host processes clear container attributes so a former container's identity cannot linger.
func listenerMiddleware(b *builder, self *Node, ref, key, name string, group, original []recognized, names map[string]string) {
	l := group[0]
	addr := l.Address + ":" + strconv.Itoa(int(l.Port))
	if a, ok := parseIP(l.Address); ok {
		addr = netip.AddrPortFrom(a, l.Port).String()
	}
	var ports []int
	for _, s := range group {
		// The ports of the main socket's protocol: the instance's key and every consumer read them as such.
		if s.Protocol != l.Protocol {
			continue
		}
		if !slices.Contains(ports, int(s.Port)) {
			ports = append(ports, int(s.Port))
		}
	}
	containerPorts := []int{}
	if l.Container != "" {
		for _, s := range original {
			if s.Protocol == l.Protocol && !slices.Contains(containerPorts, s.own) {
				containerPorts = append(containerPorts, s.own)
			}
		}
	}
	attrs := map[string]any{AttrSubtype: l.rec.Subtype, AttrAddress: addr, AttrListenPorts: ports,
		AttrContainerID: l.Container, AttrContainerName: names[l.Container], AttrContainerPorts: containerPorts}
	b.node(Node{Ref: ref, Kind: KindMiddleware, Key: key, Owner: self.Ref, Name: name,
		Attrs: attrs})
	detail := map[string]any{"via": "listen", "port": int(l.Port), "process": l.Process}
	if l.Container != "" {
		detail["container"] = l.Container
	}
	b.edge(ref, self.Ref, RunsOn, detail)
	if container := "ct:" + l.Container; l.Container != "" && b.has(container) {
		b.edge(ref, container, RunsOn, map[string]any{"via": "listen", "port": int(l.Port), "process": l.Process})
	}
}

// publishedListeners are a container's socket as the host's, one per port the runtime publishes
// it on: the host's address and port, the container's process.
func publishedListeners(containers []edgeproto.Container, l edgeproto.Listener) []edgeproto.Listener {
	var out []edgeproto.Listener
	for _, c := range containers {
		if c.ID != l.Container {
			continue
		}
		for _, p := range c.Ports {
			if p.HostPort == 0 || p.Protocol != l.Protocol || p.ContainerPort != l.Port {
				continue
			}
			address := p.HostIP
			if address == "" {
				address = "0.0.0.0"
			}
			out = append(out, edgeproto.Listener{Protocol: l.Protocol, Address: address, Port: p.HostPort, PID: l.PID, Process: l.Process, Container: l.Container})
		}
	}
	return out
}

// lldpNeighborNode is the weak node of a device known only from its LLDP announcement, with the
// aliases it can be recognized by. ok is false when the announcement identifies nothing.
func lldpNeighborNode(kind Kind, chassisID, chassisType, sysName string, mgmt []string) (Node, bool) {
	n := Node{Kind: kind, Weak: true}
	if chassisType == "mac" {
		if mac, ok := normMAC(chassisID); ok {
			n.Aliases = append(n.Aliases, Alias{AliasMAC, mac})
			n.Ref = "nb:mac:" + mac
		}
	}
	if host, ok := normHostname(sysName); ok {
		n.Aliases = append(n.Aliases, Alias{AliasHostname, host})
		if n.Ref == "" {
			n.Ref = "nb:hostname:" + host
		}
	}
	var ips []string
	for _, m := range mgmt {
		if ip, ok := normIP(m); ok {
			ips = append(ips, ip)
		}
	}
	slices.Sort(ips)
	for _, ip := range slices.Compact(ips) {
		n.Aliases = append(n.Aliases, Alias{AliasIP, ip})
		if n.Ref == "" {
			n.Ref = "nb:ip:" + ip
		}
	}
	if n.Ref == "" {
		return Node{}, false
	}
	n.Aliases = sortAliases(n.Aliases)
	n.Name = strings.TrimSpace(sysName)
	if n.Name == "" {
		n.Name = strings.TrimSpace(chassisID)
	}
	return n, true
}

// lldpPortLabel names the neighbor's port: its id when that is an interface name, else the port
// description, else whatever the id is.
func lldpPortLabel(portID, portIDType, portDescr string) string {
	if portIDType == "ifname" && portID != "" {
		return portID
	}
	if portDescr != "" {
		return portDescr
	}
	return portID
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

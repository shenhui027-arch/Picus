package discover

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
	"picus/internal/topology/catalog"
	"picus/internal/topology/snmpprofiles"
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
	traced := hostContainers(b, self, seen, services)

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

	containers := observedContainers(seen)
	groups := recognizeListeners(b, seen, containers, own)
	identityRunsOn(b, self, seen, traced, findNotServices(catalog.Active(), groups, containers))
	hostListeners(b, host, self, seen, containers, groups)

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
		nb, ok := lldpNeighborNode(n.ChassisID, n.ChassisIDType, n.SystemName, n.SystemDescription, n.ManagementAddresses)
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

// recognizeListeners groups the listening sockets by process and recognizes each process; nil
// when the sockets could not be read.
func recognizeListeners(b *builder, seen edgeproto.HostObservation, containers map[string]edgeproto.Container, own map[netip.Addr]bool) []listenerGroup {
	if seen.Listeners == nil {
		return nil
	}
	groups := listenerGroups(seen, containers)
	c := catalog.Active()
	for i := range groups {
		g := &groups[i]
		container := containers[g.sockets[0].Container]
		rec, unknownRole := declaredComponent(c, container.Labels)
		if unknownRole {
			b.note("component_label_unknown", map[string]any{
				"component": strings.TrimSpace(container.Labels["picus.component"]),
				"role":      strings.TrimSpace(container.Labels["picus.role"]), "container": containerIdentity(container),
			})
		}
		if rec.Role == "" {
			rec = recognizeProcess(c, g.process, container.Image, g.ports)
		}
		g.rec = rec
		for _, l := range g.sockets {
			g.visible = append(g.visible, hostListenerSockets(container, l)...)
		}
	}
	recognizeExportedProcesses(groups, seen.Connections, containers, own)
	return groups
}

// hostListeners projects the recognized listening processes' published sockets onto the host.
func hostListeners(b *builder, host ManagedHost, self *Node, seen edgeproto.HostObservation, containers map[string]edgeproto.Container, groups []listenerGroup) {
	self.Attrs[AttrListenersMissing] = seen.Listeners == nil
	self.Attrs[AttrListenersTruncated] = seen.Truncated["listeners"] > 0
	self.Attrs[AttrListenersIncomplete] = seen.Incomplete["listeners"] != ""
	if seen.Listeners == nil {
		return // retain the previous facts when the sockets could not be read
	}
	// Keep private listeners out of the host's reachable ports. Only the original
	// socket report proves ownership, never a scope inferred from runtime metadata.
	private := map[string]any{}
	for _, l := range seen.Listeners {
		if l.Protocol == "tcp" && l.NetScope != edgeproto.NetScopeHost && l.Container != "" && l.PID > 0 {
			ports, _ := private[l.Container].([]int)
			private[l.Container] = append(ports, int(l.Port))
		}
	}
	self.Attrs[AttrContainerListeners] = private
	c := catalog.Active()
	withDefault := map[string]map[string]bool{}
	for _, g := range groups {
		if g.rec.Role != RoleMiddleware || !slices.ContainsFunc(g.ports, func(p int) bool { return c.DefaultPort(g.rec.Subtype, p) }) {
			continue
		}
		if withDefault[g.rec.Subtype] == nil {
			withDefault[g.rec.Subtype] = map[string]bool{}
		}
		withDefault[g.rec.Subtype][g.process] = true
	}

	keys := make([]string, len(groups))
	counts := map[string]int{}
	var ls []recognized
	unrecognized := make([]map[string]any, 0)
	for i := range groups {
		g := &groups[i]
		container := g.sockets[0].Container
		if g.rec.Role == RoleMiddleware {
			defaultProcesses := withDefault[g.rec.Subtype]
			ephemeral := !slices.ContainsFunc(g.ports, func(port int) bool {
				return port < EphemeralPortFloor || c.DefaultPort(g.rec.Subtype, port)
			})
			if g.rec.Identity != "label" && g.rec.Identity != "exporter" &&
				ephemeral && len(defaultProcesses) > 0 && !defaultProcesses[g.process] {
				g.rec = Recognition{Role: RoleTool, Monitors: g.rec.Subtype}
			} else {
				key := g.rec.Subtype
				if container != "" {
					identity := container
					if listed, ok := containers[container]; ok {
						identity = containerIdentity(listed)
					}
					key += "/ct/" + identity
				}
				keys[i] = key
				counts[key]++
			}
		}
		if (g.rec.Role == "" || g.rec.Role == RoleUnidentified) && g.process != "" &&
			!InfrastructureProcess(g.process) && normProcess(g.process) != "picus-edge" &&
			slices.ContainsFunc(g.ports, func(p int) bool { return p < EphemeralPortFloor }) {
			item := map[string]any{
				"process": g.process, "ports": g.ports, "container": container,
			}
			if image := containers[container].Image; image != "" {
				item["image"] = image
			}
			unrecognized = append(unrecognized, item)
		}
		for _, l := range g.visible {
			ls = append(ls, recognized{Listener: l, rec: g.rec})
		}
	}
	slices.SortStableFunc(unrecognized, func(x, y map[string]any) int {
		return cmp.Or(strings.Compare(x["process"].(string), y["process"].(string)),
			strings.Compare(x["container"].(string), y["container"].(string)),
			slices.Compare(x["ports"].([]int), y["ports"].([]int)))
	})
	const maxUnrecognized = 50
	count := len(unrecognized)
	self.Attrs[AttrUnrecognizedListeners] = unrecognized[:min(count, maxUnrecognized)]
	self.Attrs[AttrUnrecognizedDropped] = max(0, count-maxUnrecognized)
	if count > 0 {
		b.note("unrecognized_listeners", map[string]any{"count": count})
	}

	slices.SortStableFunc(ls, func(x, y recognized) int {
		return cmp.Or(strings.Compare(x.Protocol, y.Protocol), cmp.Compare(x.Port, y.Port),
			strings.Compare(x.Address, y.Address), strings.Compare(x.Process, y.Process), strings.Compare(x.Container, y.Container))
	})
	ls = slices.CompactFunc(ls, func(x, y recognized) bool {
		return x.Protocol == y.Protocol && x.Port == y.Port && x.Address == y.Address && x.Process == y.Process && x.Container == y.Container && sameListenerService(x.Service, y.Service)
	})
	attr := make([]map[string]any, 0, len(ls))
	for _, l := range ls {
		entry := map[string]any{"protocol": l.Protocol, "address": l.Address, "port": int(l.Port), "process": l.Process}
		if identity := l.Service; identity != nil && identity.Name != "" && !(identity.Inferred() && componentRole(l.rec)) {
			entry[AttrListenerService] = ServiceKey(identity.Namespace, identity.Environment, identity.Name)
		}
		if l.Container != "" {
			entry["container"] = l.Container
		}
		switch l.rec.Role {
		case RoleMiddleware:
			entry[AttrRole], entry[AttrSubtype] = l.rec.Role, l.rec.Subtype
		case RoleCollector, RoleTool:
			entry[AttrRole] = l.rec.Role
			if l.rec.Monitors != "" {
				entry[AttrMonitors] = l.rec.Monitors
			}
		case RoleUnidentified:
			entry[AttrRole], entry[AttrCandidate] = l.rec.Role, l.rec.Subtype
		}
		attr = append(attr, entry)
	}
	self.Attrs["listeners"] = attr

	for i, g := range groups {
		if key := keys[i]; key != "" {
			listenerMiddleware(b, self, host.Name, key, counts[key] > 1, g, containers[g.sockets[0].Container])
		}
	}
}

func sameListenerService(a, b *edgeproto.ServiceIdentity) bool {
	if a == nil || b == nil {
		return a == b
	}
	// Export destinations can vary across workers sharing the same listener.
	return a.Name == b.Name && a.Namespace == b.Namespace && a.Environment == b.Environment && a.Source == b.Source
}

type recognized struct {
	edgeproto.Listener
	rec Recognition
}

type listenerGroup struct {
	process string
	ports   []int
	sockets []edgeproto.Listener
	visible []edgeproto.Listener
	rec     Recognition
}

type listenerProcess struct {
	container string
	pid       int32
}

func observedContainers(seen edgeproto.HostObservation) map[string]edgeproto.Container {
	containers := make(map[string]edgeproto.Container, len(seen.Containers))
	for _, c := range seen.Containers {
		if c.ID != "" {
			containers[c.ID] = c
		}
	}
	for _, conn := range seen.Connections {
		if conn.Container == "" || conn.NetScope != edgeproto.NetScopeHost || conn.PID <= 0 {
			continue
		}
		c := containers[conn.Container]
		if c.NetworkMode == "" && c.NetScope == "" {
			c.ID, c.NetworkMode = conn.Container, "host"
			containers[c.ID] = c
		}
	}
	return containers
}

func observedListeners(seen edgeproto.HostObservation, containers map[string]edgeproto.Container) []edgeproto.Listener {
	// The host socket table can omit the container id even when the connection table knows it.
	byPID := map[int32]string{}
	for _, c := range seen.Connections {
		if c.PID <= 0 || c.NetScope != edgeproto.NetScopeHost || c.Container == "" {
			continue
		}
		if prior, ok := byPID[c.PID]; !ok || prior == c.Container {
			byPID[c.PID] = c.Container
		} else {
			byPID[c.PID] = ""
		}
	}
	listeners := slices.Clone(seen.Listeners)
	for i := range listeners {
		l := &listeners[i]
		if l.Container == "" && l.NetScope == edgeproto.NetScopeHost {
			l.Container = byPID[l.PID]
		}
		// An explicit namespace on the listener is stronger than runtime metadata.
		if !l.HostNetwork && l.NetScope == edgeproto.NetScopeHost && containers[l.Container].NetworkMode != "host" {
			l.NetScope = containers[l.Container].NetScope
		}
	}
	return listeners
}

func listenerGroups(seen edgeproto.HostObservation, containers map[string]edgeproto.Container) []listenerGroup {
	index := map[listenerProcess]int{}
	var groups []listenerGroup
	for _, l := range observedListeners(seen, containers) {
		key := listenerProcess{l.Container, l.PID}
		i, ok := index[key]
		if !ok || l.PID <= 0 {
			i = len(groups)
			groups = append(groups, listenerGroup{})
			index[key] = i
		}
		g := &groups[i]
		g.sockets = append(g.sockets, l)
		g.ports = append(g.ports, int(l.Port))
		if g.process == "" {
			g.process = l.Process
		}
	}
	for i := range groups {
		slices.Sort(groups[i].ports)
		groups[i].ports = slices.Compact(groups[i].ports)
	}
	return groups
}

func containerIdentity(c edgeproto.Container) string {
	name := c.Name
	if name == "" {
		name = c.ID
	}
	if c.Pod != "" {
		return c.Namespace + "/" + c.Pod + "/" + name
	}
	return name
}

// listenerMiddleware keeps the actual main port and port uses separate from published endpoints.
func listenerMiddleware(b *builder, self *Node, host, key string, multiple bool, g listenerGroup, container edgeproto.Container) {
	c := catalog.Active()
	declared := c.ListeningPorts(g.rec.Subtype)
	priority := func(port uint16) int {
		for i, p := range declared {
			if p.Port == int(port) {
				return i
			}
		}
		return len(declared)
	}
	slices.SortStableFunc(g.sockets, func(x, y edgeproto.Listener) int {
		return cmp.Or(cmp.Compare(priority(x.Port), priority(y.Port)), cmp.Compare(x.Port, y.Port),
			strings.Compare(x.Protocol, y.Protocol), strings.Compare(x.Address, y.Address))
	})
	main := g.sockets[0]
	if multiple {
		key += "/" + main.Protocol + "/" + strconv.Itoa(int(main.Port))
	}
	where := host
	if main.Container != "" {
		where = container.Name
		if where == "" {
			where = main.Container[:min(len(main.Container), containerIDPrefix)]
		}
	}
	label := g.rec.display
	if label == "" {
		label = c.InstanceLabel(g.rec.Subtype)
	}
	scope, endpoint, sockets := ScopeContainer, main, g.sockets
	if len(g.visible) > 0 {
		scope, sockets = ScopeHost, nil
		for _, l := range g.sockets {
			sockets = append(sockets, hostListenerSockets(container, l)...)
		}
		for _, l := range sockets {
			if l.Protocol == main.Protocol {
				endpoint = l
				break
			}
		}
	}
	ports := listenerPorts(sockets, main.Protocol)
	containerPorts := []int{}
	if main.Container != "" {
		containerPorts = listenerPorts(g.sockets, main.Protocol)
	}
	uses := map[string]string{}
	for _, p := range declared {
		if p.Use != "" && slices.Contains(g.ports, p.Port) {
			uses[strconv.Itoa(p.Port)] = p.Use
		}
	}
	addr := endpoint.Address + ":" + strconv.Itoa(int(endpoint.Port))
	if a, ok := parseIP(endpoint.Address); ok {
		addr = netip.AddrPortFrom(a, endpoint.Port).String()
	}
	attrs := map[string]any{
		AttrSubtype: g.rec.Subtype, AttrIdentity: g.rec.Identity, AttrProtocol: main.Protocol,
		AttrPort: int(main.Port), AttrScope: scope, AttrPortUses: uses, AttrAddress: addr, AttrListenPorts: ports,
		AttrContainerID: main.Container, AttrContainerName: container.Name, AttrContainerPorts: containerPorts,
		AttrNamespace: container.Namespace, AttrPod: container.Pod,
		AttrProcess: g.process,
	}
	if container.Image != "" {
		attrs[AttrImage] = container.Image
	}
	ref := "mw:" + key
	b.node(Node{Ref: ref, Kind: KindMiddleware, Key: key, Owner: self.Ref,
		Name: fmt.Sprintf("%s@%s:%d", label, where, main.Port), Attrs: attrs})
	detail := map[string]any{"via": "listen", "port": int(main.Port), "process": g.process}
	if main.Container != "" {
		detail["container"] = main.Container
	}
	b.edge(ref, self.Ref, RunsOn, detail)
	if ct := "ct:" + main.Container; main.Container != "" && b.has(ct) {
		b.edge(ref, ct, RunsOn, map[string]any{"via": "listen", "port": int(main.Port), "process": g.process})
	}
}

func listenerPorts(ls []edgeproto.Listener, protocol string) []int {
	ports := make([]int, 0, len(ls))
	for _, l := range ls {
		if l.Protocol == protocol && !slices.Contains(ports, int(l.Port)) {
			ports = append(ports, int(l.Port))
		}
	}
	return ports
}

// hostListenerSockets projects a container's private socket through its published bindings.
func hostListenerSockets(c edgeproto.Container, l edgeproto.Listener) []edgeproto.Listener {
	if l.NetScope == edgeproto.NetScopeHost && (l.Container == "" || l.HostNetwork || c.NetworkMode == "host") {
		return []edgeproto.Listener{l}
	}
	var out []edgeproto.Listener
	for _, p := range c.Ports {
		if p.HostPort == 0 || p.Protocol != l.Protocol || p.ContainerPort != l.Port {
			continue
		}
		socket := l
		socket.Address, socket.Port, socket.NetScope = p.HostIP, p.HostPort, edgeproto.NetScopeHost
		if socket.Address == "" {
			socket.Address = "0.0.0.0"
		}
		out = append(out, socket)
	}
	slices.SortFunc(out, func(a, b edgeproto.Listener) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), strings.Compare(a.Address, b.Address))
	})
	return out
}

// lldpNeighborNode is the weak node of a device known only from its LLDP announcement, with the
// aliases it can be recognized by. ok is false when the announcement identifies nothing.
func lldpNeighborNode(chassisID, chassisType, sysName, sysDescr string, mgmt []string) (Node, bool) {
	n := Node{Kind: KindNetworkDevice, Weak: true}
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
	if descr := strings.TrimSpace(sysDescr); descr != "" {
		m := snmpprofiles.Current().Match("", descr)
		n.Kind = neighborKind(m)
		n.Attrs = map[string]any{AttrDescription: descr}
		if n.Kind == KindNetworkDevice && m.Subtype != "" {
			n.Attrs[AttrSubtype] = m.Subtype
		}
		if m.Profile != snmpprofile.Generic {
			n.Attrs["snmp_profile"] = m.Profile
		}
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

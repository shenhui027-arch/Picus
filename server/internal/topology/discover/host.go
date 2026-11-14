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
	for _, k := range sortedKeys(seen.Truncated) {
		if seen.Truncated[k] > 0 {
			b.note("section_truncated", map[string]any{"section": k, "dropped": seen.Truncated[k]})
		}
	}
	return b.finish()
}

// hostListeners records every listening socket on the host node and makes a middleware node for
// each one whose process is recognized.
func hostListeners(b *builder, host ManagedHost, self *Node, seen edgeproto.HostObservation) {
	self.Attrs[AttrListenersMissing] = seen.Listeners == nil
	self.Attrs[AttrListenersTruncated] = seen.Truncated["listeners"] > 0
	if seen.Listeners == nil {
		return // not read: the attribute stays as it was rather than becoming "nothing listens"
	}
	ls := slices.Clone(seen.Listeners)
	slices.SortFunc(ls, func(x, y edgeproto.Listener) int {
		return cmp.Or(strings.Compare(x.Protocol, y.Protocol), cmp.Compare(x.Port, y.Port),
			strings.Compare(x.Address, y.Address), strings.Compare(x.Process, y.Process))
	})
	ls = slices.CompactFunc(ls, func(x, y edgeproto.Listener) bool {
		return x.Protocol == y.Protocol && x.Port == y.Port && x.Address == y.Address && x.Process == y.Process
	})
	attr := make([]map[string]any, 0, len(ls))
	for _, l := range ls {
		attr = append(attr, map[string]any{"protocol": l.Protocol, "address": l.Address, "port": int(l.Port), "process": l.Process})
		subtype, _, ok := MiddlewareForProcess(l.Process)
		if !ok {
			continue
		}
		key := l.Protocol + "/" + strconv.Itoa(int(l.Port))
		ref := "mw:" + key
		addr := l.Address
		if a, ok := parseIP(l.Address); ok {
			addr = netip.AddrPortFrom(a, l.Port).String()
		} else {
			addr = l.Address + ":" + strconv.Itoa(int(l.Port))
		}
		b.node(Node{Ref: ref, Kind: KindMiddleware, Key: key, Owner: self.Ref,
			Name:  fmt.Sprintf("%s@%s:%d", subtype, host.Name, l.Port),
			Attrs: map[string]any{AttrSubtype: subtype, AttrAddress: addr}})
		b.edge(ref, self.Ref, RunsOn, map[string]any{"via": "listen", "port": int(l.Port), "process": l.Process})
	}
	self.Attrs["listeners"] = attr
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

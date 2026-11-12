package discover

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

// FromSNMP derives network devices, their interfaces and the links between them and their
// neighbors from the devices one scan walked. The devices are interpreted together: a MAC that
// several switches learned is attached to the port closest to it.
//
// The approach follows what LibreNMS and NetDisco describe in their documentation (LLDP / CDP
// for links between devices, the bridge forwarding table for what hangs off access ports); the
// code is our own.
func FromSNMP(reporter string, devices []edgeproto.SNMPDevice) Observation {
	s := &snmpScan{b: newBuilder(SourceSNMP, reporter)}
	s.index(devices)
	s.deviceNodes()
	s.neighbors()
	s.emitLinks()
	s.bridging()
	s.tableNotes()
	return s.b.finish()
}

// snmpDev is one walked device with the lookups the rules need.
type snmpDev struct {
	d       *edgeproto.SNMPDevice
	ref     string
	name    string
	ifs     map[int]*edgeproto.SNMPInterface
	byName  map[string]int // lower-case ifName -> ifIndex
	byDescr map[string]int // lower-case ifDescr -> ifIndex
	bridge  map[int]int    // dot1dBasePort -> ifIndex
	macs    map[string]bool
	ips     map[string]bool
	host    string // normalized sysName
	ifRefs  map[int]string
	ifKeys  map[string]int
}

// linkEnd is one end of a link between devices: a walked device (dev >= 0) with the interface
// when known, or a neighbor outside the scan (ext, the Ref of its node).
type linkEnd struct {
	dev     int
	ifIndex int    // 0 when the port could not be resolved to an interface
	port    string // what the report called the port, used when ifIndex is 0
	ext     string
}

type link struct {
	a, b linkEnd
	via  string
	// The neighbor as announced, to tell whether an LLDP and a CDP report on one port are one device.
	hosts []string
	ips   []string
	node  *Node // the node of a neighbor outside the scan, added only if the link is kept
}

type portID struct{ dev, ifIndex int }

type snmpScan struct {
	b       *builder
	devs    []*snmpDev
	byMAC   map[string]int
	byHost  map[string]int
	byIP    map[string]int
	links   []*link
	linked  map[portID]bool // ports that lead to another device: their FDB is ignored
	extRefs map[Alias]string
	arp     map[string][]string // mac -> IPs, from every device's ARP table
}

func (s *snmpScan) index(devices []edgeproto.SNMPDevice) {
	s.byMAC, s.byHost, s.byIP = map[string]int{}, map[string]int{}, map[string]int{}
	s.linked, s.extRefs = map[portID]bool{}, map[Alias]string{}
	refs := map[string]bool{}
	for i := range devices {
		d := &devices[i]
		v := &snmpDev{d: d, ifs: map[int]*edgeproto.SNMPInterface{}, byName: map[string]int{},
			byDescr: map[string]int{}, bridge: map[int]int{}, macs: map[string]bool{}, ips: map[string]bool{},
			ifRefs: map[int]string{}, ifKeys: map[string]int{}}
		v.ref = "dev:" + d.Address
		if refs[v.ref] {
			v.ref += "#" + strconv.Itoa(i)
		}
		refs[v.ref] = true
		for j := range d.Interfaces {
			it := &d.Interfaces[j]
			if _, dup := v.ifs[it.Index]; dup || it.Index <= 0 {
				continue
			}
			v.ifs[it.Index] = it
			if n := strings.ToLower(it.Name); n != "" {
				if _, dup := v.byName[n]; !dup {
					v.byName[n] = it.Index
				}
			}
			if n := strings.ToLower(it.Descr); n != "" {
				if _, dup := v.byDescr[n]; !dup {
					v.byDescr[n] = it.Index
				}
			}
			if mac, ok := normMAC(it.MAC); ok && !virtualIface(ifLabel(it)) {
				v.macs[mac] = true
			}
		}
		if mac, ok := normMAC(d.LLDPChassisID); ok {
			v.macs[mac] = true
		}
		for _, bp := range d.BridgePorts {
			if _, dup := v.bridge[bp.Port]; !dup {
				v.bridge[bp.Port] = bp.IfIndex
			}
		}
		for _, a := range d.Addresses {
			if it := v.ifs[a.IfIndex]; it != nil && virtualIface(ifLabel(it)) {
				continue
			}
			if ip, ok := normIP(a.IP); ok {
				v.ips[ip] = true
			}
		}
		if ip, ok := normIP(hostOf(d.Address)); ok {
			v.ips[ip] = true
		}
		v.host, _ = normHostname(d.SysName)
		v.name = strings.TrimSpace(d.SysName)
		if v.name == "" {
			v.name = hostOf(d.Address)
		}
		s.devs = append(s.devs, v)
		for mac := range v.macs {
			if _, dup := s.byMAC[mac]; !dup {
				s.byMAC[mac] = i
			}
		}
		for ip := range v.ips {
			if _, dup := s.byIP[ip]; !dup {
				s.byIP[ip] = i
			}
		}
		if v.host != "" {
			if _, dup := s.byHost[v.host]; !dup {
				s.byHost[v.host] = i
			}
		}
	}
}

func ifLabel(it *edgeproto.SNMPInterface) string {
	if it.Name != "" {
		return it.Name
	}
	return it.Descr
}

var (
	reFirewall  = regexp.MustCompile(`(?i)\b(firewall|fortigate|fortios|pan-os|palo alto|asa|adaptive security appliance|sonicwall|sophos|check ?point|srx)\b`)
	reAP        = regexp.MustCompile(`(?i)\b(wireless|access point|aironet|wlan|ap)\b`)
	reNetVendor = regexp.MustCompile(`(?i)\b(cisco|juniper|junos|huawei|h3c|comware|arista|aruba|procurve|extreme|mikrotik|routeros|ruijie|zte|fortinet|netgear|tp-link|ubiquiti|edgeos|vyos|nx-os|vrp|switch|switching|router|routing)\b`)
	reHostOS    = regexp.MustCompile(`(?i)\b(linux|windows)\b`)
)

// classify decides kind and subtype of a walked device from sysServices, its bridge tables and
// sysDescr. Servers routinely set the layer-3 bit of sysServices (Windows reports 76), so a
// Linux / Windows sysDescr without bridge tables or a network vendor's mark is a host whatever
// the layer-3 bit says. Anything else SNMP answers for is taken to be a network device.
func classify(d *edgeproto.SNMPDevice) (Kind, string) {
	var l2, l3 bool
	if d.SysServices != nil {
		l2, l3 = *d.SysServices&2 != 0, *d.SysServices&4 != 0
	}
	bridge := len(d.BridgePorts) > 0 || len(d.FDB) > 0
	desc := d.SysDescr
	fw, ap := reFirewall.MatchString(desc), reAP.MatchString(desc)
	vendor := fw || ap || reNetVendor.MatchString(desc)
	if reHostOS.MatchString(desc) && !bridge && !vendor && !l2 {
		return KindHost, ""
	}
	sub := ""
	switch {
	case fw:
		sub = "firewall"
	case ap:
		sub = "ap"
	case bridge && l3:
		sub = "l3-switch"
	case bridge:
		sub = "switch"
	case l3:
		sub = "router"
	}
	return KindNetworkDevice, sub
}

// neighborKind guesses what an announced neighbor outside the scan is from its description.
func neighborKind(descr string) Kind {
	if reHostOS.MatchString(descr) && !reNetVendor.MatchString(descr) && !reFirewall.MatchString(descr) {
		return KindHost
	}
	return KindNetworkDevice
}

func (s *snmpScan) deviceNodes() {
	for _, v := range s.devs {
		d := v.d
		kind, sub := classify(d)
		n := Node{Ref: v.ref, Kind: kind, Name: v.name}
		for mac := range v.macs {
			n.Aliases = append(n.Aliases, Alias{AliasMAC, mac})
		}
		for ip := range v.ips {
			n.Aliases = append(n.Aliases, Alias{AliasIP, ip})
		}
		if v.host != "" {
			n.Aliases = append(n.Aliases, Alias{AliasHostname, v.host})
		}
		n.Attrs = map[string]any{AttrAddress: d.Address, AttrIPs: sortedSet(v.ips), AttrMACs: sortedSet(v.macs)}
		if sub != "" {
			n.Attrs[AttrSubtype] = sub
		}
		if d.SysDescr != "" {
			n.Attrs[AttrDescription] = d.SysDescr
		}
		if d.SysObjectID != "" {
			n.Attrs["sys_object_id"] = d.SysObjectID
		}
		if d.Interfaces != nil {
			n.Attrs["interface_count"] = len(d.Interfaces)
		}
		s.b.node(n)
	}
}

// ifNode returns the Ref of interface ifIndex of device v, adding its node and its belongs_to
// edge on first use. ok is false when the device has no such interface.
func (s *snmpScan) ifNode(v *snmpDev, ifIndex int) (string, bool) {
	if ref, ok := v.ifRefs[ifIndex]; ok {
		return ref, true
	}
	it := v.ifs[ifIndex]
	if it == nil {
		return "", false
	}
	key := strings.TrimSpace(it.Name)
	if key == "" {
		key = strings.TrimSpace(it.Descr)
	}
	if other, taken := v.ifKeys[key]; key == "" || (taken && other != ifIndex) {
		key = "if" + strconv.Itoa(ifIndex)
	}
	v.ifKeys[key] = ifIndex
	ref := v.ref + "/if:" + strconv.Itoa(ifIndex)
	attrs := map[string]any{"if_index": ifIndex}
	if it.Alias != "" {
		attrs["alias"] = it.Alias
	}
	if mac, ok := normMAC(it.MAC); ok {
		attrs["mac"] = mac
	}
	if it.OperUp != nil {
		attrs["oper_up"] = *it.OperUp
	}
	if it.SpeedMbps != nil {
		attrs["speed_mbps"] = *it.SpeedMbps
	}
	s.b.node(Node{Ref: ref, Kind: KindInterface, Key: key, Owner: v.ref, Name: key, Attrs: attrs})
	s.b.edge(ref, v.ref, BelongsTo, nil)
	v.ifRefs[ifIndex] = ref
	return ref, true
}

// lldpLocal maps lldpRemLocalPortNum to an ifIndex. The LLDP port number is its own numbering
// and devices disagree on how it relates to ifIndex, so try in order: the local port's id when
// it is an interface name, its description against ifDescr / ifName, the number as an ifIndex,
// the number as a bridge port. label is the raw description when nothing maps.
func (v *snmpDev) lldpLocal(portNum int) (ifIndex int, label string) {
	var lp *edgeproto.SNMPLLDPPort
	for i := range v.d.LLDPPorts {
		if v.d.LLDPPorts[i].PortNum == portNum {
			lp = &v.d.LLDPPorts[i]
			break
		}
	}
	if lp != nil {
		if lp.PortIDType == "ifname" && lp.PortID != "" {
			if i, ok := v.byName[strings.ToLower(lp.PortID)]; ok {
				return i, ""
			}
		}
		if d := strings.ToLower(lp.PortDescr); d != "" {
			if i, ok := v.byDescr[d]; ok {
				return i, ""
			}
			if i, ok := v.byName[d]; ok {
				return i, ""
			}
		}
	}
	if _, ok := v.ifs[portNum]; ok {
		return portNum, ""
	}
	if i, ok := v.bridge[portNum]; ok {
		if _, ok := v.ifs[i]; ok {
			return i, ""
		}
	}
	switch {
	case lp != nil && lp.PortDescr != "":
		return 0, lp.PortDescr
	case lp != nil && lp.PortID != "":
		return 0, lp.PortID
	}
	return 0, "port " + strconv.Itoa(portNum)
}

// resolvePort finds the interface a neighbor announced as its port, by name or description.
func (v *snmpDev) resolvePort(names ...string) int {
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		if i, ok := v.byName[n]; ok {
			return i
		}
		if i, ok := v.byDescr[n]; ok {
			return i
		}
	}
	return 0
}

// scanned finds the walked device an announcement is about: by a MAC that is one of its
// interfaces or its chassis id, by its name, or by one of its addresses.
func (s *snmpScan) scanned(macs, hosts, ips []string) int {
	for _, m := range macs {
		if i, ok := s.byMAC[m]; ok {
			return i
		}
	}
	for _, h := range hosts {
		if i, ok := s.byHost[h]; ok {
			return i
		}
		for i, v := range s.devs {
			if sameHost(v.host, h) {
				return i
			}
		}
	}
	for _, ip := range ips {
		if i, ok := s.byIP[ip]; ok {
			return i
		}
	}
	return -1
}

// extRef prefers MAC identities; shared default names or addresses must not collapse devices
// with different MACs, or attach a MAC-less report to an identified device.
func (s *snmpScan) extRef(n *Node) {
	hasMAC := slices.ContainsFunc(n.Aliases, func(a Alias) bool { return a.Type == AliasMAC })
	for _, a := range n.Aliases {
		if (a.Type == AliasMAC) != hasMAC {
			continue
		}
		if ref, ok := s.extRefs[a]; ok {
			n.Ref = ref
			break
		}
	}
	for _, a := range n.Aliases {
		if (a.Type == AliasMAC) != hasMAC {
			continue
		}
		if _, ok := s.extRefs[a]; !ok {
			s.extRefs[a] = n.Ref
		}
	}
}

func (s *snmpScan) neighbors() {
	for i, v := range s.devs {
		var lldp []*link
		anonLLDP, anonCDP := 0, 0
		for _, n := range v.d.LLDPNeighbors {
			ifIndex, label := v.lldpLocal(n.LocalPortNum)
			l := &link{a: linkEnd{dev: i, ifIndex: ifIndex, port: label}, via: "lldp"}
			var macs []string
			if n.ChassisIDType == "mac" {
				if mac, ok := normMAC(n.ChassisID); ok {
					macs = append(macs, mac)
				}
			}
			if h, ok := normHostname(n.SysName); ok {
				l.hosts = append(l.hosts, h)
			}
			for _, m := range n.ManagementAddresses {
				if ip, ok := normIP(m); ok {
					l.ips = append(l.ips, ip)
				}
			}
			toPort := lldpPortLabel(n.PortID, n.PortIDType, n.PortDescr)
			if j := s.scanned(macs, l.hosts, l.ips); j >= 0 {
				l.b = linkEnd{dev: j, ifIndex: s.devs[j].resolvePort(n.PortID, n.PortDescr), port: toPort}
			} else {
				nb, ok := lldpNeighborNode(neighborKind(n.SysDescr), n.ChassisID, n.ChassisIDType, n.SysName, n.ManagementAddresses)
				if !ok {
					anonLLDP++
					continue
				}
				s.extRef(&nb)
				l.node, l.b = &nb, linkEnd{dev: -1, ext: nb.Ref, port: toPort}
			}
			lldp = append(lldp, l)
		}
		s.links = append(s.links, lldp...)

		for _, n := range v.d.CDPNeighbors {
			l := &link{a: linkEnd{dev: i}, via: "cdp"}
			if _, ok := v.ifs[n.IfIndex]; ok {
				l.a.ifIndex = n.IfIndex
			} else {
				l.a.port = "if" + strconv.Itoa(n.IfIndex)
			}
			id := n.DeviceID
			if k := strings.IndexByte(id, '('); k >= 0 {
				id = id[:k] // "sw1.corp(FOC1234X0AB)": the serial number is not part of the name
			}
			if h, ok := normHostname(id); ok {
				l.hosts = append(l.hosts, h)
			}
			if ip, ok := normIP(n.Address); ok {
				l.ips = append(l.ips, ip)
			}
			if j := s.scanned(nil, l.hosts, l.ips); j >= 0 {
				l.b = linkEnd{dev: j, ifIndex: s.devs[j].resolvePort(n.DevicePort), port: n.DevicePort}
			} else {
				nb := Node{Kind: neighborKind(n.Platform), Weak: true, Name: strings.TrimSpace(id)}
				for _, h := range l.hosts {
					nb.Aliases = append(nb.Aliases, Alias{AliasHostname, h})
					nb.Ref = "nb:hostname:" + h
				}
				for _, ip := range l.ips {
					nb.Aliases = append(nb.Aliases, Alias{AliasIP, ip})
					if nb.Ref == "" {
						nb.Ref = "nb:ip:" + ip
					}
				}
				if nb.Ref == "" {
					anonCDP++
					continue
				}
				if nb.Name == "" {
					nb.Name = l.ips[0]
				}
				s.extRef(&nb)
				l.node, l.b = &nb, linkEnd{dev: -1, ext: nb.Ref, port: n.DevicePort}
			}
			if slices.ContainsFunc(lldp, func(o *link) bool { return sameLocalPort(o.a, l.a) && sameNeighbor(o, l) }) {
				continue // the LLDP report of the same cable says the same, and says it better
			}
			s.links = append(s.links, l)
		}
		for _, u := range []struct {
			protocol string
			count    int
		}{{"lldp", anonLLDP}, {"cdp", anonCDP}} {
			if u.count > 0 {
				s.b.note("neighbor_unidentified", map[string]any{"device": v.name, "protocol": u.protocol, "count": u.count})
			}
		}
	}
}

func sameLocalPort(x, y linkEnd) bool {
	if x.ifIndex != 0 || y.ifIndex != 0 {
		return x.ifIndex == y.ifIndex
	}
	return x.port == y.port
}

// sameNeighbor tells whether two reports from one port are about one device.
func sameNeighbor(x, y *link) bool {
	if x.b.dev >= 0 || y.b.dev >= 0 {
		return x.b.dev == y.b.dev
	}
	if x.b.ext == y.b.ext {
		return true
	}
	for _, h := range x.hosts {
		for _, g := range y.hosts {
			if sameHost(h, g) {
				return true
			}
		}
	}
	for _, ip := range x.ips {
		if slices.Contains(y.ips, ip) {
			return true
		}
	}
	return false
}

// fits says whether two ends can be the same end of one cable: same device, and the same
// interface unless one report could not tell which.
func fits(x, y linkEnd) bool {
	return x.dev == y.dev && (x.ifIndex == 0 || y.ifIndex == 0 || x.ifIndex == y.ifIndex)
}

func fill(x *linkEnd, y linkEnd) {
	if x.ifIndex == 0 && y.ifIndex != 0 {
		x.ifIndex, x.port = y.ifIndex, ""
	}
}

// emitLinks turns the reports into edges. When A reports B and B reports A, the two reports are
// one cable: the first is kept, with the interfaces either report resolved.
func (s *snmpScan) emitLinks() {
	var kept []*link
	for _, l := range s.links {
		merged := false
		if l.b.dev >= 0 {
			for _, k := range kept {
				if k.b.dev < 0 {
					continue
				}
				switch {
				case fits(k.a, l.b) && fits(k.b, l.a):
					fill(&k.a, l.b)
					fill(&k.b, l.a)
					merged = true
				case fits(k.a, l.a) && fits(k.b, l.b):
					fill(&k.a, l.a)
					fill(&k.b, l.b)
					merged = true
				}
				if merged {
					break
				}
			}
		}
		if !merged {
			kept = append(kept, l)
		}
	}
	for _, l := range kept {
		detail := map[string]any{"via": l.via}
		from := s.endRef(l.a, detail, "from_port")
		var to string
		if l.b.dev < 0 {
			to = s.b.node(*l.node).Ref
			if l.b.port != "" {
				detail["to_port"] = l.b.port
			}
		} else {
			to = s.endRef(l.b, detail, "to_port")
		}
		s.b.edge(from, to, Connects, detail)
	}
}

// endRef is the node an end of a link attaches to: the interface when known, else the device,
// with the port as reported recorded under portKey.
func (s *snmpScan) endRef(e linkEnd, detail map[string]any, portKey string) string {
	v := s.devs[e.dev]
	if e.ifIndex != 0 {
		if ref, ok := s.ifNode(v, e.ifIndex); ok {
			s.linked[portID{e.dev, e.ifIndex}] = true
			return ref
		}
	}
	if e.port != "" {
		detail[portKey] = e.port
	}
	return v.ref
}

// bridging attaches the end hosts the bridge forwarding tables reveal.
//
// A port that leads to another device (it has a neighbor) learns everything behind that device;
// a port with one or two MACs is an access port and those MACs are plugged into it. A MAC that
// several switches learned hangs off the access port with the fewest MACs, the one closest to it;
// when two ports tie it is not attached at all rather than attached twice. MACs of the walked
// devices themselves are not end hosts, but they count towards a port's MACs: they are what marks
// a port as leading to another switch.
func (s *snmpScan) bridging() {
	s.arp = map[string][]string{}
	for _, v := range s.devs {
		for _, e := range v.d.ARP {
			if it := v.ifs[e.IfIndex]; it != nil && virtualIface(ifLabel(it)) {
				continue
			}
			ip, okIP := normIP(e.IP)
			mac, okMAC := normMAC(e.MAC)
			if okIP && okMAC && !slices.Contains(s.arp[mac], ip) {
				s.arp[mac] = append(s.arp[mac], ip)
			}
		}
	}
	for _, ips := range s.arp {
		slices.Sort(ips)
	}

	learned := map[portID]map[string]bool{}
	var order []portID
	for i, v := range s.devs {
		for _, e := range v.d.FDB {
			mac, ok := normMAC(e.MAC)
			if !ok {
				continue
			}
			ifIndex, ok := v.bridge[e.Port]
			if !ok && len(v.d.BridgePorts) == 0 {
				ifIndex = e.Port // no dot1dBasePortIfIndex at all: some devices number bridge ports by ifIndex
			}
			if _, exists := v.ifs[ifIndex]; !exists {
				continue
			}
			p := portID{i, ifIndex}
			if learned[p] == nil {
				learned[p] = map[string]bool{}
				order = append(order, p)
			}
			learned[p][mac] = true
		}
	}

	// Where each end-host MAC was learned, on ports that do not lead to another device.
	seenAt := map[string][]portID{}
	for _, p := range order {
		if s.linked[p] {
			continue
		}
		for mac := range learned[p] {
			if _, infra := s.byMAC[mac]; !infra {
				seenAt[mac] = append(seenAt[mac], p)
			}
		}
	}
	for _, mac := range sortedKeys(seenAt) {
		best, tie := portID{}, false
		bestN := -1
		for _, p := range seenAt[mac] {
			n := len(learned[p])
			switch {
			case bestN < 0 || n < bestN:
				best, bestN, tie = p, n, false
			case n == bestN:
				tie = true
			}
		}
		if tie || bestN > 2 {
			continue
		}
		from, ok := s.ifNode(s.devs[best.dev], best.ifIndex)
		if !ok {
			continue
		}
		s.b.edge(from, s.endHost(mac), Connects, map[string]any{"via": "fdb"})
	}

	// Ports with many MACs get no edges; where the port has a node anyway, say how many it learned.
	for _, p := range order {
		if n := len(learned[p]); n > 2 {
			if ref, ok := s.devs[p.dev].ifRefs[p.ifIndex]; ok {
				s.b.nodes[ref].Attrs["fdb_macs"] = n
			}
		}
	}
}

// endHost is the node of a MAC found on an access port, with the IPs any ARP table pairs with it.
// A MAC that is also an LLDP / CDP neighbor's is that neighbor's node.
func (s *snmpScan) endHost(mac string) string {
	if ref, ok := s.extRefs[Alias{AliasMAC, mac}]; ok && s.b.has(ref) {
		return ref
	}
	n := Node{Ref: "mac:" + mac, Kind: KindHost, Name: mac, Weak: true, Aliases: []Alias{{AliasMAC, mac}}}
	for _, ip := range s.arp[mac] {
		n.Aliases = append(n.Aliases, Alias{AliasIP, ip})
	}
	if ips := s.arp[mac]; len(ips) > 0 {
		n.Name = ips[0]
	}
	return s.b.node(n).Ref
}

func (s *snmpScan) tableNotes() {
	for _, v := range s.devs {
		for _, k := range sortedKeys(v.d.Missing) {
			s.b.note("table_missing", map[string]any{"device": v.name, "table": k, "detail": v.d.Missing[k]})
		}
		for _, table := range v.d.Truncated {
			s.b.note("table_truncated", map[string]any{"device": v.name, "table": table})
		}
	}
}

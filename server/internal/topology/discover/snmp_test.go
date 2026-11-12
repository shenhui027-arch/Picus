package discover

import (
	"testing"

	"picus/internal/edgeproto"
)

const (
	h1MAC = "52:54:00:00:00:01"
	h2MAC = "52:54:00:00:00:02"
	h3MAC = "52:54:00:00:00:03"
)

func up() *bool { return ptr(true) }

// campus is a core switch and an access switch that see each other over LLDP. The access switch
// has three access ports with one host each; the host on port 3 runs lldpd and announces itself.
// The core's port towards the access switch learned every MAC behind it.
func campus() []edgeproto.SNMPDevice {
	core := edgeproto.SNMPDevice{
		Address: "10.0.0.1:161", SysName: "core-sw", SysDescr: "Cisco IOS Software, C9300 Software",
		SysObjectID: "1.3.6.1.4.1.9.1.2494", SysServices: ptr(6),
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "Gi1/0/1", Descr: "GigabitEthernet1/0/1", Alias: "to acc-sw", MAC: "00:00:0c:00:01:01", OperUp: up(), SpeedMbps: ptr(int64(1000))},
			{Index: 2, Name: "Gi1/0/2", Descr: "GigabitEthernet1/0/2", MAC: "00:00:0c:00:01:02"},
			{Index: 3, Name: "Vl10", Descr: "Vlan10", MAC: "00:00:0c:00:01:ff"},
		},
		Addresses:     []edgeproto.SNMPAddress{{IP: "10.0.0.1", IfIndex: 3}},
		LLDPChassisID: "00:00:0c:00:01:00",
		LLDPPorts:     []edgeproto.SNMPLLDPPort{{PortNum: 501, PortID: "Gi1/0/1", PortIDType: "ifname", PortDescr: "uplink"}},
		LLDPNeighbors: []edgeproto.SNMPLLDPNeighbor{{
			LocalPortNum: 501, ChassisID: "00:e0:fc:00:02:00", ChassisIDType: "mac",
			PortID: "GigabitEthernet0/24", PortIDType: "ifname", SysName: "acc-sw.corp.example",
		}},
		CDPNeighbors: []edgeproto.SNMPCDPNeighbor{},
		BridgePorts:  []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}, {Port: 2, IfIndex: 2}},
		FDB: []edgeproto.SNMPFDBEntry{
			{MAC: h1MAC, Port: 1, VLAN: 10}, {MAC: h2MAC, Port: 1, VLAN: 10}, {MAC: h3MAC, Port: 1, VLAN: 10},
			{MAC: h1MAC, Port: 1, VLAN: 20}, // the same MAC in another VLAN is still one MAC
			{MAC: "00:e0:fc:00:02:18", Port: 1, VLAN: 10},
		},
		ARP: []edgeproto.SNMPARPEntry{
			{IP: "10.0.0.11", MAC: h1MAC, IfIndex: 3},
			{IP: "10.0.0.12", MAC: h2MAC, IfIndex: 3},
			{IP: "10.0.0.2", MAC: "00:e0:fc:00:02:00", IfIndex: 3},
		},
	}
	access := edgeproto.SNMPDevice{
		Address: "10.0.0.2:161", SysName: "acc-sw.corp.example",
		SysDescr:    "Huawei Versatile Routing Platform Software VRP (R) software, S5735",
		SysServices: ptr(2),
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "GE0/1", Descr: "GigabitEthernet0/1", MAC: "00:e0:fc:00:02:01"},
			{Index: 2, Name: "GE0/2", Descr: "GigabitEthernet0/2", MAC: "00:e0:fc:00:02:02"},
			{Index: 3, Name: "GE0/3", Descr: "GigabitEthernet0/3", MAC: "00:e0:fc:00:02:03"},
			{Index: 4, Name: "GE0/4", Descr: "GigabitEthernet0/4", MAC: "00:e0:fc:00:02:04"},
			{Index: 24, Name: "GE0/24", Descr: "GigabitEthernet0/24", MAC: "00:e0:fc:00:02:18"},
		},
		LLDPChassisID: "00:e0:fc:00:02:00",
		LLDPPorts: []edgeproto.SNMPLLDPPort{
			{PortNum: 3, PortID: "3", PortIDType: "local", PortDescr: "GigabitEthernet0/3"},
			{PortNum: 24, PortID: "24", PortIDType: "local", PortDescr: "GigabitEthernet0/24"},
		},
		LLDPNeighbors: []edgeproto.SNMPLLDPNeighbor{
			{LocalPortNum: 24, ChassisID: "00:00:0c:00:01:00", ChassisIDType: "mac", PortID: "Gi1/0/1", PortIDType: "ifname", SysName: "core-sw"},
			{LocalPortNum: 3, ChassisID: h3MAC, ChassisIDType: "mac", PortID: h3MAC, PortIDType: "mac", PortDescr: "eth0",
				SysName: "db-01", SysDescr: "Linux db-01 6.1.0-18-amd64", ManagementAddresses: []string{"10.0.0.13"}},
		},
		BridgePorts: []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}, {Port: 2, IfIndex: 2}, {Port: 3, IfIndex: 3}, {Port: 4, IfIndex: 4}, {Port: 24, IfIndex: 24}},
		FDB: []edgeproto.SNMPFDBEntry{
			{MAC: h1MAC, Port: 1}, {MAC: h2MAC, Port: 2}, {MAC: h3MAC, Port: 3},
			{MAC: "00:00:0c:00:01:01", Port: 24}, {MAC: "00:00:0c:00:01:ff", Port: 24},
			{MAC: "01:80:c2:00:00:00", Port: 4}, // STP multicast: no host
		},
		ARP: []edgeproto.SNMPARPEntry{},
	}
	return []edgeproto.SNMPDevice{core, access}
}

func TestFromSNMPCampus(t *testing.T) {
	o := derive(t, func() Observation { return FromSNMP("campus", campus()) })
	if o.Source != SourceSNMP || o.Reporter != "campus" {
		t.Errorf("source / reporter = %q / %q", o.Source, o.Reporter)
	}

	core := byAlias(t, o, AliasHostname, "core-sw")
	acc := byAlias(t, o, AliasHostname, "acc-sw.corp.example")
	if core.Kind != KindNetworkDevice || core.Weak || core.Attrs[AttrSubtype] != "l3-switch" || core.Name != "core-sw" {
		t.Errorf("core = %+v", core)
	}
	if acc.Kind != KindNetworkDevice || acc.Attrs[AttrSubtype] != "switch" {
		t.Errorf("access = %+v", acc)
	}
	for _, mac := range []string{"00:00:0c:00:01:00", "00:00:0c:00:01:01", "00:00:0c:00:01:02", "00:00:0c:00:01:ff"} {
		if !hasAlias(core, AliasMAC, mac) {
			t.Errorf("core lacks MAC alias %s", mac)
		}
	}
	if !hasAlias(core, AliasIP, "10.0.0.1") || core.Attrs["interface_count"] != 3 ||
		core.Attrs["sys_object_id"] != "1.3.6.1.4.1.9.1.2494" || core.Attrs[AttrAddress] != "10.0.0.1:161" {
		t.Errorf("core attrs / aliases = %v / %v", core.Attrs, core.Aliases)
	}

	// Interfaces only where something is attached: core 1 of 3, access 4 of 5 (GE0/4 has nothing).
	ifs := nodesWhere(o, func(n Node) bool { return n.Kind == KindInterface })
	if len(ifs) != 5 {
		t.Errorf("interface nodes = %d, want 5: %+v", len(ifs), ifs)
	}
	for _, n := range ifs {
		owner := core
		if n.Owner == acc.Ref {
			owner = acc
		}
		mustEdge(t, o, n, owner, BelongsTo)
	}
	coreUp := iface(t, o, core, "Gi1/0/1")
	accUp := iface(t, o, acc, "GE0/24")
	if coreUp.Attrs["if_index"] != 1 || coreUp.Attrs["alias"] != "to acc-sw" || coreUp.Attrs["oper_up"] != true ||
		coreUp.Attrs["speed_mbps"] != int64(1000) || coreUp.Attrs["mac"] != "00:00:0c:00:01:01" {
		t.Errorf("core uplink attrs = %v", coreUp.Attrs)
	}
	if coreUp.Attrs["fdb_macs"] != 4 {
		t.Errorf("core uplink fdb_macs = %v, want 4", coreUp.Attrs["fdb_macs"])
	}

	// One cable, reported from both ends, is one edge between the two interfaces.
	if n := linksBetween(o, coreUp.Ref, accUp.Ref); n != 1 {
		t.Errorf("core-access links = %d, want 1", n)
	}
	if n := linksBetween(o, core.Ref, acc.Ref) + linksBetween(o, core.Ref, accUp.Ref) + linksBetween(o, coreUp.Ref, acc.Ref); n != 0 {
		t.Errorf("the link should not also appear at device level: %d", n)
	}

	// End hosts on access ports, with IPs from the core's ARP table.
	h1 := byAlias(t, o, AliasMAC, h1MAC)
	if h1.Kind != KindHost || !h1.Weak || !hasAlias(h1, AliasIP, "10.0.0.11") || h1.Name != "10.0.0.11" {
		t.Errorf("h1 = %+v", h1)
	}
	if e := mustEdge(t, o, iface(t, o, acc, "GE0/1"), h1, Connects); e.Detail["via"] != "fdb" {
		t.Errorf("fdb detail = %v", e.Detail)
	}
	h2 := byAlias(t, o, AliasMAC, h2MAC)
	mustEdge(t, o, iface(t, o, acc, "GE0/2"), h2, Connects)
	noEdge(t, o, coreUp, h1, Connects)

	// The host that announces itself over LLDP is that neighbor, not also an FDB end host.
	db := byAlias(t, o, AliasMAC, h3MAC)
	if db.Kind != KindHost || !db.Weak || db.Name != "db-01" || !hasAlias(db, AliasHostname, "db-01") || !hasAlias(db, AliasIP, "10.0.0.13") {
		t.Errorf("db-01 = %+v", db)
	}
	e := mustEdge(t, o, iface(t, o, acc, "GE0/3"), db, Connects)
	if e.Detail["via"] != "lldp" || e.Detail["to_port"] != "eth0" {
		t.Errorf("lldp to host detail = %v", e.Detail)
	}
	if n := len(edgesOf(o, db.Ref, Connects)); n != 1 {
		t.Errorf("db-01 has %d links, want 1", n)
	}

	// The switches' own MACs are never end hosts.
	if n := nodesWhere(o, func(n Node) bool { return n.Kind == KindHost && n.Ref != db.Ref && n.Ref != h1.Ref && n.Ref != h2.Ref }); len(n) != 0 {
		t.Errorf("unexpected hosts: %+v", n)
	}
	if len(o.Addresses) != 3 || len(o.Notes) != 0 {
		t.Errorf("addresses / notes = %v / %v", o.Addresses, o.Notes)
	}
}

func lldpTo(port int, name string) edgeproto.SNMPLLDPNeighbor {
	return edgeproto.SNMPLLDPNeighbor{LocalPortNum: port, ChassisID: name, ChassisIDType: "local", PortID: "p", SysName: name}
}

func TestFromSNMPLLDPLocalPort(t *testing.T) {
	sw := edgeproto.SNMPDevice{
		Address: "10.0.0.5:161", SysName: "sw", BridgePorts: []edgeproto.SNMPBridgePort{{Port: 7, IfIndex: 4}},
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "Gi0/1", Descr: "GigabitEthernet0/1"},
			{Index: 2, Name: "Gi0/2", Descr: "GigabitEthernet0/2"},
			{Index: 3, Name: "Gi0/3", Descr: "GigabitEthernet0/3"},
			{Index: 4, Name: "Gi0/4", Descr: "GigabitEthernet0/4"},
			{Index: 10, Name: "Gi0/10", Descr: "GigabitEthernet0/10"},
		},
		LLDPPorts: []edgeproto.SNMPLLDPPort{
			{PortNum: 100, PortID: "gi0/1", PortIDType: "ifname"},                             // 1: id is the ifName
			{PortNum: 101, PortID: "x", PortIDType: "local", PortDescr: "GigabitEthernet0/2"}, // 2: description is the ifDescr
			{PortNum: 102, PortID: "y", PortIDType: "local", PortDescr: "Gi0/3"},              // 2: description is the ifName
			{PortNum: 3, PortID: "Gi0/10", PortIDType: "ifname"},                              // 1 beats 3: number 3 is an ifIndex too
			{PortNum: 55, PortID: "55", PortIDType: "local", PortDescr: "mystery port"},
		},
		LLDPNeighbors: []edgeproto.SNMPLLDPNeighbor{
			lldpTo(100, "n1"), lldpTo(101, "n2"), lldpTo(102, "n3"), lldpTo(10, "n4"), // 3: number is an ifIndex
			lldpTo(7, "n5"), // 4: number is a bridge port
			lldpTo(3, "n6"), lldpTo(55, "n7"), lldpTo(66, "n8"),
		},
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{sw}) })
	dev := byAlias(t, o, AliasHostname, "sw")
	for nb, port := range map[string]string{"n1": "Gi0/1", "n2": "Gi0/2", "n3": "Gi0/3", "n4": "Gi0/10", "n5": "Gi0/4", "n6": "Gi0/10"} {
		n := byAlias(t, o, AliasHostname, nb)
		if n.Kind != KindNetworkDevice || !n.Weak {
			t.Errorf("%s = %+v", nb, n)
		}
		if e := mustEdge(t, o, iface(t, o, dev, port), n, Connects); e.Detail["via"] != "lldp" || e.Detail["to_port"] != "p" {
			t.Errorf("%s detail = %v", nb, e.Detail)
		}
	}
	for nb, label := range map[string]string{"n7": "mystery port", "n8": "port 66"} {
		e := mustEdge(t, o, dev, byAlias(t, o, AliasHostname, nb), Connects)
		if e.Detail["from_port"] != label {
			t.Errorf("%s: unmapped local port recorded as %v, want %q", nb, e.Detail["from_port"], label)
		}
	}
	if n := nodesWhere(o, func(n Node) bool { return n.Kind == KindInterface }); len(n) != 5 {
		t.Errorf("interface nodes = %d, want 5", len(n))
	}
}

func twoSwitches() (a, b edgeproto.SNMPDevice) {
	a = edgeproto.SNMPDevice{
		Address: "10.0.1.1:161", SysName: "a",
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "Gi0/1", Descr: "GigabitEthernet0/1", MAC: "00:aa:00:00:00:01"},
			{Index: 2, Name: "Gi0/2", Descr: "GigabitEthernet0/2", MAC: "00:aa:00:00:00:02"},
		},
	}
	b = edgeproto.SNMPDevice{
		Address: "10.0.1.2:161", SysName: "b",
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "Gi0/1", Descr: "GigabitEthernet0/1", MAC: "00:bb:00:00:00:01"},
			{Index: 2, Name: "Gi0/2", Descr: "GigabitEthernet0/2", MAC: "00:bb:00:00:00:02"},
			{Index: 9, Name: "Gi0/9", Descr: "GigabitEthernet0/9", MAC: "00:bb:00:00:00:09"},
		},
	}
	return a, b
}

func TestFromSNMPNeighborInScanUnresolvedPort(t *testing.T) {
	a, b := twoSwitches()
	a.LLDPNeighbors = []edgeproto.SNMPLLDPNeighbor{
		// matched by name: the chassis id is not a MAC; the port id names no interface of b
		{LocalPortNum: 1, ChassisID: "whatever", ChassisIDType: "local", PortID: "weird-77", PortIDType: "local", SysName: "B"},
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{a, b}) })
	da, db := byAlias(t, o, AliasHostname, "a"), byAlias(t, o, AliasHostname, "b")
	e := mustEdge(t, o, iface(t, o, da, "Gi0/1"), db, Connects)
	if e.Detail["to_port"] != "weird-77" {
		t.Errorf("detail = %v", e.Detail)
	}
	if n := nodesWhere(o, func(n Node) bool { return n.Weak }); len(n) != 0 {
		t.Errorf("a neighbor in the scan is not a weak neighbor node: %+v", n)
	}
}

func TestFromSNMPBothEndsReportMerge(t *testing.T) {
	a, b := twoSwitches()
	// a cannot tell b's port; b can tell a's. Together they name both interfaces.
	a.LLDPNeighbors = []edgeproto.SNMPLLDPNeighbor{
		{LocalPortNum: 1, ChassisID: "00:bb:00:00:00:02", ChassisIDType: "mac", PortID: "17", PortIDType: "local"},
	}
	b.LLDPNeighbors = []edgeproto.SNMPLLDPNeighbor{
		{LocalPortNum: 2, ChassisID: "00:aa:00:00:00:01", ChassisIDType: "mac", PortID: "Gi0/1", PortIDType: "ifname"},
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{a, b}) })
	da, db := byAlias(t, o, AliasHostname, "a"), byAlias(t, o, AliasHostname, "b")
	ia, ib := iface(t, o, da, "Gi0/1"), iface(t, o, db, "Gi0/2")
	if n := linksBetween(o, ia.Ref, ib.Ref); n != 1 {
		t.Errorf("interface links = %d, want 1", n)
	}
	var connects int
	for _, e := range o.Edges {
		if e.Relation == Connects {
			connects++
		}
	}
	if connects != 1 {
		t.Errorf("connects edges = %d, want 1: %+v", connects, o.Edges)
	}
}

func TestFromSNMPCDP(t *testing.T) {
	s, s2 := twoSwitches()
	s.SysName, s2.SysName = "s", "s2"
	s.Interfaces = append(s.Interfaces, edgeproto.SNMPInterface{Index: 3, Name: "Gi0/3", Descr: "GigabitEthernet0/3"})
	s.LLDPNeighbors = []edgeproto.SNMPLLDPNeighbor{
		{LocalPortNum: 1, ChassisID: "r1-local", ChassisIDType: "local", PortID: "Gi0/0", PortIDType: "ifname",
			SysName: "r1", ManagementAddresses: []string{"10.9.9.9"}},
	}
	s.CDPNeighbors = []edgeproto.SNMPCDPNeighbor{
		// the same router on the same port, named fully qualified: LLDP already said it
		{IfIndex: 1, DeviceID: "r1.corp.example(FOC1234X0AB)", DevicePort: "GigabitEthernet0/0", Platform: "cisco ISR4331", Address: "10.9.9.9"},
		{IfIndex: 2, DeviceID: "ap-3.corp(ABC123)", DevicePort: "GigabitEthernet0", Platform: "cisco AIR-AP2802I", Address: "10.9.9.10"},
		// a switch in the scan: interface to interface
		{IfIndex: 3, DeviceID: "s2.corp(SER)", DevicePort: "GigabitEthernet0/9", Platform: "cisco WS-C2960X"},
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{s, s2}) })
	ds, ds2 := byAlias(t, o, AliasHostname, "s"), byAlias(t, o, AliasHostname, "s2")

	r1 := byAlias(t, o, AliasIP, "10.9.9.9")
	if e := mustEdge(t, o, iface(t, o, ds, "Gi0/1"), r1, Connects); e.Detail["via"] != "lldp" {
		t.Errorf("the LLDP report should win: %v", e.Detail)
	}
	if n := nodesWhere(o, func(n Node) bool { return hasAlias(n, AliasHostname, "r1.corp.example") }); len(n) != 0 {
		t.Errorf("the dropped CDP report made a node: %+v", n)
	}

	ap := byAlias(t, o, AliasHostname, "ap-3.corp")
	if ap.Name != "ap-3.corp" || !hasAlias(ap, AliasIP, "10.9.9.10") || !ap.Weak {
		t.Errorf("cdp neighbor = %+v", ap)
	}
	if e := mustEdge(t, o, iface(t, o, ds, "Gi0/2"), ap, Connects); e.Detail["via"] != "cdp" || e.Detail["to_port"] != "GigabitEthernet0" {
		t.Errorf("cdp detail = %v", e.Detail)
	}
	if e := mustEdge(t, o, iface(t, o, ds, "Gi0/3"), iface(t, o, ds2, "Gi0/9"), Connects); e.Detail["via"] != "cdp" {
		t.Errorf("cdp in-scan detail = %v", e.Detail)
	}
}

func TestFromSNMPBridgeTable(t *testing.T) {
	const m1, m2, m3, m4, m5, m6, m7, m8 = "02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:03",
		"02:00:00:00:00:04", "02:00:00:00:00:05", "02:00:00:00:00:06", "02:00:00:00:00:07", "02:00:00:00:00:08"
	a := edgeproto.SNMPDevice{
		Address: "10.0.2.1:161", SysName: "sw-a",
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "p1", MAC: "00:aa:00:00:00:01"}, {Index: 2, Name: "p2"}, {Index: 3, Name: "p3"}, {Index: 4, Name: "p4"},
		},
		BridgePorts: []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}, {Port: 2, IfIndex: 2}, {Port: 3, IfIndex: 3}, {Port: 4, IfIndex: 4}},
		FDB: []edgeproto.SNMPFDBEntry{
			{MAC: m1, Port: 1},
			{MAC: m4, Port: 2},
			{MAC: "00:bb:00:00:00:05", Port: 3}, // sw-b's own interface
			{MAC: m5, Port: 4}, {MAC: m6, Port: 4}, {MAC: m7, Port: 4},
			{MAC: m8, Port: 99}, // a bridge port with no interface
		},
	}
	b := edgeproto.SNMPDevice{
		Address: "10.0.2.2:161", SysName: "sw-b",
		Interfaces:  []edgeproto.SNMPInterface{{Index: 5, Name: "p5", MAC: "00:bb:00:00:00:05"}, {Index: 6, Name: "p6"}},
		BridgePorts: []edgeproto.SNMPBridgePort{{Port: 5, IfIndex: 5}, {Port: 6, IfIndex: 6}},
		FDB: []edgeproto.SNMPFDBEntry{
			{MAC: m1, Port: 5}, {MAC: m2, Port: 5}, {MAC: m3, Port: 5}, // an uplink without LLDP
			{MAC: m4, Port: 6},
		},
		ARP: []edgeproto.SNMPARPEntry{{IP: "10.1.0.11", MAC: m1}, {IP: "10.1.0.1", MAC: m1}},
	}
	// No bridge port table at all: the port number is taken as the ifIndex.
	c := edgeproto.SNMPDevice{
		Address: "10.0.2.3:161", SysName: "sw-c",
		Interfaces: []edgeproto.SNMPInterface{{Index: 9, Name: "p9"}},
		FDB:        []edgeproto.SNMPFDBEntry{{MAC: m8, Port: 9}},
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{a, b, c}) })
	da, dc := byAlias(t, o, AliasHostname, "sw-a"), byAlias(t, o, AliasHostname, "sw-c")

	h1 := byAlias(t, o, AliasMAC, m1)
	if h1.Name != "10.1.0.1" || !hasAlias(h1, AliasIP, "10.1.0.1") || !hasAlias(h1, AliasIP, "10.1.0.11") {
		t.Errorf("m1 = %+v", h1)
	}
	mustEdge(t, o, iface(t, o, da, "p1"), h1, Connects) // closest port: 1 MAC beats 3
	if n := len(edgesOf(o, h1.Ref, Connects)); n != 1 {
		t.Errorf("m1 attached %d times, want once", n)
	}
	mustEdge(t, o, iface(t, o, dc, "p9"), byAlias(t, o, AliasMAC, m8), Connects)

	for _, mac := range []string{m2, m3, m4, m5, m6, m7, "00:bb:00:00:00:05"} {
		if n := nodesWhere(o, func(n Node) bool { return n.Kind == KindHost && hasAlias(n, AliasMAC, mac) }); len(n) != 0 {
			t.Errorf("%s should not be an end host (uplink, tie, crowded port or a switch): %+v", mac, n)
		}
	}
	if n := nodesWhere(o, func(n Node) bool { return n.Kind == KindInterface }); len(n) != 2 {
		t.Errorf("interface nodes = %+v, want sw-a p1 and sw-c p9 only", n)
	}
}

func TestClassify(t *testing.T) {
	bridge := []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}}
	for _, c := range []struct {
		name    string
		d       edgeproto.SNMPDevice
		kind    Kind
		subtype string
	}{
		{"l3 switch", edgeproto.SNMPDevice{SysServices: ptr(6), BridgePorts: bridge}, KindNetworkDevice, "l3-switch"},
		{"switch", edgeproto.SNMPDevice{SysServices: ptr(2), BridgePorts: bridge}, KindNetworkDevice, "switch"},
		{"switch by fdb only", edgeproto.SNMPDevice{FDB: []edgeproto.SNMPFDBEntry{{MAC: h1MAC, Port: 1}}}, KindNetworkDevice, "switch"},
		{"router", edgeproto.SNMPDevice{SysServices: ptr(78), SysDescr: "Cisco IOS XE Software, ISR4331"}, KindNetworkDevice, "router"},
		{"linux server", edgeproto.SNMPDevice{SysServices: ptr(72), SysDescr: "Linux web-01 5.15.0-91-generic #101-Ubuntu SMP x86_64"}, KindHost, ""},
		{"windows server", edgeproto.SNMPDevice{SysServices: ptr(76), SysDescr: "Hardware: Intel64 Family 6 - Software: Windows Version 6.3 (Build 17763)"}, KindHost, ""},
		{"linux-based switch", edgeproto.SNMPDevice{SysDescr: "Cumulus Linux 5.4", BridgePorts: bridge}, KindNetworkDevice, "switch"},
		{"fortigate", edgeproto.SNMPDevice{SysServices: ptr(78), SysDescr: "FortiGate-100F v7.2.5"}, KindNetworkDevice, "firewall"},
		{"asa", edgeproto.SNMPDevice{SysDescr: "Cisco Adaptive Security Appliance Version 9.8(4)"}, KindNetworkDevice, "firewall"},
		{"ap", edgeproto.SNMPDevice{SysDescr: "ArubaOS (MODEL: 515), Version 8.10 wireless"}, KindNetworkDevice, "ap"},
		{"unknown", edgeproto.SNMPDevice{}, KindNetworkDevice, ""},
	} {
		kind, sub := classify(&c.d)
		if kind != c.kind || sub != c.subtype {
			t.Errorf("%s: classify = %s / %q, want %s / %q", c.name, kind, sub, c.kind, c.subtype)
		}
	}
}

func TestFromSNMPHostAndNotes(t *testing.T) {
	d := edgeproto.SNMPDevice{
		Address: "10.0.3.4:161", SysDescr: "Linux files-01 6.1", SysServices: ptr(72),
		Interfaces: []edgeproto.SNMPInterface{
			{Index: 1, Name: "lo", MAC: ""},
			{Index: 2, Name: "eth0", MAC: "52:54:00:03:00:04"},
			{Index: 5, Name: "docker0", MAC: "02:42:11:22:33:44"},
		},
		Addresses: []edgeproto.SNMPAddress{{IP: "127.0.0.1", IfIndex: 1}, {IP: "10.0.3.4", IfIndex: 2}, {IP: "172.17.0.1", IfIndex: 5}},
		ARP: []edgeproto.SNMPARPEntry{
			{IP: "172.17.0.2", MAC: "02:42:ac:11:00:02", IfIndex: 5},
			{IP: "10.0.3.1", MAC: "00:00:5e:00:01:01", IfIndex: 2},
		},
		Missing:      map[string]string{"lldp": "no such object", "fdb": "timeout"},
		FDBTruncated: true,
	}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{d}) })
	if len(o.Nodes) != 1 {
		t.Fatalf("nodes = %+v", o.Nodes)
	}
	n := o.Nodes[0]
	if n.Kind != KindHost || n.Name != "10.0.3.4" || n.Attrs[AttrSubtype] != nil {
		t.Errorf("node = %+v", n)
	}
	if hasAlias(n, AliasIP, "172.17.0.1") || hasAlias(n, AliasMAC, "02:42:11:22:33:44") || hasAlias(n, AliasIP, "127.0.0.1") {
		t.Errorf("aliases from loopback / container bridge: %v", n.Aliases)
	}
	if !hasAlias(n, AliasIP, "10.0.3.4") || !hasAlias(n, AliasMAC, "52:54:00:03:00:04") {
		t.Errorf("aliases = %v", n.Aliases)
	}
	if len(o.Addresses) != 1 || o.Addresses[0].IP != "10.0.3.1" {
		t.Errorf("addresses = %v", o.Addresses)
	}
	if len(o.Notes) != 3 {
		t.Errorf("notes = %v, want two missing tables and the truncated FDB", o.Notes)
	}
	if n := notesWithCode(o, "table_missing"); len(n) != 2 || n[0].Params["table"] != "fdb" || n[0].Params["detail"] != "timeout" {
		t.Errorf("table_missing notes = %v", n)
	}
	if n := notesWithCode(o, "fdb_truncated"); len(n) != 1 || n[0].Params["limit"] != edgeproto.MaxFDBEntries {
		t.Errorf("fdb_truncated notes = %v", n)
	}
	if o := derive(t, func() Observation { return FromSNMP("", nil) }); len(o.Nodes) != 0 || len(o.Edges) != 0 {
		t.Error("no devices, nothing")
	}
}

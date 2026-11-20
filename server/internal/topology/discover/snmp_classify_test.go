package discover

import (
	"testing"

	"picus/internal/edgeproto"
)

// classifyCase is one walked device described by its system group and whether it has bridge tables.
type classifyCase struct {
	descr    string
	services int // -1: sysServices not reported
	bridge   bool
	kind     Kind
	subtype  string
}

// The baseline of how a walked device is classified from sysDescr, sysServices and its bridge
// tables. It covers every keyword the classification knows, word boundaries, the host rule and
// the order firewall > AP > l3-switch > switch > router.
var classifyBaseline = []classifyCase{
	// Firewall keywords win over everything else.
	{"firewall", 0, false, KindNetworkDevice, "firewall"},
	{"FortiGate-100F v7.2.5", 0, false, KindNetworkDevice, "firewall"},
	{"FortiOS 7.4", 0, false, KindNetworkDevice, "firewall"},
	{"Palo Alto Networks PA-3220 series firewall", 0, false, KindNetworkDevice, "firewall"},
	{"PAN-OS 10.2", 0, false, KindNetworkDevice, "firewall"},
	{"palo alto", 0, false, KindNetworkDevice, "firewall"},
	{"Cisco Adaptive Security Appliance Version 9.16", 0, false, KindNetworkDevice, "firewall"},
	{"Cisco ASA 5516-X", 6, true, KindNetworkDevice, "firewall"},
	{"adaptive security appliance", 0, false, KindNetworkDevice, "firewall"},
	{"SonicWALL TZ 370", 0, false, KindNetworkDevice, "firewall"},
	{"Sophos UTM", 0, false, KindNetworkDevice, "firewall"},
	{"Check Point Gaia R81", 0, false, KindNetworkDevice, "firewall"},
	{"checkpoint", 0, false, KindNetworkDevice, "firewall"},
	{"Juniper Networks, Inc. srx 345 internet router", 4, false, KindNetworkDevice, "firewall"},
	{"Juniper Networks, Inc. srx345 internet router", 4, false, KindNetworkDevice, "router"}, // no word boundary in "srx345"
	{"srx", 0, false, KindNetworkDevice, "firewall"},
	{"Linux firewall 5.15", 72, false, KindNetworkDevice, "firewall"},
	{"Linux sophos 4.14", 72, false, KindNetworkDevice, "firewall"},
	{"wireless firewall", 0, false, KindNetworkDevice, "firewall"},

	// Access points.
	{"Wireless controller", 0, false, KindNetworkDevice, "ap"},
	{"Access Point 802.11ax", 0, false, KindNetworkDevice, "ap"},
	{"Cisco Aironet 2800 Series", 6, true, KindNetworkDevice, "ap"},
	{"aironet", 0, false, KindNetworkDevice, "ap"},
	{"WLAN AP 6", 0, false, KindNetworkDevice, "ap"},
	{"wlan", 0, false, KindNetworkDevice, "ap"},
	{"AP", 0, false, KindNetworkDevice, "ap"},
	{"Linux AP 3.10", 72, false, KindNetworkDevice, "ap"},
	{"Huawei AirEngine wireless access point", 2, true, KindNetworkDevice, "ap"},

	// Network vendors and words: never a host, subtype from bridge tables and sysServices.
	{"Cisco IOS Software, C9300 Software", 6, true, KindNetworkDevice, "l3-switch"},
	{"Juniper Networks EX4300", 2, true, KindNetworkDevice, "switch"},
	{"JUNOS 21.4R3", 4, false, KindNetworkDevice, "router"},
	{"Huawei Versatile Routing Platform Software", 0, false, KindNetworkDevice, ""},
	{"H3C Comware Platform Software", 2, true, KindNetworkDevice, "switch"},
	{"comware", 0, false, KindNetworkDevice, ""},
	{"Arista Networks EOS version 4.28", 6, true, KindNetworkDevice, "l3-switch"},
	{"Aruba JL256A 2930F", 2, true, KindNetworkDevice, "switch"},
	{"HP ProCurve J9772A", 2, true, KindNetworkDevice, "switch"},
	{"Extreme Networks X440-G2", 2, true, KindNetworkDevice, "switch"},
	{"MikroTik RouterOS 7.11", 4, false, KindNetworkDevice, "router"},
	{"RouterOS CCR2004", 0, false, KindNetworkDevice, ""},
	{"Ruijie Networks RG-S5750", 2, true, KindNetworkDevice, "switch"},
	{"ZTE ZXR10 5960", 6, true, KindNetworkDevice, "l3-switch"},
	{"Fortinet FortiSwitch-148F", 2, true, KindNetworkDevice, "switch"},
	{"NETGEAR M4300", 2, true, KindNetworkDevice, "switch"},
	{"TP-Link JetStream T2600G", 2, true, KindNetworkDevice, "switch"},
	{"Ubiquiti UniFi Switch", 2, true, KindNetworkDevice, "switch"},
	{"EdgeOS v2.0.9", 4, false, KindNetworkDevice, "router"},
	{"VyOS 1.4", 4, false, KindNetworkDevice, "router"},
	{"Cisco NX-OS(tm) n9000", 6, true, KindNetworkDevice, "l3-switch"},
	{"VRP (R) software", 0, false, KindNetworkDevice, ""},
	{"switch", 0, false, KindNetworkDevice, ""},
	{"Layer 3 switching platform", 0, false, KindNetworkDevice, ""},
	{"router", 0, false, KindNetworkDevice, ""},
	{"routing engine", 0, false, KindNetworkDevice, ""},
	{"Linux cisco 3.10", 72, false, KindNetworkDevice, ""},
	{"Linux vyos 6.6", 72, false, KindNetworkDevice, ""},
	{"Linux 5.10 switch", 72, false, KindNetworkDevice, ""},
	{"Windows router", 76, false, KindNetworkDevice, "router"},

	// Hosts: Linux / Windows without bridge tables, a vendor's mark or the layer-2 bit.
	{"Linux files-01 6.1", 72, false, KindHost, ""},
	{"Linux db-01 6.1.0-18-amd64 #1 SMP", -1, false, KindHost, ""},
	{"Hardware: Intel64 Family 6 - Software: Windows Version 6.3", 76, false, KindHost, ""},
	{"WINDOWS", 4, false, KindHost, ""},
	{"linux-based appliance", 0, false, KindHost, ""},
	{"Linux 5.15 with bridge", 72, true, KindNetworkDevice, "switch"},
	{"Linux 5.15 l3", 6, true, KindNetworkDevice, "l3-switch"},
	{"Linux 5.15 l2 bit", 2, false, KindNetworkDevice, ""},

	// Word boundaries: a keyword inside a longer word does not count.
	{"Linux Ciscoworks agent", 72, false, KindHost, ""},
	{"Linux apache", 72, false, KindHost, ""},
	{"Linux asap", 72, false, KindHost, ""},
	{"snapshot appliance", 0, false, KindNetworkDevice, ""},
	{"Linuxbox", 72, false, KindNetworkDevice, ""},
	{"Windowsill", 0, false, KindNetworkDevice, ""},

	// No description: bridge tables and sysServices only.
	{"", 6, true, KindNetworkDevice, "l3-switch"},
	{"", 2, true, KindNetworkDevice, "switch"},
	{"", -1, true, KindNetworkDevice, "switch"},
	{"", 4, false, KindNetworkDevice, "router"},
	{"", -1, false, KindNetworkDevice, ""},
	{"Ubuntu 22.04", 72, false, KindNetworkDevice, ""},
}

func TestFromSNMPClassifiesDevicesBaseline(t *testing.T) {
	for _, c := range classifyBaseline {
		t.Run(c.descr, func(t *testing.T) {
			d := edgeproto.SNMPDevice{Address: "10.0.9.1:161", SysName: "dev", SysDescr: c.descr}
			if c.services >= 0 {
				d.SysServices = ptr(c.services)
			}
			if c.bridge {
				d.Interfaces = []edgeproto.SNMPInterface{{Index: 1, Name: "p1"}}
				d.BridgePorts = []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}}
			}
			o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{d}) })
			n := byAlias(t, o, AliasHostname, "dev")
			sub, _ := n.Attrs[AttrSubtype].(string)
			if n.Kind != c.kind || sub != c.subtype {
				t.Errorf("%q services %d bridge %v = %s / %q, want %s / %q", c.descr, c.services, c.bridge, n.Kind, sub, c.kind, c.subtype)
			}
		})
	}
}

// A forwarding table alone counts as a bridge table.
func TestFromSNMPClassifiesFDBOnlyAsBridge(t *testing.T) {
	d := edgeproto.SNMPDevice{Address: "10.0.9.1:161", SysName: "dev", SysDescr: "Linux 5.15", SysServices: ptr(72),
		Interfaces: []edgeproto.SNMPInterface{{Index: 1, Name: "p1"}},
		FDB:        []edgeproto.SNMPFDBEntry{{MAC: "02:00:00:00:00:09", Port: 1}}}
	o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{d}) })
	if n := byAlias(t, o, AliasHostname, "dev"); n.Kind != KindNetworkDevice || n.Attrs[AttrSubtype] != "switch" {
		t.Errorf("node = %+v", n)
	}
}

// The baseline of what an LLDP neighbor outside the scan is taken for, from the description it
// announced. An AP keyword does not make a neighbor a network device; a firewall keyword does.
func TestFromSNMPClassifiesNeighborsBaseline(t *testing.T) {
	cases := []struct {
		descr string
		kind  Kind
	}{
		{"Linux db-01 6.1.0-18-amd64", KindHost},
		{"Windows Server 2022", KindHost},
		{"Debian GNU/Linux 12", KindHost},
		{"Linux AP 3.10", KindHost},
		{"Linux wireless bridge", KindHost},
		{"Linux huawei 4.19", KindNetworkDevice},
		{"Linux switch", KindNetworkDevice},
		{"Linux sophos 4.14", KindNetworkDevice},
		{"Linux firewall", KindNetworkDevice},
		{"Windows srx", KindNetworkDevice},
		{"Linux Ciscoworks", KindHost},
		{"Cisco IOS Software", KindNetworkDevice},
		{"Ubuntu 22.04", KindNetworkDevice},
		{"", KindNetworkDevice},
	}
	for _, c := range cases {
		t.Run(c.descr, func(t *testing.T) {
			sw := edgeproto.SNMPDevice{
				Address: "10.0.9.1:161", SysName: "sw",
				Interfaces: []edgeproto.SNMPInterface{{Index: 1, Name: "p1"}},
				LLDPPorts:  []edgeproto.SNMPLLDPPort{{PortNum: 1, PortID: "p1", PortIDType: "ifname"}},
				LLDPNeighbors: []edgeproto.SNMPLLDPNeighbor{{LocalPortNum: 1, ChassisID: "02:00:00:00:00:77", ChassisIDType: "mac",
					PortID: "eth0", PortIDType: "ifname", SysName: "nb", SysDescr: c.descr}},
			}
			o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{sw}) })
			if n := byAlias(t, o, AliasMAC, "02:00:00:00:00:77"); n.Kind != c.kind {
				t.Errorf("neighbor %q = %s, want %s", c.descr, n.Kind, c.kind)
			}
		})
	}
}

// A vendor profile can hand a product line back to the tables: a FortiSwitch is not the Fortinet
// default (firewall), and with the layer-3 bit it is an L3 switch.
func TestFromSNMPFallbackRuleLeavesItToTheTables(t *testing.T) {
	for _, c := range []struct {
		descr    string
		services int
		subtype  string
	}{
		{"FortiSwitch-448E v7.4", 6, "l3-switch"},
		{"FortiSwitch-148F v7.4", 2, "switch"},
		{"FortiAP-231F", 2, "ap"},
		{"", 6, "firewall"},
	} {
		d := edgeproto.SNMPDevice{Address: "10.0.9.1:161", SysName: "dev", SysDescr: c.descr, SysObjectID: "1.3.6.1.4.1.12356.106.1",
			SysServices: ptr(c.services), Interfaces: []edgeproto.SNMPInterface{{Index: 1, Name: "p1"}},
			BridgePorts: []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}}}
		o := derive(t, func() Observation { return FromSNMP("", []edgeproto.SNMPDevice{d}) })
		if n := byAlias(t, o, AliasHostname, "dev"); n.Attrs[AttrSubtype] != c.subtype || n.Attrs["snmp_profile"] != "fortinet" {
			t.Errorf("%q = %v / %v, want %s", c.descr, n.Attrs[AttrSubtype], n.Attrs["snmp_profile"], c.subtype)
		}
	}
}

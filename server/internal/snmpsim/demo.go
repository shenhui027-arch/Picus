package snmpsim

import "fmt"

// DemoCommunity is the community the demo devices answer to. It is a published demo value, not a secret.
const DemoCommunity = "public"

// Demo returns the simulated network of the demo environment: a core switch and an access switch
// cabled to each other, the demo Edge host and two more demo nodes plugged into the access switch,
// and a printer nobody manages. All names, addresses and MACs are invented (documentation
// enterprise number 32473, locally administered MACs, a private 10.99.0.0/24 network).
func Demo() []*Device {
	var out []*Device
	for _, s := range DemoSwitches() {
		out = append(out, s.Device(DemoCommunity))
	}
	return out
}

// Demo MACs, shared so that the two switches agree with each other and with the demo hosts.
const (
	demoCoreMAC    = "02:d0:c0:01:00:00"
	demoAccessMAC  = "02:d0:ac:11:00:00"
	demoEdgeMAC    = "02:ed:6e:00:00:01" // edge-demo-01, as lldpd on it would report
	demoNode2MAC   = "02:ed:6e:00:00:02"
	demoNode3MAC   = "02:ed:6e:00:00:03"
	demoPrinterMAC = "02:b0:0b:00:00:07" // unmanaged endpoint: no agent, no LLDP
)

// DemoSwitches is the structured description behind Demo, for tests that compare what a reader
// got with what was served.
func DemoSwitches() []Switch {
	return []Switch{demoCore(), demoAccess()}
}

// ports builds Vlan1 plus Gi0/1..Gi0/n. ifIndex values follow the Cisco 10100+n convention, bridge
// port numbers are 1..n, so the two numbering schemes differ as they do on real switches.
func ports(macPrefix string, n int, up map[int]bool, alias map[int]string) []Interface {
	ifs := []Interface{{Index: 1, Name: "Vl1", Descr: "Vlan1", Type: 53, MAC: macPrefix + ":00", Up: true}}
	for i := 1; i <= n; i++ {
		ifs = append(ifs, gi(macPrefix, i, up[i], alias[i]))
	}
	return ifs
}

func gi(macPrefix string, n int, up bool, alias string) Interface {
	return Interface{
		Index: 10100 + n, Name: fmt.Sprintf("Gi0/%d", n), Descr: fmt.Sprintf("GigabitEthernet0/%d", n),
		Alias: alias, Type: 6, MAC: fmt.Sprintf("%s:%02x", macPrefix, n), Up: up, SpeedMbps: 1000, BridgePort: n,
	}
}

func demoCore() Switch {
	ifs := ports("02:d0:c0:01:00", 10,
		map[int]bool{1: true, 2: true},
		map[int]string{1: "to sw-access-11 Gi0/24", 2: "to firewall (not simulated)"})
	return Switch{
		Name:       "sw-core-01",
		Descr:      "Demo L3 switch sw-core-01 (simulated by picus-demo)",
		ObjectID:   "1.3.6.1.4.1.32473.1.1",
		Services:   2 | 4,
		ChassisMAC: demoCoreMAC,
		Interfaces: ifs,
		Addresses:  []Address{{IP: "10.99.0.1", IfIndex: 1}},
		ARP: []ARPEntry{
			{IP: "10.99.0.11", MAC: demoAccessMAC, IfIndex: 1},
			{IP: "10.99.0.77", MAC: demoPrinterMAC, IfIndex: 1},
			{IP: "10.99.0.101", MAC: demoEdgeMAC, IfIndex: 1},
			{IP: "10.99.0.102", MAC: demoNode2MAC, IfIndex: 1},
			{IP: "10.99.0.103", MAC: demoNode3MAC, IfIndex: 1},
		},
		LLDP: []LLDPNeighbor{{
			LocalIf: "Gi0/1", ChassisIDType: "mac", ChassisID: demoAccessMAC,
			PortIDType: "ifname", PortID: "Gi0/24", PortDescr: "GigabitEthernet0/24",
			SysName: "sw-access-11", SysDescr: "Demo L2 switch sw-access-11 (simulated by picus-demo)",
			MgmtAddrs: []string{"10.99.0.11"},
		}},
		Bridge: true,
		// Everything below the access switch is learned on the one port that leads to it.
		FDB: []FDBEntry{
			{MAC: demoAccessMAC, Port: 1}, {MAC: demoPrinterMAC, Port: 1}, {MAC: demoEdgeMAC, Port: 1},
			{MAC: demoNode2MAC, Port: 1}, {MAC: demoNode3MAC, Port: 1},
		},
	}
}

func demoAccess() Switch {
	ifs := ports("02:d0:ac:11:00", 8,
		map[int]bool{3: true, 4: true, 5: true, 7: true},
		map[int]string{3: "edge-demo-01 eth0", 4: "demo-node-02", 5: "demo-node-03", 7: "printer (unmanaged)"})
	ifs = append(ifs, gi("02:d0:ac:11:00", 24, true, "uplink sw-core-01 Gi0/1"))
	host := func(local, mac, name, ip string) LLDPNeighbor {
		return LLDPNeighbor{
			LocalIf: local, ChassisIDType: "mac", ChassisID: mac,
			PortIDType: "mac", PortID: mac, PortDescr: "eth0",
			SysName: name, SysDescr: "Debian GNU/Linux 12 (simulated lldpd, demo data)",
			MgmtAddrs: []string{ip},
		}
	}
	return Switch{
		Name:       "sw-access-11",
		Descr:      "Demo L2 switch sw-access-11 (simulated by picus-demo)",
		ObjectID:   "1.3.6.1.4.1.32473.1.2",
		Services:   2,
		ChassisMAC: demoAccessMAC,
		Interfaces: ifs,
		Addresses:  []Address{{IP: "10.99.0.11", IfIndex: 1}},
		ARP: []ARPEntry{
			{IP: "10.99.0.1", MAC: demoCoreMAC, IfIndex: 1},
			{IP: "10.99.0.77", MAC: demoPrinterMAC, IfIndex: 1},
		},
		LLDP: []LLDPNeighbor{
			{
				LocalIf: "Gi0/24", ChassisIDType: "mac", ChassisID: demoCoreMAC,
				PortIDType: "ifname", PortID: "Gi0/1", PortDescr: "GigabitEthernet0/1",
				SysName: "sw-core-01", SysDescr: "Demo L3 switch sw-core-01 (simulated by picus-demo)",
				MgmtAddrs: []string{"10.99.0.1"},
			},
			host("Gi0/3", demoEdgeMAC, "edge-demo-01", "10.99.0.101"),
			host("Gi0/4", demoNode2MAC, "demo-node-02", "10.99.0.102"),
			host("Gi0/5", demoNode3MAC, "demo-node-03", "10.99.0.103"),
		},
		Bridge: true,
		FDB: []FDBEntry{
			{MAC: demoEdgeMAC, Port: 3},
			{MAC: demoNode2MAC, Port: 4},
			{MAC: demoNode3MAC, Port: 5},
			{MAC: demoPrinterMAC, Port: 7}, // one MAC on an access port, no neighbor: a directly attached endpoint
			// The uplink has learned everything on the far side of the core.
			{MAC: demoCoreMAC, Port: 24},
			{MAC: "02:d0:c0:01:00:01", Port: 24},
			{MAC: "02:a0:00:00:01:01", Port: 24},
			{MAC: "02:a0:00:00:01:02", Port: 24},
			{MAC: "02:a0:00:00:01:03", Port: 24},
		},
	}
}

package snmpsim

// HuaweiSwitch returns a Huawei access switch with LLDP, forwarding and ARP entries.
func HuaweiSwitch() Switch {
	return Switch{
		Name:       "hw-acc-01",
		Descr:      "Huawei Versatile Routing Platform Software VRP (R) software, S5735",
		ObjectID:   "1.3.6.1.4.1.2011.2.23.96",
		Services:   2,
		ChassisMAC: "02:20:11:00:00:00",
		Bridge:     true,
		Interfaces: []Interface{
			{Index: 10, Name: "Vlanif10", Descr: "Vlanif10", Type: 53, MAC: "02:20:11:00:00:00", Up: true},
			{Index: 101, Name: "GE0/0/1", Descr: "GigabitEthernet0/0/1", Type: 6, MAC: "02:20:11:00:00:01", Up: true, SpeedMbps: 1000, BridgePort: 1},
			{Index: 102, Name: "GE0/0/2", Descr: "GigabitEthernet0/0/2", Type: 6, MAC: "02:20:11:00:00:02", Up: true, SpeedMbps: 1000, BridgePort: 2},
		},
		Addresses: []Address{{IP: "192.0.2.11", IfIndex: 10}},
		LLDP: []LLDPNeighbor{{
			LocalIf: "GE0/0/1", ChassisIDType: "mac", ChassisID: "02:09:00:00:00:00",
			PortIDType: "ifname", PortID: "Gi0/1", PortDescr: "GigabitEthernet0/1",
			SysName: "cs-core-01", SysDescr: "Cisco IOS Software, C9300 Software",
			MgmtAddrs: []string{"192.0.2.1"},
		}},
		FDB: []FDBEntry{
			{MAC: "02:09:00:00:00:00", Port: 1, VLAN: 10},
			{MAC: "02:ac:00:00:00:01", Port: 2, VLAN: 10},
		},
		ARP: []ARPEntry{{IP: "192.0.2.7", MAC: "02:ac:00:00:00:01", IfIndex: 10}},
	}
}

// CiscoSwitch returns a Cisco core switch with both CDP and LLDP neighbors.
func CiscoSwitch() Switch {
	return Switch{
		Name:       "cs-core-01",
		Descr:      "Cisco IOS Software, C9300 Software",
		ObjectID:   "1.3.6.1.4.1.9.1.2494",
		Services:   6,
		ChassisMAC: "02:09:00:00:00:00",
		Bridge:     true,
		Interfaces: ports("02:09:00:00:00", 3, map[int]bool{1: true, 2: true, 3: true}, nil),
		Addresses:  []Address{{IP: "192.0.2.1", IfIndex: 1}},
		CDP: []CDPNeighbor{
			{LocalIf: "Gi0/2", DeviceID: "cs-dist-01", DevicePort: "Gi0/24", Platform: "cisco C9300", Address: "192.0.2.2"},
			{LocalIf: "Gi0/3", DeviceID: "cs-ap-01", DevicePort: "GigabitEthernet0", Platform: "cisco AIR-AP2802I", Address: "192.0.2.3"},
		},
		LLDP: []LLDPNeighbor{{
			LocalIf: "Gi0/1", ChassisIDType: "mac", ChassisID: "02:20:11:00:00:00",
			PortIDType: "ifname", PortID: "GE0/0/1", PortDescr: "GigabitEthernet0/0/1",
			SysName: "hw-acc-01", SysDescr: "Huawei Versatile Routing Platform Software VRP (R) software, S5735",
			MgmtAddrs: []string{"192.0.2.11"},
		}},
	}
}

// GenericDevice returns an unrecognized appliance with no bridge tables.
func GenericDevice() Switch {
	return Switch{
		Name:     "acme-01",
		Descr:    "Acme appliance 1.0",
		ObjectID: "1.3.6.1.4.1.32473.7",
		Services: 4,
		Interfaces: []Interface{
			{Index: 1, Name: "eth0", Descr: "Ethernet 0", Type: 6, MAC: "02:ac:00:00:00:01", Up: true, SpeedMbps: 1000},
			{Index: 2, Name: "eth1", Descr: "Ethernet 1", Type: 6, MAC: "02:ac:00:00:00:02", SpeedMbps: 1000},
		},
		Addresses: []Address{{IP: "192.0.2.7", IfIndex: 1}},
		ARP:       []ARPEntry{{IP: "192.0.2.1", MAC: "02:09:00:00:00:00", IfIndex: 1}},
	}
}

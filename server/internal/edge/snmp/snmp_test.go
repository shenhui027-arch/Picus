package snmp_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"picus/internal/edge/snmp"
	"picus/internal/edgeproto"
	"picus/internal/snmpsim"
)

// serve starts a simulated agent on a local UDP port and returns its "127.0.0.1:port" address.
func serve(t *testing.T, d *snmpsim.Device) string {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = snmpsim.Serve(ctx, conn, d) }()
	t.Cleanup(func() { cancel(); <-done })
	return conn.LocalAddr().String()
}

func v2c(community string) edgeproto.SNMPCredential {
	return edgeproto.SNMPCredential{Version: "2c", Community: community}
}

func walk(t *testing.T, addr string) edgeproto.SNMPDevice {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dev, err := snmp.Walk(ctx, edgeproto.SNMPWalkParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity)})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	return dev
}

func TestWalkMatchesDemoDataset(t *testing.T) {
	for _, sw := range snmpsim.DemoSwitches() {
		t.Run(sw.Name, func(t *testing.T) {
			dev := walk(t, serve(t, sw.Device(snmpsim.DemoCommunity)))

			if dev.SysName != sw.Name || dev.SysDescr != sw.Descr || dev.SysObjectID != sw.ObjectID {
				t.Errorf("system group: %q %q %q", dev.SysName, dev.SysDescr, dev.SysObjectID)
			}
			if dev.SysServices == nil || *dev.SysServices != sw.Services {
				t.Errorf("sysServices = %v, want %d", dev.SysServices, sw.Services)
			}
			if len(dev.Missing) != 0 {
				t.Errorf("Missing = %v", dev.Missing)
			}

			// Interfaces.
			if len(dev.Interfaces) != len(sw.Interfaces) {
				t.Fatalf("%d interfaces, want %d", len(dev.Interfaces), len(sw.Interfaces))
			}
			byIndex := map[int]edgeproto.SNMPInterface{}
			for _, i := range dev.Interfaces {
				byIndex[i.Index] = i
			}
			for _, want := range sw.Interfaces {
				got, ok := byIndex[want.Index]
				if !ok {
					t.Errorf("interface %d missing", want.Index)
					continue
				}
				if got.Name != want.Name || got.Descr != want.Descr || got.Alias != want.Alias || got.Type != want.Type || got.MAC != want.MAC {
					t.Errorf("interface %d = %+v, want %+v", want.Index, got, want)
				}
				if got.OperUp == nil || *got.OperUp != want.Up {
					t.Errorf("interface %s oper_up = %v, want %v", want.Name, got.OperUp, want.Up)
				}
				switch {
				case want.SpeedMbps == 0 && got.SpeedMbps != nil:
					t.Errorf("interface %s speed = %d, want none", want.Name, *got.SpeedMbps)
				case want.SpeedMbps > 0 && (got.SpeedMbps == nil || *got.SpeedMbps != int64(want.SpeedMbps)):
					t.Errorf("interface %s speed = %v, want %d", want.Name, got.SpeedMbps, want.SpeedMbps)
				}
			}

			// Addresses and ARP.
			if len(dev.Addresses) != len(sw.Addresses) {
				t.Fatalf("addresses = %+v", dev.Addresses)
			}
			for i, a := range sw.Addresses {
				if dev.Addresses[i].IP != a.IP || dev.Addresses[i].IfIndex != a.IfIndex {
					t.Errorf("address %d = %+v, want %+v", i, dev.Addresses[i], a)
				}
			}
			gotARP := map[string]edgeproto.SNMPARPEntry{}
			for _, e := range dev.ARP {
				gotARP[e.IP] = e
			}
			if len(gotARP) != len(sw.ARP) {
				t.Errorf("ARP = %+v", dev.ARP)
			}
			for _, w := range sw.ARP {
				if g := gotARP[w.IP]; g.MAC != w.MAC || g.IfIndex != w.IfIndex {
					t.Errorf("ARP %s = %+v, want %+v", w.IP, g, w)
				}
			}

			// LLDP: the local chassis id, the local ports and every neighbor with its management address.
			if dev.LLDPChassisID != sw.ChassisMAC {
				t.Errorf("LLDPChassisID = %q, want %q", dev.LLDPChassisID, sw.ChassisMAC)
			}
			bridgePortOf := map[string]int{}
			for _, i := range sw.Interfaces {
				bridgePortOf[i.Name] = i.BridgePort
			}
			portsByNum := map[int]edgeproto.SNMPLLDPPort{}
			for _, p := range dev.LLDPPorts {
				portsByNum[p.PortNum] = p
			}
			for _, i := range sw.Interfaces {
				if i.BridgePort == 0 {
					continue
				}
				if p := portsByNum[i.BridgePort]; p.PortID != i.Name || p.PortIDType != "ifname" || p.PortDescr != i.Descr {
					t.Errorf("LLDP local port %d = %+v", i.BridgePort, p)
				}
			}
			if len(dev.LLDPNeighbors) != len(sw.LLDP) {
				t.Fatalf("%d LLDP neighbors, want %d: %+v", len(dev.LLDPNeighbors), len(sw.LLDP), dev.LLDPNeighbors)
			}
			byName := map[string]edgeproto.SNMPLLDPNeighbor{}
			for _, n := range dev.LLDPNeighbors {
				byName[n.SysName] = n
			}
			for _, want := range sw.LLDP {
				got, ok := byName[want.SysName]
				if !ok {
					t.Errorf("neighbor %s missing", want.SysName)
					continue
				}
				if got.LocalPortNum != bridgePortOf[want.LocalIf] ||
					got.ChassisIDType != want.ChassisIDType || got.ChassisID != want.ChassisID ||
					got.PortIDType != want.PortIDType || got.PortID != want.PortID ||
					got.PortDescr != want.PortDescr || got.SysDescr != want.SysDescr ||
					strings.Join(got.ManagementAddresses, ",") != strings.Join(want.MgmtAddrs, ",") {
					t.Errorf("neighbor %s = %+v, want %+v", want.SysName, got, want)
				}
			}

			// Bridge ports and the forwarding table.
			wantPorts := 0
			for _, i := range sw.Interfaces {
				if i.BridgePort > 0 {
					wantPorts++
				}
			}
			if len(dev.BridgePorts) != wantPorts {
				t.Errorf("bridge ports = %+v", dev.BridgePorts)
			}
			for _, bp := range dev.BridgePorts {
				found := false
				for _, i := range sw.Interfaces {
					found = found || i.BridgePort == bp.Port && i.Index == bp.IfIndex
				}
				if !found {
					t.Errorf("bridge port %+v is not in the data set", bp)
				}
			}
			if len(dev.FDB) != len(sw.FDB) || dev.FDBTruncated {
				t.Fatalf("FDB = %d entries truncated=%v, want %d", len(dev.FDB), dev.FDBTruncated, len(sw.FDB))
			}
			gotFDB := map[string]edgeproto.SNMPFDBEntry{}
			for _, e := range dev.FDB {
				gotFDB[e.MAC] = e
			}
			for _, w := range sw.FDB {
				if g, ok := gotFDB[w.MAC]; !ok || g.Port != w.Port || g.VLAN != 1 {
					t.Errorf("FDB %s = %+v, want port %d vlan 1", w.MAC, g, w.Port)
				}
			}

			// A table the device does not implement is an empty list, not missing.
			if dev.CDPNeighbors == nil || len(dev.CDPNeighbors) != 0 {
				t.Errorf("CDP = %#v, want an empty non-nil list", dev.CDPNeighbors)
			}
		})
	}
}

func TestWalkDecodesSubtypesAndAlternateTables(t *testing.T) {
	sw := snmpsim.Switch{
		Name: "legacy-sw", Descr: "legacy", ObjectID: "1.3.6.1.4.1.32473.9", Services: 2,
		ChassisMAC: "02:00:00:00:00:aa",
		Interfaces: []snmpsim.Interface{
			{Index: 5, Name: "Fa0/1", Descr: "FastEthernet0/1", Type: 6, MAC: "02:00:00:00:00:01", Up: true, SpeedMbps: 100, BridgePort: 1},
			{Index: 6, Name: "Te1/0/1", Descr: "TenGigabitEthernet1/0/1", Type: 6, MAC: "02:00:00:00:00:02", Up: true, SpeedMbps: 10000, BridgePort: 2},
		},
		Bridge: true, LegacyFDB: true,
		FDB: []snmpsim.FDBEntry{{MAC: "02:00:00:00:10:01", Port: 1}, {MAC: "02:00:00:00:10:02", Port: 2}},
		LLDP: []snmpsim.LLDPNeighbor{
			{LocalIf: "Fa0/1", ChassisIDType: "ip", ChassisID: "192.0.2.7", PortIDType: "local", PortID: "port-9",
				SysName: "v6-peer", MgmtAddrs: []string{"2001:db8::7", "192.0.2.7"}},
			{LocalIf: "Te1/0/1", ChassisIDType: "local", ChassisID: "rack-4-device", PortIDType: "ifalias", PortID: "uplink to core"},
		},
		CDP: []snmpsim.CDPNeighbor{{LocalIf: "Fa0/1", DeviceID: "old-router.example.net", DevicePort: "Serial0/0", Platform: "cisco 2811", Address: "192.0.2.9"}},
	}
	dev := walk(t, serve(t, sw.Device(snmpsim.DemoCommunity)))

	// 10 Gbit/s does not fit ifSpeed (it saturates): the speed has to come from ifHighSpeed.
	for _, i := range dev.Interfaces {
		if i.Name == "Te1/0/1" && (i.SpeedMbps == nil || *i.SpeedMbps != 10000) {
			t.Errorf("10G speed = %v", i.SpeedMbps)
		}
	}
	// A VLAN-unaware bridge: the Q-BRIDGE table is empty, so the BRIDGE one is read, with no VLAN.
	if len(dev.FDB) != 2 || dev.FDB[0].VLAN != 0 || dev.FDB[0].MAC != "02:00:00:00:10:01" || dev.FDB[1].Port != 2 {
		t.Errorf("FDB = %+v", dev.FDB)
	}
	byName := map[string]edgeproto.SNMPLLDPNeighbor{}
	for _, n := range dev.LLDPNeighbors {
		byName[n.SysName] = n
	}
	v6 := byName["v6-peer"]
	if v6.ChassisIDType != "ip" || v6.ChassisID != "192.0.2.7" || v6.PortIDType != "local" || v6.PortID != "port-9" {
		t.Errorf("ip/local ids decoded as %+v", v6)
	}
	if strings.Join(v6.ManagementAddresses, ",") != "192.0.2.7,2001:db8::7" && strings.Join(v6.ManagementAddresses, ",") != "2001:db8::7,192.0.2.7" {
		t.Errorf("management addresses = %v", v6.ManagementAddresses)
	}
	other := byName[""]
	if other.ChassisIDType != "local" || other.ChassisID != "rack-4-device" || other.PortIDType != "ifalias" || other.PortID != "uplink to core" {
		t.Errorf("local/ifalias ids decoded as %+v", other)
	}
	if len(other.ManagementAddresses) != 0 {
		t.Errorf("management addresses = %v, want none", other.ManagementAddresses)
	}
	if len(dev.CDPNeighbors) != 1 {
		t.Fatalf("CDP = %+v", dev.CDPNeighbors)
	}
	if c := dev.CDPNeighbors[0]; c.IfIndex != 5 || c.DeviceID != "old-router.example.net" || c.DevicePort != "Serial0/0" || c.Platform != "cisco 2811" || c.Address != "192.0.2.9" {
		t.Errorf("CDP neighbor = %+v", c)
	}
}

func TestWalkUnimplementedTablesAreEmptyNotMissing(t *testing.T) {
	// Only the system group and one interface: no LLDP-MIB, no BRIDGE-MIB, no ARP.
	sw := snmpsim.Switch{
		Name: "bare", Descr: "bare device", ObjectID: "1.3.6.1.4.1.32473.2", Services: 72,
		Interfaces: []snmpsim.Interface{{Index: 1, Name: "eth0", Descr: "eth0", Type: 6, MAC: "02:00:00:00:00:01", Up: true, SpeedMbps: 1000}},
	}
	dev := walk(t, serve(t, sw.Device(snmpsim.DemoCommunity)))
	if len(dev.Missing) != 0 {
		t.Fatalf("Missing = %v", dev.Missing)
	}
	lists := map[string]bool{
		"addresses": dev.Addresses != nil, "lldp ports": dev.LLDPPorts != nil, "lldp neighbors": dev.LLDPNeighbors != nil,
		"cdp": dev.CDPNeighbors != nil, "bridge": dev.BridgePorts != nil, "fdb": dev.FDB != nil, "arp": dev.ARP != nil,
	}
	for name, nonNil := range lists {
		if !nonNil {
			t.Errorf("%s is nil, want an empty list", name)
		}
	}
	if len(dev.Addresses)+len(dev.LLDPPorts)+len(dev.LLDPNeighbors)+len(dev.CDPNeighbors)+len(dev.BridgePorts)+len(dev.FDB)+len(dev.ARP) != 0 {
		t.Errorf("unimplemented tables are not empty: %+v", dev)
	}
	if dev.LLDPChassisID != "" {
		t.Errorf("LLDPChassisID = %q", dev.LLDPChassisID)
	}
}

func TestWalkFailedTableIsNilAndNamed(t *testing.T) {
	sw := snmpsim.DemoSwitches()[1]
	d := sw.Device(snmpsim.DemoCommunity)
	d.Mute = []string{".1.0.8802.1.1.2.1.4.1.1"} // lldpRemTable never answers
	addr := serve(t, d)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dev, err := snmp.Walk(ctx, edgeproto.SNMPWalkParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity), TimeoutMillis: 150})
	if err != nil {
		t.Fatal(err)
	}
	if dev.Missing["lldp"] == "" {
		t.Errorf("Missing = %v, want an entry for lldp", dev.Missing)
	}
	if dev.LLDPNeighbors != nil || dev.LLDPPorts != nil {
		t.Errorf("failed LLDP tables must be nil, got %+v / %+v", dev.LLDPNeighbors, dev.LLDPPorts)
	}
	// The other tables are unaffected.
	if len(dev.Interfaces) != len(sw.Interfaces) || len(dev.FDB) != len(sw.FDB) || len(dev.ARP) != len(sw.ARP) {
		t.Errorf("other tables damaged: %d interfaces, %d FDB, %d ARP", len(dev.Interfaces), len(dev.FDB), len(dev.ARP))
	}
	if len(dev.Missing) != 1 {
		t.Errorf("Missing = %v, want only lldp", dev.Missing)
	}
}

func TestWrongCommunity(t *testing.T) {
	const wrong = "wr0ng-community-value"
	addr := serve(t, snmpsim.DemoSwitches()[0].Device(snmpsim.DemoCommunity))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	res, err := snmp.Probe(ctx, edgeproto.SNMPProbeParams{Targets: []string{addr}, Credential: v2c(wrong), TimeoutMillis: 150})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Responders) != 0 || res.Probed != 1 {
		t.Errorf("a wrong community must get no answer: %+v", res)
	}

	_, err = snmp.Walk(ctx, edgeproto.SNMPWalkParams{Address: addr, Credential: v2c(wrong), TimeoutMillis: 150})
	if err == nil {
		t.Fatal("Walk with a wrong community succeeded")
	}
	if strings.Contains(err.Error(), wrong) {
		t.Errorf("error leaks the community: %v", err)
	}
}

func TestProbeFindsDevices(t *testing.T) {
	sws := snmpsim.DemoSwitches()
	a := serve(t, sws[0].Device(snmpsim.DemoCommunity))
	b := serve(t, sws[1].Device(snmpsim.DemoCommunity))
	silent := serve(t, snmpsim.NewDevice("other", "other-community"))
	_, port, _ := net.SplitHostPort(a)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := snmp.Probe(ctx, edgeproto.SNMPProbeParams{
		Targets:       []string{b, silent, a, "localhost:" + port, "not a target!", a},
		Credential:    v2c(snmpsim.DemoCommunity),
		TimeoutMillis: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Invalid["not a target!"] == "" {
		t.Errorf("truncated=%v invalid=%v", res.Truncated, res.Invalid)
	}
	// a (also reached as localhost), b and the silent one are three distinct addresses.
	if res.Probed != 3 {
		t.Errorf("probed %d addresses, want 3", res.Probed)
	}
	if len(res.Responders) != 2 {
		t.Fatalf("responders = %+v", res.Responders)
	}
	names := map[string]string{}
	for _, r := range res.Responders {
		names[r.Address] = r.SysName
	}
	if names[a] != sws[0].Name || names[b] != sws[1].Name {
		t.Errorf("responders = %+v", res.Responders)
	}
	// Sorted by address (same IP, so by port).
	p0, _ := netip.ParseAddrPort(res.Responders[0].Address)
	p1, _ := netip.ParseAddrPort(res.Responders[1].Address)
	if p0.Port() > p1.Port() {
		t.Errorf("responders not sorted: %+v", res.Responders)
	}
}

func TestCancelReturnsPromptly(t *testing.T) {
	silent := snmpsim.NewDevice("silent", snmpsim.DemoCommunity)
	silent.Mute = []string{".1"} // never answers
	addr := serve(t, silent)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	start := time.Now()
	_, err := snmp.Walk(ctx, edgeproto.SNMPWalkParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity), TimeoutMillis: 30000})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %v, want context.Canceled promptly", err, time.Since(start))
	}
}

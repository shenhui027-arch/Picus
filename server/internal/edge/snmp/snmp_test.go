package snmp_test

import (
	"context"
	"errors"
	"fmt"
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
	dev, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity)})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	return dev
}

func TestWalkMatchesDemoDataset(t *testing.T) {
	for _, sw := range snmpsim.DemoSwitches() {
		t.Run(sw.Name, func(t *testing.T) {
			dev := walk(t, serve(t, sw.Device(snmpsim.DemoCommunity)))

			if dev.SysName != sw.Name || dev.SysDescr != sw.Descr || dev.SysObjectID != sw.ObjectID ||
				dev.SysServices == nil || *dev.SysServices != sw.Services || len(dev.Missing)+len(dev.Truncated) != 0 {
				t.Errorf("system group: %+v", dev)
			}
			byIndex := map[int]edgeproto.SNMPInterface{}
			for _, i := range dev.Interfaces {
				byIndex[i.Index] = i
			}
			for _, want := range sw.Interfaces {
				got := byIndex[want.Index]
				if got.Name != want.Name || got.Descr != want.Descr || got.Alias != want.Alias || got.Type != want.Type || got.MAC != want.MAC ||
					got.OperUp == nil || *got.OperUp != want.Up || (got.SpeedMbps != nil) != (want.SpeedMbps > 0) {
					t.Errorf("interface %d = %+v, want %+v", want.Index, got, want)
				}
			}
			bridgePortOf := map[string]int{}
			wantPorts := 0
			for _, i := range sw.Interfaces {
				bridgePortOf[i.Name] = i.BridgePort
				if i.BridgePort > 0 {
					wantPorts++
				}
			}
			if len(dev.Interfaces) != len(sw.Interfaces) || len(dev.Addresses) != len(sw.Addresses) || len(dev.ARP) != len(sw.ARP) ||
				len(dev.FDB) != len(sw.FDB) || len(dev.BridgePorts) != wantPorts || len(dev.LLDPNeighbors) != len(sw.LLDP) ||
				dev.LLDPChassisID != sw.ChassisMAC {
				t.Errorf("table sizes: %d interfaces %d addresses %d ARP %d FDB %d bridge ports %d LLDP, chassis %q",
					len(dev.Interfaces), len(dev.Addresses), len(dev.ARP), len(dev.FDB), len(dev.BridgePorts), len(dev.LLDPNeighbors), dev.LLDPChassisID)
			}
			byName := map[string]edgeproto.SNMPLLDPNeighbor{}
			for _, n := range dev.LLDPNeighbors {
				byName[n.SysName] = n
			}
			for _, want := range sw.LLDP {
				got := byName[want.SysName]
				if got.LocalPortNum != bridgePortOf[want.LocalIf] || got.ChassisIDType != want.ChassisIDType || got.ChassisID != want.ChassisID ||
					got.PortIDType != want.PortIDType || got.PortID != want.PortID || got.PortDescr != want.PortDescr || got.SysDescr != want.SysDescr ||
					strings.Join(got.ManagementAddresses, ",") != strings.Join(want.MgmtAddrs, ",") {
					t.Errorf("neighbor %s = %+v, want %+v", want.SysName, got, want)
				}
			}
			gotFDB := map[string]edgeproto.SNMPFDBEntry{}
			for _, e := range dev.FDB {
				gotFDB[e.MAC] = e
			}
			for _, w := range sw.FDB {
				if g := gotFDB[w.MAC]; g.Port != w.Port || g.VLAN != 1 {
					t.Errorf("FDB %s = %+v, want port %d vlan 1", w.MAC, g, w.Port)
				}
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
	if len(dev.Missing) != 0 || dev.LLDPChassisID != "" {
		t.Fatalf("Missing = %v, chassis %q", dev.Missing, dev.LLDPChassisID)
	}
	if dev.Addresses == nil || dev.LLDPPorts == nil || dev.LLDPNeighbors == nil || dev.CDPNeighbors == nil || dev.BridgePorts == nil || dev.FDB == nil || dev.ARP == nil ||
		len(dev.Addresses)+len(dev.LLDPPorts)+len(dev.LLDPNeighbors)+len(dev.CDPNeighbors)+len(dev.BridgePorts)+len(dev.FDB)+len(dev.ARP) != 0 {
		t.Errorf("unimplemented tables must be empty non-nil lists: %+v", dev)
	}
}

func TestWalkFailedTableIsNilAndNamed(t *testing.T) {
	sw := snmpsim.DemoSwitches()[1]
	d := sw.Device(snmpsim.DemoCommunity)
	d.Mute = []string{".1.0.8802.1.1.2.1.4.1.1"} // lldpRemTable never answers
	addr := serve(t, d)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dev, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity), TimeoutMillis: 150})
	if err != nil {
		t.Fatal(err)
	}
	if len(dev.Missing) != 1 || dev.Missing["lldp"] == "" || dev.LLDPNeighbors != nil || dev.LLDPPorts != nil {
		t.Errorf("Missing = %v, LLDP = %+v / %+v; want only lldp named and nil", dev.Missing, dev.LLDPNeighbors, dev.LLDPPorts)
	}
	// The other tables are unaffected.
	if len(dev.Interfaces) != len(sw.Interfaces) || len(dev.FDB) != len(sw.FDB) || len(dev.ARP) != len(sw.ARP) {
		t.Errorf("other tables damaged: %d interfaces, %d FDB, %d ARP", len(dev.Interfaces), len(dev.FDB), len(dev.ARP))
	}
}

func TestWalkCapsATableAndNamesIt(t *testing.T) {
	sw := snmpsim.Switch{
		Name: "big", Descr: "big", ObjectID: "1.3.6.1.4.1.32473.3", Services: 2, Bridge: true,
		Interfaces: []snmpsim.Interface{{Index: 1, Name: "p1", Descr: "p1", Type: 6, MAC: "02:00:00:00:00:01", Up: true, BridgePort: 1}},
	}
	for i := 0; i < edgeproto.MaxFDBEntries+50; i++ {
		sw.FDB = append(sw.FDB, snmpsim.FDBEntry{MAC: fmt.Sprintf("02:10:00:00:%02x:%02x", i>>8, i&0xff), Port: 1})
	}
	dev := walk(t, serve(t, sw.Device(snmpsim.DemoCommunity)))
	if len(dev.FDB) != edgeproto.MaxFDBEntries || len(dev.Truncated) != 1 || dev.Truncated[0] != "fdb" {
		t.Errorf("FDB = %d entries, Truncated = %v; want %d and [fdb]", len(dev.FDB), dev.Truncated, edgeproto.MaxFDBEntries)
	}
}

func TestWrongCommunity(t *testing.T) {
	const wrong = "wr0ng-community-value"
	addr := serve(t, snmpsim.DemoSwitches()[0].Device(snmpsim.DemoCommunity))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(wrong), TimeoutMillis: 150})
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
		// "localhost" resolves to a loopback address: a name must not lead the Edge to one.
		Targets:       []string{b, silent, a, "localhost:" + port, "localhost:0", a},
		Credential:    v2c(snmpsim.DemoCommunity),
		TimeoutMillis: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Invalid["localhost:0"] != "bad_target" || res.Invalid["localhost:"+port] != "not_private" {
		t.Errorf("truncated=%v invalid=%v", res.Truncated, res.Invalid)
	}
	// a (listed twice), b and the silent one are three distinct addresses.
	if res.Probed != 3 || len(res.Responders) != 2 {
		t.Fatalf("probed %d, responders = %+v", res.Probed, res.Responders)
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
	_, err := snmp.WalkProfile(ctx, edgeproto.SNMPWalkProfileParams{Address: addr, Credential: v2c(snmpsim.DemoCommunity), TimeoutMillis: 30000})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %v, want context.Canceled promptly", err, time.Since(start))
	}
}

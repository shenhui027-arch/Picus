package snmpsim_test

import (
	"context"
	"net"
	"testing"
	"time"

	"picus/internal/edge/snmp"
	"picus/internal/edgeproto"
	"picus/internal/snmpsim"
	"picus/internal/topology/discover"
	"picus/internal/topology/snmpprofiles"
)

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

var cred = edgeproto.SNMPCredential{Version: "2c", Community: snmpsim.DemoCommunity}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return c
}

// The whole path of a new platform and a 1.0.5 Edge: the platform sends its expanded profiles,
// the Edge picks one from the system group and walks its tables, the platform classifies.
// And the same devices through an older Edge (snmp.walk, generic tables, no profile named):
// the platform picks the same profiles itself and the classification is the same.
func TestProfilesEndToEnd(t *testing.T) {
	cases := []struct {
		sw      snmpsim.Switch
		profile string
		subtype string
		cdp     int
	}{
		{snmpsim.HuaweiSwitch(), "huawei", "switch", 0},
		{snmpsim.CiscoSwitch(), "cisco", "l3-switch", 2},
		{snmpsim.GenericDevice(), "generic", "router", 0},
	}
	for _, c := range cases {
		t.Run(c.profile, func(t *testing.T) {
			addr := serve(t, c.sw.Device(snmpsim.DemoCommunity))
			dev, err := snmp.WalkProfile(ctx(t), edgeproto.SNMPWalkProfileParams{Address: addr, Credential: cred, Profiles: snmpprofiles.Current().Wire()})
			if err != nil {
				t.Fatal(err)
			}
			if dev.Profile != c.profile || len(dev.Missing) != 0 || len(dev.CDPNeighbors) != c.cdp || len(dev.Interfaces) != len(c.sw.Interfaces) {
				t.Fatalf("walk_profile: profile %q missing %v, %d CDP, %d interfaces", dev.Profile, dev.Missing, len(dev.CDPNeighbors), len(dev.Interfaces))
			}
			old, err := snmp.Walk(ctx(t), edgeproto.SNMPWalkParams{Address: addr, Credential: cred})
			if err != nil {
				t.Fatal(err)
			}
			if old.Profile != "" || len(old.CDPNeighbors) != c.cdp || len(old.Interfaces) != len(dev.Interfaces) || len(old.FDB) != len(dev.FDB) {
				t.Fatalf("walk: profile %q, %d CDP, %d interfaces", old.Profile, len(old.CDPNeighbors), len(old.Interfaces))
			}
			for name, d := range map[string]edgeproto.SNMPDevice{"walk_profile": dev, "walk": old} {
				o := discover.FromSNMP("", []edgeproto.SNMPDevice{d})
				var node *discover.Node
				for i := range o.Nodes {
					if o.Nodes[i].Attrs[discover.AttrAddress] == d.Address {
						node = &o.Nodes[i]
					}
				}
				if node == nil {
					t.Fatalf("%s: no device node in %+v", name, o.Nodes)
				}
				if node.Kind != discover.KindNetworkDevice || node.Attrs[discover.AttrSubtype] != c.subtype || node.Attrs["snmp_profile"] != c.profile {
					t.Errorf("%s: node %s %v / %v, want %s / %s", name, node.Kind, node.Attrs[discover.AttrSubtype], node.Attrs["snmp_profile"], c.subtype, c.profile)
				}
			}
		})
	}
}

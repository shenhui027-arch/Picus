package topology

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/snmpprofiles"
)

// A 1.0.5 Edge gets snmp.walk_profile with every profile; an older one (no snmp.profile feature,
// so the tunnel refuses the method before sending) gets snmp.walk, and the platform picks the
// profile itself. Both land on the same classification.
func TestSNMPWalkPicksTheMethodByEdgeVersion(t *testing.T) {
	for _, old := range []bool{false, true} {
		name := "edge 1.0.5"
		if old {
			name = "edge 1.0.4"
		}
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.devices.list = []devices.Device{{ID: 7, Name: "edge-7", Status: "online"}}
			e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
				"name": "机房", "edge_device_id": 7, "targets": []string{"10.0.0.1"}, "version": "2c", "community": "public",
			}, nil)
			services := 6
			var mu sync.Mutex
			var methods []string
			var sent int
			e.devices.call = func(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
				mu.Lock()
				methods = append(methods, method)
				mu.Unlock()
				dev := edgeproto.SNMPDevice{SysName: "hw-1", SysDescr: "VRP (R) software", SysObjectID: "1.3.6.1.4.1.2011.2.23.96", SysServices: &services,
					Interfaces:  []edgeproto.SNMPInterface{{Index: 1, Name: "GE0/1", MAC: "00:e0:fc:00:00:01"}},
					BridgePorts: []edgeproto.SNMPBridgePort{{Port: 1, IfIndex: 1}}}
				switch method {
				case edgeproto.MethodSNMPProbe:
					return json.Marshal(edgeproto.SNMPProbeResult{Responders: []edgeproto.SNMPResponder{{Address: "10.0.0.1:161"}}, Probed: 1})
				case edgeproto.MethodSNMPWalkProfile:
					if old {
						return nil, devices.ErrEdgeOutdated
					}
					p := params.(edgeproto.SNMPWalkProfileParams)
					sent = len(p.Profiles)
					dev.Address, dev.Profile = p.Address, "huawei"
					return json.Marshal(dev)
				case edgeproto.MethodSNMPWalk:
					dev.Address = params.(edgeproto.SNMPWalkParams).Address
					return json.Marshal(dev)
				}
				return nil, errors.New("unexpected " + method)
			}
			e.mod.round(context.Background(), false, true, false)

			want := []string{edgeproto.MethodSNMPProbe, edgeproto.MethodSNMPWalkProfile}
			if old {
				want = append(want, edgeproto.MethodSNMPWalk)
			}
			if len(methods) != len(want) || methods[1] != want[1] || methods[len(methods)-1] != want[len(want)-1] {
				t.Fatalf("methods = %v, want %v", methods, want)
			}
			if !old && sent != len(snmpprofiles.Current().Wire()) {
				t.Errorf("sent %d profiles, want all %d", sent, len(snmpprofiles.Current().Wire()))
			}
			if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'network_device' AND attrs->>'subtype' = 'l3-switch' AND attrs->>'snmp_profile' = 'huawei'`); n != 1 {
				t.Errorf("classified devices = %d, want the Huawei l3-switch", n)
			}
		})
	}
}

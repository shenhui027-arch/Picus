package topology

import (
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

func TestTCPSampleTargetsF07(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "hadoop101", 0)
	f.attr(1, discover.AttrDeviceID, float64(1))
	f.attr(1, discover.AttrIPs, []any{"192.168.10.101"})
	f.node(2, "host", "hadoop102", 0)
	f.attr(2, discover.AttrDeviceID, float64(2))
	f.node(3, "host", "hadoop103", 0)
	f.attr(3, discover.AttrDeviceID, float64(3))
	f.attr(3, discover.AttrIPs, []any{"192.168.10.103"})
	f.node(4, "service", "ruoyi", 0)
	f.node(5, "middleware", "haproxy@haproxy:3307", 0)
	f.node(6, "middleware", "mysql@mysql:3306", 0)
	for id, subtype := range map[int64]string{5: "haproxy", 6: "mysql"} {
		f.attr(id, discover.AttrSubtype, subtype)
		f.attr(id, discover.AttrProtocol, "tcp")
		f.attr(id, discover.AttrScope, discover.ScopeHost)
	}
	f.attr(5, discover.AttrListenPorts, []int{3307})
	f.attr(6, discover.AttrListenPorts, []int{3306})
	f.edge(10, 4, 2, relationRunsOn, map[string]any{"via": "container"}, 0)
	f.edge(11, 4, 5, relationDependsOn, map[string]any{"via": "proxy"}, 0)
	f.snap.edges[1].Source = "traces"
	f.edge(12, 2, 5, relationTalksTo, map[string]any{
		"via": "tcp", "from_port": "ruoyi", discover.EdgeTCPRemotes: []any{"192.168.10.100:3307"},
	}, 0)
	f.edge(13, 5, 1, relationRunsOn, map[string]any{"via": "listen"}, 0)
	f.edge(14, 5, 2, relationRunsOn, map[string]any{"via": "listen"}, 0)
	f.edge(15, 5, 6, relationTalksTo, map[string]any{"via": "tcp", "port": 3306}, 0)
	f.edge(16, 6, 2, relationRunsOn, nil, 0)
	f.edge(17, 6, 3, relationRunsOn, nil, 0)
	devs := map[int64]devices.Device{
		1: {Status: "online"},
		2: {Status: "online", PrimaryIP: "192.168.10.102"},
		3: {Status: "online"},
	}
	view := newFusionView(build(f.snap, staleAfter, true, true), nil)
	const missing = "hadoop102→mysql@mysql:3306 段缺失"
	for _, tc := range []struct {
		name            string
		activity        tcpRTTActivity
		ingress, egress string
		unverified      bool
		gap             string
	}{
		{"port activity with unconfirmed SNAT peer", tcpRTTActivity{
			1: {"3307": testNow, "192.168.10.102:3306": testNow},
		}, "device:1", "device:1", true, ""},
		{"verified proxy takes priority over newer RTT on another instance", tcpRTTActivity{
			1: {"3307": testNow, "192.168.10.102:3306": testNow},
			2: {"3307@192.168.10.102": testNow, "192.168.10.102:3306": testNow.Add(-time.Minute)},
		}, "device:2", "device:2", false, ""},
		{"only another proxy has egress evidence", tcpRTTActivity{
			1: {"192.168.10.102:3306": testNow},
			2: {"3307@192.168.10.102": testNow},
		}, "device:2", "device:1", false, missing},
		{"no proxy has egress evidence", tcpRTTActivity{
			2: {"3307@192.168.10.102": testNow},
		}, "device:2", "", false, missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targets, err := view.tcpSampleTargets("ruoyi", incidents.Scope{}, devs, func(ids []int64) (tcpRTTActivity, error) {
				slices.Sort(ids)
				if !slices.Equal(ids, []int64{1, 2}) {
					t.Fatalf("activity device IDs = %v", ids)
				}
				return tc.activity, nil
			})
			if err != nil || len(targets) != 2 {
				t.Fatalf("targets = %+v, error = %v", targets, err)
			}
			server, backend := targets[0], targets[1]
			if server.Host != tc.ingress || server.LocalPort != 3307 || server.PeerIP != "192.168.10.102" ||
				server.PeerUnverified != tc.unverified || !strings.Contains(server.Reason, "改在服务端取样") {
				t.Errorf("server target = %+v", server)
			}
			if backend.Host != tc.egress || backend.LocalPort != 0 || backend.Gap != tc.gap ||
				tc.egress != "" && (backend.Remote != "192.168.10.102:3306" || !strings.Contains(backend.Reason, "代理出向 TCP 边")) {
				t.Errorf("backend target = %+v", backend)
			}
		})
	}
	targets, err := view.tcpSampleTargets("ruoyi", incidents.Scope{}, devs, nil)
	if err != nil || len(targets) != 3 || targets[0].Host != "device:1" || targets[2].Host != "device:2" ||
		targets[0].LocalPort != 3307 || targets[2].LocalPort != 3307 || targets[1].LocalPort != 0 {
		t.Fatalf("unconfirmed receiver targets = %+v, error = %v", targets, err)
	}
	f.attr(1, discover.AttrIPs, []any{"192.168.10.101", "192.168.10.100"})
	view = newFusionView(build(f.snap, staleAfter, true, true), nil)
	targets, err = view.tcpSampleTargets("ruoyi", incidents.Scope{}, devs, nil)
	if err != nil || len(targets) != 2 || targets[0].Host != "device:1" || targets[0].LocalPort != 3307 {
		t.Fatalf("VIP holder targets = %+v, error = %v", targets, err)
	}

	container := strings.Repeat("a", 64)
	f.node(7, "container", container, 2)
	f.snap.nodes[len(f.snap.nodes)-1].Key = container
	f.edge(18, 4, 7, relationRunsOn, map[string]any{"via": "otel"}, 0)
	f.edge(19, 7, 5, relationTalksTo, map[string]any{
		"via": "tcp", discover.EdgeTCPRemotes: []any{"192.168.10.100:3307"},
	}, 0)
	view = newFusionView(build(f.snap, staleAfter, true, true), nil)
	targets, err = view.tcpSampleTargets("ruoyi", incidents.Scope{}, devs, func([]int64) (tcpRTTActivity, error) {
		return tcpRTTActivity{2: {
			container + "/192.168.10.100:3307": testNow,
			"3307@192.168.10.102":              testNow,
			"192.168.10.102:3306":              testNow,
		}}, nil
	})
	if err != nil || len(targets) != 3 ||
		targets[0].Host != "device:2" || targets[0].Container != container || targets[0].Remote != "192.168.10.100:3307" ||
		targets[1].Host != "device:2" || targets[1].Remote != "192.168.10.102:3306" ||
		targets[2].Host != "device:2" || targets[2].LocalPort != 3307 || targets[2].PeerUnverified {
		t.Fatalf("F-07 container caller, proxy and backend targets = %+v, error = %v", targets, err)
	}
}

func TestTCPSampleTargetsDirectAndGaps(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "caller", 0)
	f.attr(1, discover.AttrDeviceID, float64(1))
	f.node(2, "host", "receiver", 0)
	f.attr(2, discover.AttrDeviceID, float64(2))
	f.node(3, "service", "api", 1)
	f.node(4, "middleware", "cache", 2)
	f.attr(4, discover.AttrProtocol, "tcp")
	f.attr(4, discover.AttrScope, discover.ScopeHost)
	f.attr(4, discover.AttrListenPorts, []int{6379})
	f.edge(5, 3, 4, relationTalksTo, map[string]any{
		"via": "tcp", discover.EdgeTCPRemotes: []any{"192.0.2.20:6379"},
	}, 0)
	view := newFusionView(build(f.snap, staleAfter, true, true), nil)
	targets, err := view.tcpSampleTargets("api", incidents.Scope{}, nil, nil)
	if err != nil || len(targets) != 1 || targets[0].Host != "device:1" || targets[0].Remote != "192.0.2.20:6379" {
		t.Fatalf("direct targets = %+v, error = %v", targets, err)
	}
	offline := map[int64]devices.Device{1: {Status: "offline"}, 2: {Status: "offline"}}
	if _, err := view.tcpSampleTargets("api", incidents.Scope{}, offline, nil); err == nil || !strings.Contains(err.Error(), "Edge 不在线") {
		t.Fatalf("offline error = %v", err)
	}
	f.snap.edges = nil
	view = newFusionView(build(f.snap, staleAfter, true, true), nil)
	if _, err := view.tcpSampleTargets("api", incidents.Scope{}, nil, nil); err == nil || !strings.Contains(err.Error(), "没有下游依赖") {
		t.Fatalf("no downstream error = %v", err)
	}
}

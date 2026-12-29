package topology

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

func TestGraphHostSummaries(t *testing.T) {
	f := newFixture()
	for id, name := range []string{"hadoop102-k3s", "hadoop102", "hadoop102", "kube-node", "hadoop102", "machine-id-node", "mac-node"} {
		f.node(int64(id+1), "host", name, 0)
	}
	f.snap.nodes[0].Attrs = map[string]any{discover.AttrDeviceID: float64(10), discover.AttrIPs: []string{"10.0.0.2"}}
	f.snap.nodes[1].Attrs = map[string]any{discover.AttrDeviceID: float64(20), discover.AttrIPs: []any{"::1", "::ffff:127.0.0.2", "10.0.0.2", "::ffff:10.0.0.2", "10.0.0.1"}, "machine_id": "machine-2"}
	f.snap.nodes[2].Attrs = map[string]any{discover.AttrDeviceID: float64(30), discover.AttrIPs: []any{"10.0.0.2"}}
	f.snap.nodes[3].Key = discover.ClusterNodeKey(1, "kube-node")
	f.snap.nodes[4].Attrs[discover.AttrIPs] = []any{"::1", "127.0.0.2"}
	f.snap.nodes[5].Attrs["machine_id"] = "machine-2"
	f.snap.aliases = []aliasRow{{4, "ip", "10.0.0.2"}, {2, "mac", "02:00:00:00:00:02"}, {7, "mac", "02:00:00:00:00:02"}}
	zero, disk := 0.0, 91.5
	devs := map[int64]devices.Device{
		10: {Status: "online", Health: "unknown", EdgeRuntime: "k8s", MetricsStatus: "missing"},
		20: {Status: "online", Health: "warn", EdgeRuntime: "host", PrimaryIP: "10.0.0.2", LastSeenAt: &testNow,
			MetricsStatus: "fresh", Metrics: &edgeproto.Metrics{At: testNow, CPUPercent: &zero, DiskPercent: &disk}},
		30: {Status: "offline", Health: "offline", EdgeRuntime: "host", MetricsStatus: "stale", Metrics: &edgeproto.Metrics{At: testNow.Add(-time.Hour), DiskPercent: &disk}},
	}
	g := build(f.snap, staleAfter, true, false)
	g.judge(statusData{devices: devs})
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, devs))
	nodes := graphNodes(g, f.snap.aliases, devs, nil)
	if len(nodes) != 7 {
		t.Fatalf("expected all seven host nodes, got %d", len(nodes))
	}
	host := nodes[1].Host
	if !nodes[0].Host.Online || nodes[0].Host.Health != "unknown" || nodes[0].Host.MetricsStatus != "missing" ||
		host.MetricsStatus != "fresh" || host.MetricsAt == nil || !host.MetricsAt.Equal(testNow) {
		t.Errorf("host sample states: %+v, %+v", nodes[0].Host, host)
	}
	if host.PrimaryIP != "10.0.0.2" || !slices.Equal(host.IPs, []string{"10.0.0.1", "10.0.0.2"}) ||
		host.EdgeRuntime != "host" || !host.Online || host.LastSeen == nil || !host.LastSeen.Equal(testNow) || host.Health != "warn" {
		t.Errorf("host summary = %+v", host)
	}
	for i, want := range []int64{2, 0, 2, 2, 0, 2, 2} {
		if nodes[i].SameMachineAs != want {
			t.Errorf("node %d same_machine_as = %d, want %d", nodes[i].ID, nodes[i].SameMachineAs, want)
		}
	}
	if nodes[0].Host.EdgeRuntime != "k8s" || nodes[3].Host.PrimaryIP != "10.0.0.2" || len(nodes[4].Host.IPs) != 0 {
		t.Errorf("k8s or loopback summary: %+v, %+v, %+v", nodes[0].Host, nodes[3].Host, nodes[4].Host)
	}
	if nodes[2].Stale || !nodes[2].Host.Stale || nodes[2].Host.Health != "bad" || nodes[4].Host.Health != "unknown" {
		t.Errorf("discovery stale and card stale or health: %+v, %+v", nodes[2].Host, nodes[4].Host)
	}
	for i, want := range []string{"", `{"cpu_percent":0,"disk_percent":91.5}`, "", ""} {
		encoded, err := json.Marshal(nodes[i])
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Host map[string]json.RawMessage `json:"host"`
		}
		if err := json.Unmarshal(encoded, &wire); err != nil {
			t.Fatal(err)
		}
		if got := string(wire.Host["metrics"]); got != want {
			t.Errorf("node %d metrics JSON = %q, want %q", nodes[i].ID, got, want)
		}
	}
	if filtered := graphNodes(g, f.snap.aliases, devs, keepSet{1: true}); len(filtered) != 1 || filtered[0].SameMachineAs != 0 {
		t.Errorf("unexpected hint to filtered-out host: %+v", filtered)
	}
}

func TestStaleHostSampleIsNotCurrentInCardOrSummary(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "node", 0)
	f.snap.nodes[0].Attrs[discover.AttrDeviceID] = float64(7)
	disk := 99.0
	at := testNow.Add(-time.Hour)
	devs := map[int64]devices.Device{7: {
		Status: "online", LastSeenAt: &testNow, Health: "unknown", MetricsStatus: "stale",
		Metrics: &edgeproto.Metrics{At: at, DiskPercent: &disk},
	}}
	g := build(f.snap, staleAfter, true, false)
	data := statusData{devices: devs}
	g.judge(data)
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, devs))
	host := graphNodes(g, nil, devs, nil)[0].Host
	if !host.Online || host.Stale || host.Health != "unknown" || host.Metrics != nil ||
		host.MetricsStatus != "stale" || host.MetricsAt == nil || !host.MetricsAt.Equal(at) {
		t.Fatalf("host card: %+v", host)
	}
	if items := summary(g, g.nodes[1], data); len(items) != 3 || items[2].Value != nil || items[2].Tone != "neutral" {
		t.Errorf("host summary: %+v", items)
	}
}

func TestGraphHostCounts(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "workload-only", 0)
	f.node(2, "host", "offline-only", 0)
	f.node(3, "host", "edge-only", 0)
	f.snap.nodes[2].Attrs[discover.AttrDeviceID] = float64(30)
	f.node(4, "workload", "workers", 0)
	// Count the service through its actual cluster and a complete deployment
	// inventory. An unrelated cluster's successful scan cannot prove placement.
	f.snap.nodes[3].Sources[0].Source = "kube"
	f.snap.nodes[3].Attrs[discover.AttrKubeClusterID] = float64(1)
	f.snap.nodes[3].Attrs[discover.AttrSubtype] = "deployment"
	f.snap.nodes[3].Attrs[discover.AttrWorkloadStatus] = "degraded"
	f.node(5, "service", "api", 0)
	f.node(6, "middleware", "redis", 2)
	f.node(7, "process", "cleanup", 1)
	f.node(8, "process", "unconfirmed", 2)
	f.node(9, "interface", "eth0", 2)
	f.node(10, "application", "shop", 0)
	f.snap.nodes[5].Sources[0].LastSeen = testNow.Add(-time.Hour)
	f.snap.nodes[6].Sources[0].LastSeen = testNow.Add(-time.Hour)
	f.snap.nodes[7].Sources[0] = sourceSeen{Source: "metrics", LastSeen: testNow.Add(-time.Hour)}
	f.snap.acks = map[string]*time.Time{nodeObject(7): &testNow}
	f.snap.runs = []run{
		{Source: "edge", FinishedAt: &testNow, OK: true},
		{Source: "kube", Scope: "1", FinishedAt: &testNow, OK: true, Resources: kubeCoverage(completeInventory(testNow))},
	}
	f.edge(11, 4, 1, "runs_on", nil, 0)
	f.edge(12, 5, 4, "runs_on", nil, 0)
	f.edge(13, 5, 1, "runs_on", nil, 0) // same placement via two paths
	f.edge(14, 5, 2, "runs_on", nil, time.Hour)
	f.edge(15, 10, 2, "belongs_to", nil, 0) // application is not a component
	devs := map[int64]devices.Device{30: {Status: "online", Health: "ok"}}
	g := build(f.snap, staleAfter, false, false)
	g.judge(statusData{devices: devs, tracesOK: true, services: []telemetry.ServiceState{{Name: "api", Status: "down"}}})
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, devs))
	nodes := graphNodes(g, nil, devs, nil)
	for i, want := range []struct {
		counts hostCounts
		stale  bool
	}{
		{hostCounts{Online: 2, Offline: 1, Abnormal: 2}, false},
		{hostCounts{Offline: 1}, true},
		{hostCounts{}, false},
	} {
		if got := nodes[i]; *got.Counts != want.counts || got.Host.Stale != want.stale {
			t.Errorf("node %d: counts = %+v, host.stale = %v, want %+v", got.ID, *got.Counts, got.Host.Stale, want)
		}
	}
	if nodes[3].Host != nil || nodes[3].Counts != nil {
		t.Errorf("non-host contains host card fields: %+v", nodes[3])
	}
	if filtered := graphNodes(g, nil, devs, keepSet{1: true}); len(filtered) != 1 || *filtered[0].Counts != *nodes[0].Counts {
		t.Errorf("host counts changed when filtering components: %+v", filtered)
	}
}

// Two machines with different known machine IDs that both report the same private address
// (isolated networks reuse them) stay separate; the same address with no conflicting ID still folds.
func TestGraphHostSummariesKeepDifferentMachineIDs(t *testing.T) {
	f := newFixture()
	for id, name := range []string{"site-a", "site-b", "site-a-k3s"} {
		f.node(int64(id+1), "host", name, 0)
	}
	f.snap.nodes[0].Attrs = map[string]any{discover.AttrDeviceID: float64(10), discover.AttrIPs: []any{"10.1.0.5", "192.168.100.1"}, "machine_id": "machine-a"}
	f.snap.nodes[1].Attrs = map[string]any{discover.AttrDeviceID: float64(20), discover.AttrIPs: []any{"10.2.0.5", "192.168.100.1"}, "machine_id": "machine-b"}
	f.snap.nodes[2].Attrs = map[string]any{discover.AttrDeviceID: float64(30), discover.AttrIPs: []any{"10.1.0.5"}}
	devs := map[int64]devices.Device{
		10: {Status: "online", Health: "ok", EdgeRuntime: "host"},
		20: {Status: "online", Health: "ok", EdgeRuntime: "host"},
		30: {Status: "online", Health: "ok", EdgeRuntime: "k8s"},
	}
	g := build(f.snap, staleAfter, true, false)
	g.judge(statusData{devices: devs})
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, devs))
	nodes := graphNodes(g, f.snap.aliases, devs, nil)
	for i, want := range []int64{0, 0, 1} {
		if nodes[i].SameMachineAs != want {
			t.Errorf("node %d same_machine_as = %d, want %d", nodes[i].ID, nodes[i].SameMachineAs, want)
		}
	}
}

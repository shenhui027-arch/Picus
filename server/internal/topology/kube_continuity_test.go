package topology

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/kube"
	"picus/internal/topology/discover"
)

// Recreating a Deployment's Pod changes its pod name, container ID, and Pod IP.
// FromConnections normalizes pod-container traffic endpoints to their owning stable Workload
// identity so Pod recreation preserves the exact same workload-to-workload edge without orphaning
// disconnected container nodes.
func TestFromConnectionsPodRecreationPreservesWorkloadEdges(t *testing.T) {
	host := discover.ManagedHost{
		DeviceID: 1, Name: "worker-1",
		Interfaces: []edgeproto.Interface{{Name: "eth0", Addrs: []string{"10.40.0.1/24"}, Up: true}},
	}
	observe := func(checkoutID, checkoutPod, checkoutIP, ordersID, ordersPod, ordersIP string) discover.Observation {
		inv := kube.Inventory{
			ClusterID: 1, Cluster: "prod",
			Nodes: []kube.InventoryNode{{Name: "worker-1", InternalIPs: []string{"10.40.0.1"}}},
			Workloads: []kube.InventoryWorkload{
				{Kind: "Deployment", Namespace: "shop", Name: "checkout", Status: "healthy", Desired: 1, Ready: 1, Pods: []string{checkoutPod}},
				{Kind: "Deployment", Namespace: "shop", Name: "orders", Status: "healthy", Desired: 1, Ready: 1, Pods: []string{ordersPod}},
			},
		}
		seen := edgeproto.HostObservation{
			Containers: []edgeproto.Container{
				{ID: checkoutID, Name: "checkout", State: "running", NetworkMode: "pod", NetScope: "netns:101",
					Pod: checkoutPod, Namespace: "shop", Networks: []edgeproto.ContainerNetwork{{IP: checkoutIP}}},
				{ID: ordersID, Name: "orders", State: "running", NetworkMode: "pod", NetScope: "netns:102",
					Pod: ordersPod, Namespace: "shop", Networks: []edgeproto.ContainerNetwork{{IP: ordersIP}}},
			},
			Listeners: []edgeproto.Listener{
				{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 30, Process: "orders", Container: ordersID, NetScope: "netns:102"},
			},
			Connections: []edgeproto.Connection{
				{RemoteAddr: ordersIP, RemotePort: 8080, PID: 20, Process: "checkout", Count: 4, Container: checkoutID, NetScope: "netns:101"},
			},
		}
		hl := discover.HostLinks{Host: host, Seen: seen, Conns: discover.ConnsOf(seen)}
		return discover.FromConnections([]discover.HostLinks{hl}, clusterOf(inv))
	}

	before := observe(strings.Repeat("a", 64), "checkout-7f9b8c7d4-abc12", "10.244.0.5",
		strings.Repeat("b", 64), "orders-6a1b2c3d4-xyz89", "10.244.0.8")
	after := observe(strings.Repeat("c", 64), "checkout-7f9b8c7d4-def34", "10.244.0.15",
		strings.Repeat("d", 64), "orders-9c8d7e6f5-uvw56", "10.244.0.25")

	wantFrom := "wl:" + discover.WorkloadKey(1, "shop", "Deployment", "checkout")
	wantTo := "wl:" + discover.WorkloadKey(1, "shop", "Deployment", "orders")
	for name, obs := range map[string]discover.Observation{"before recreation": before, "after recreation": after} {
		if len(obs.Edges) != 1 {
			t.Fatalf("%s: got %d edges, want 1: %+v", name, len(obs.Edges), obs.Edges)
		}
		edge := obs.Edges[0]
		if edge.From != wantFrom || edge.To != wantTo || edge.Relation != discover.TalksTo || !edge.Traffic {
			t.Fatalf("%s: edge = %+v, want %s -talks_to-> %s", name, edge, wantFrom, wantTo)
		}
	}
}

func TestSameKubeWorkloadPodRekeyMatching(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"redis-7f9b8c7d4-abc12", "redis-7f9b8c7d4-xyz89", true},
		{"redis-7f9b8c7d4-abc12", "redis-6a1b2c3d4-xyz89", true},
		{"order-api-55c4f9b7d-bcdfg", "order-api-88f6d2c1b-hjklm", true},
		{"fluentd-abc12", "fluentd-xyz89", true},
		{"redis-7f9b8c7d4-abc12", "mysql-7f9b8c7d4-xyz89", false},
		{"redis-primary", "redis-replica", false},
		{"redis-local", "redis-slave", false},
		{"redis-0", "redis-1", false},
	} {
		if got := sameKubeWorkloadPod(tc.a, tc.b); got != tc.want {
			t.Errorf("sameKubeWorkloadPod(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}

	oldInst := rekeyFacts(1, "redis/ct/shop/redis-7f9b8c7d4-abc12/redis", map[string]any{
		discover.AttrContainerID:   "cid-old",
		discover.AttrContainerName: "redis",
		discover.AttrNamespace:     "shop",
		discover.AttrPod:           "redis-7f9b8c7d4-abc12",
	})
	nextSameNS := rekeyFacts(0, "redis/ct/shop/redis-6a1b2c3d4-xyz89/redis", map[string]any{
		discover.AttrContainerID:   "cid-new",
		discover.AttrContainerName: "redis",
		discover.AttrNamespace:     "shop",
		discover.AttrPod:           "redis-6a1b2c3d4-xyz89",
	})
	if !oldInst.sameContainer(nextSameNS) {
		t.Fatal("recreated Deployment pod middleware in same namespace should match for rekey")
	}
	nextOtherNS := rekeyFacts(0, "redis/ct/other/redis-6a1b2c3d4-xyz89/redis", map[string]any{
		discover.AttrContainerID:   "cid-new",
		discover.AttrContainerName: "redis",
		discover.AttrNamespace:     "other",
		discover.AttrPod:           "redis-6a1b2c3d4-xyz89",
	})
	if oldInst.sameContainer(nextOtherNS) {
		t.Fatal("pods in different namespaces must never rekey into each other")
	}
}

func TestRememberedPodsPreserveContinuityAcrossRecreation(t *testing.T) {
	m := &Module{}
	round1 := kube.Inventory{
		ClusterID: 1, Cluster: "prod",
		Nodes:     []kube.InventoryNode{{Name: "kn-1", InternalIPs: []string{"10.40.0.1"}}},
		Workloads: []kube.InventoryWorkload{{Kind: "Deployment", Namespace: "shop", Name: "web", Status: "healthy", Desired: 1, Ready: 1, Pods: []string{"web-7f9b8c7d4-old12"}}},
	}
	round2 := kube.Inventory{
		ClusterID: 1, Cluster: "prod",
		Nodes:     []kube.InventoryNode{{Name: "kn-1", InternalIPs: []string{"10.40.0.1"}}},
		Workloads: []kube.InventoryWorkload{{Kind: "Deployment", Namespace: "shop", Name: "web", Status: "healthy", Desired: 1, Ready: 1, Pods: []string{"web-6a1b2c3d4-new34"}}},
	}
	m.rememberPods([]kube.Inventory{round1})
	m.rememberPods([]kube.Inventory{round2})

	recent := m.recentPodsByWorkload(1)
	if !slices.Contains(recent["Deployment/shop/web"], "web-7f9b8c7d4-old12") {
		t.Fatalf("retired pod was forgotten immediately: %+v", recent)
	}
	cluster := clusterOf(round2, recent)
	if len(cluster.Workloads) != 1 || len(cluster.Workloads[0].Pods) != 1 || !slices.Contains(cluster.Workloads[0].RecentPods, "web-7f9b8c7d4-old12") {
		t.Fatalf("clusterOf did not preserve retired pod in RecentPods without inflating Pods: %+v", cluster.Workloads)
	}
	// Trace still reporting the retired pod name continues attaching to the stable Deployment workload.
	obs := discover.FromCluster(cluster, discover.ServiceHints{
		Hosts: []discover.ServiceHost{{Service: "web", Namespace: "shop", Environment: "prod", Host: "web-7f9b8c7d4-old12"}},
	})
	wantWorkloadRef := "wl:" + discover.WorkloadKey(1, "shop", "Deployment", "web")
	wantSvcRef := "svc:" + discover.ServiceKey("shop", "prod", "web")
	linked := false
	for _, e := range obs.Edges {
		if e.From == wantSvcRef && e.To == wantWorkloadRef && e.Relation == discover.RunsOn {
			linked = true
		}
	}
	if !linked {
		t.Fatalf("trace from retired pod did not stay linked to stable workload: %+v", obs.Edges)
	}
}

package topology

import (
	"context"
	"net/netip"
	"sync"
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/kube"
	"picus/internal/topology/discover"
)

type fakeKube struct {
	mu   sync.Mutex
	list []kube.Inventory
	err  error
	boom bool
}

func (f *fakeKube) Inventories(context.Context) ([]kube.Inventory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.boom {
		panic("inventory bug")
	}
	return f.list, f.err
}

func (f *fakeKube) set(list ...kube.Inventory) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = list
}

func TestInventoryClusterIPServiceOwnershipReachesGraph(t *testing.T) {
	endpoint := netip.MustParseAddrPort("10.96.0.10:80")
	inv := kube.Inventory{ClusterID: 1, Cluster: "prod",
		Nodes: []kube.InventoryNode{{Name: "worker", InternalIPs: []string{"10.40.0.1"}}},
		Workloads: []kube.InventoryWorkload{
			{Kind: "Deployment", Namespace: "shop", Name: "blue", ServiceAddresses: []netip.AddrPort{endpoint}},
			{Kind: "Deployment", Namespace: "shop", Name: "green", ServiceAddresses: []netip.AddrPort{endpoint}},
		},
		ServiceEndpoints: map[netip.AddrPort]kube.InventoryService{endpoint: {Namespace: "shop", Name: "orders"}},
	}
	host := discover.HostLinks{Host: discover.ManagedHost{DeviceID: 1, Name: "worker", Interfaces: []edgeproto.Interface{
		{Name: "eth0", Addrs: []string{"10.40.0.1/24"}, Up: true},
	}}}
	host.Conns = []discover.Conn{{PID: 10, Process: "frontend", RemoteAddr: endpoint.Addr().String(), RemotePort: endpoint.Port(), Count: 1}}
	links := discover.FromConnections([]discover.HostLinks{host}, clusterOf(inv))

	f := newFixture()
	ids := make(map[string]int64, len(links.Nodes))
	for i, n := range links.Nodes {
		ids[n.Ref] = int64(i + 1)
	}
	for _, n := range links.Nodes {
		f.node(ids[n.Ref], string(n.Kind), n.Name, ids[n.Owner])
		row := &f.snap.nodes[len(f.snap.nodes)-1]
		row.Key, row.Attrs = n.Key, n.Attrs
	}
	for i, e := range links.Edges {
		f.edge(int64(i+1), ids[e.From], ids[e.To], string(e.Relation), e.Detail, 0)
		if e.Traffic {
			f.snap.edges[len(f.snap.edges)-1].LastTraffic = &testNow
		}
	}
	g := build(f.snap, staleAfter, true, true)
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, nil))
	serviceKey := discover.ServiceKey("shop", "", "orders")
	backends := map[string]bool{"blue": true, "green": true}
	traffic := 0
	for _, e := range g.edges {
		from, to := g.nodes[e.From].row, g.nodes[e.To].row
		view := presentEdge(e)
		if view.Detail[discover.EdgeCandidate] == true {
			if from.Key != serviceKey || to.Kind != string(discover.KindWorkload) || !backends[to.Name] ||
				view.LastTrafficAt != nil || view.Detail["count"] != 0 {
				t.Fatalf("unexpected candidate %s -> %s: %+v", from.Name, to.Name, view)
			}
			delete(backends, to.Name)
			continue
		}
		if from.Name != "frontend@worker" || to.Kind != string(discover.KindService) || to.Key != serviceKey || view.LastTrafficAt == nil {
			t.Fatalf("unexpected observed link %s -> %s: %+v", from.Name, to.Name, view)
		}
		traffic += e.Sources[0].row.Detail["count"].(int)
	}
	if len(g.edges) != 3 || len(backends) != 0 || traffic != 1 {
		t.Fatalf("graph has %d links, missing candidates %v, and traffic %d; want three links and traffic 1", len(g.edges), backends, traffic)
	}
}

// TestKubeSource: a cluster the account may not read fails with kube's reason and its parameters,
// a busy Edge defers the cluster to the next round keeping its last result, the pod names of the
// last good read stay for the traces source, and a panic in package kube fails nothing else.
func TestKubeSource(t *testing.T) {
	e := setup(t)
	k := &fakeKube{}
	e.mod.UseKube(k)
	good := kube.Inventory{ClusterID: 1, Cluster: "prod",
		Nodes:     []kube.InventoryNode{{Name: "kn-1", Hostname: "kn-1", InternalIPs: []string{"10.40.0.1"}, Ready: true}},
		Workloads: []kube.InventoryWorkload{{Kind: "Deployment", Namespace: "ns", Name: "web", Status: "healthy", Pods: []string{"Web-1"}}}}
	forbidden := kube.Inventory{ClusterID: 2, Cluster: "staging",
		Err: &kube.Reason{Code: "forbidden", Params: map[string]any{"resource": "pods"}}}
	runs := func() map[string]run {
		t.Helper()
		var body struct {
			Sources []struct {
				Source string `json:"source"`
				Runs   []run  `json:"runs"`
			} `json:"sources"`
		}
		e.do("GET", "/api/v1/topology/discovery", "viewer", nil, &body)
		out := map[string]run{}
		for _, s := range body.Sources {
			for _, r := range s.Runs {
				if s.Source == "kube" {
					out[r.Scope] = r
				}
			}
		}
		return out
	}

	k.set(good, forbidden)
	e.mod.runKube(context.Background(), k)
	got := runs()
	if r := got["1"]; !r.OK || r.Nodes == 0 {
		t.Fatalf("cluster 1: %+v", r)
	}
	if r := got["2"]; r.Error == nil || r.Error.Code != "cluster_unreachable" ||
		r.Error.Params["reason"] != "forbidden" || r.Error.Params["resource"] != "pods" || len(r.Notes) != 0 {
		t.Fatalf("cluster 2: %+v %+v", r, r.Error)
	}
	if e.count(`SELECT count(*) FROM topology_runs WHERE scope = '2' AND error_params->>'resource' = 'pods' AND notes = '[]'::jsonb`) != 1 {
		t.Fatal("the reason's parameters are not stored in error_params")
	}
	if !e.mod.containerNames(context.Background()).Has("web-1") {
		t.Fatal("pod names not remembered")
	}

	busy := good
	busy.Err, busy.Nodes, busy.Workloads = &kube.Reason{Code: "edge_busy"}, nil, nil
	k.set(busy, forbidden)
	e.mod.runKube(context.Background(), k)
	r := runs()["1"]
	if !r.OK || r.Error != nil || r.Nodes != got["1"].Nodes || len(r.Notes) != 1 || r.Notes[0].Code != "retry_later" {
		t.Fatalf("busy cluster: %+v", r)
	}
	if !e.mod.containerNames(context.Background()).Has("web-1") {
		t.Fatal("a busy cluster lost its pod names")
	}

	k.boom = true
	e.mod.runKube(context.Background(), k)
	if r := runs()["1"]; !r.OK {
		t.Fatalf("after a panic: %+v", r)
	}
}

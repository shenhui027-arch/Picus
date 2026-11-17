package topology

import (
	"context"
	"sync"
	"testing"

	"picus/internal/kube"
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

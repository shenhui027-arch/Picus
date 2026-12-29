package kube

import (
	"context"
	"testing"
	"time"
)

func TestInventoryRetainsListCoverage(t *testing.T) {
	r := row{ID: 1, Name: "east"}
	m := &Module{cache: newCache()}
	m.clients = newClients(m)
	m.clients.byID[r.ID] = &clusterClient{row: r}
	at := time.Now().Add(-time.Second)
	ready := make(chan struct{})
	close(ready)
	for name, list := range map[string]any{
		resNodes: listing[nodeItem]{at: at}, resPods: listing[podItem]{at: at}, resServices: listing[Service]{at: at},
		resReplicaSets: listing[ownerItem]{at: at, truncated: true},
		resDeployments: listing[workloadItem]{at: at}, resStatefulSets: listing[workloadItem]{at: at},
		resDaemonSets: listing[workloadItem]{at: at}, resJobs: listing[workloadItem]{at: at}, resCronJobs: listing[workloadItem]{at: at},
	} {
		m.cache.entries[cacheKey{cluster: r.ID, resource: name}] = &cacheEntry{ready: ready, at: at, value: list}
	}
	inv := m.inventory(context.Background(), r)
	if inv.Err != nil || !inv.Truncated || len(inv.Resources) != 9 || !inv.Resources[resReplicaSets].Truncated {
		t.Fatalf("a truncated owner lookup was lost: %+v", inv)
	}
	if read := inv.Resources[resDeployments]; read.Failed || read.Truncated || !read.At.Equal(at) {
		t.Fatalf("the empty cached deployment list lost its own timestamp or status: %+v", read)
	}
	if read := inventoryResource(&result[workloadItem]{err: context.DeadlineExceeded}); !read.Failed || !read.At.IsZero() {
		t.Fatalf("a failed read became an empty snapshot: %+v", read)
	}
}

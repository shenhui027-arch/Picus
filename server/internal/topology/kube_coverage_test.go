package topology

import (
	"context"
	"testing"
	"time"

	"picus/internal/kube"
	"picus/internal/topology/discover"
)

func completeInventory(at time.Time) kube.Inventory {
	inv := kube.Inventory{ClusterID: 1, Cluster: "east", Resources: map[string]kube.InventoryResource{}}
	for _, name := range []string{"pods", "nodes", "services", "replicasets", "deployments", "statefulsets", "daemonsets", "jobs", "cronjobs"} {
		inv.Resources[name] = kube.InventoryResource{At: at}
	}
	return inv
}

func TestKubeCoverageFollowsOwnerListsAndSnapshotAge(t *testing.T) {
	inv := completeInventory(testNow)
	older := testNow.Add(-time.Minute)
	inv.Resources["replicasets"] = kube.InventoryResource{At: older}
	inv.Resources["jobs"] = kube.InventoryResource{Failed: true}
	delete(inv.Resources, "daemonsets")
	reads := kubeCoverage(inv)
	if got := reads["deployments"]; got.State != readComplete || got.LastCompleteAt == nil || !got.LastCompleteAt.Equal(older) {
		t.Fatalf("cached owner read was advanced: %+v", got)
	}
	if reads["jobs"].State != readFailed || reads["cronjobs"].State != readPartial || reads["daemonsets"].State != readPartial ||
		reads["statefulsets"].State != readComplete || reads.state() != readPartial {
		t.Fatalf("missing and failed lists were not isolated: %+v", reads)
	}
	inv = completeInventory(testNow)
	inv.Truncated = true
	if got := kubeCoverage(inv)["deployments"]; got.State != readPartial {
		t.Fatalf("unattributed truncation allowed an absence: %+v", got)
	}
	inv.Resources["pods"] = kube.InventoryResource{At: testNow, Truncated: true}
	reads = kubeCoverage(inv)
	if reads["deployments"].State != readPartial || reads["jobs"].State != readPartial || reads["nodes"].State != readComplete {
		t.Fatalf("pod truncation did not respect list dependencies: %+v", reads)
	}
}

func TestKubeGapsCannotConfirmServiceOrHostOutages(t *testing.T) {
	f := stateFixture()
	old := testNow.Add(-time.Hour)
	stale := []sourceSeen{{Source: "kube", LastSeen: old}}
	f.snap.nodes = append(f.snap.nodes,
		nodeRow{ID: 3, Kind: "cluster", Attrs: map[string]any{discover.AttrKubeClusterID: float64(1)}},
		nodeRow{ID: 4, Kind: "workload", Sources: stale, Attrs: map[string]any{
			discover.AttrKubeClusterID: float64(1), discover.AttrSubtype: "deployment", discover.AttrWorkloadStatus: "down"}},
		nodeRow{ID: 5, Kind: "host", Sources: stale})
	f.snap.edges = append(f.snap.edges,
		edgeRow{From: 1, To: 4, Source: "kube", Relation: relationRunsOn, LastSeen: old},
		edgeRow{From: 5, To: 3, Source: "kube", Relation: relationBelongsTo, LastSeen: old})
	f.call(3, 1, 2, time.Minute)
	inv := completeInventory(testNow)
	inv.Resources["nodes"] = kube.InventoryResource{At: testNow, Truncated: true}
	inv.Resources["replicasets"] = kube.InventoryResource{Failed: true}
	f.snap.runs = append(f.snap.runs,
		run{Source: "kube", Scope: "2", OK: true, FinishedAt: &testNow, Resources: kubeCoverage(completeInventory(testNow))},
		run{Source: "kube", Scope: "1", OK: true, FinishedAt: &testNow, Resources: kubeCoverage(inv)})
	for _, tc := range []struct {
		reads resourceCoverage
		want  string
	}{
		{kubeCoverage(inv), presenceUnknown},
		{kubeCoverage(completeInventory(old)), presenceUnknown},
		{kubeCoverage(completeInventory(testNow)), presenceDisconnected},
	} {
		f.snap.runs[len(f.snap.runs)-1].Resources = tc.reads
		g := judgeEdges(f)
		if call, host := edgeState(t, g), g.nodes[5].presence; call.State != tc.want || host.State != tc.want {
			t.Fatalf("call %+v, host %+v, want %s", call, host, tc.want)
		}
	}
}

func TestKubeAbsenceRequiresCompleteEnumeration(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	k := &fakeKube{}
	e.mod.UseKube(k)
	collect := func(inv kube.Inventory) {
		t.Helper()
		k.set(inv)
		e.mod.runKube(ctx, k)
	}
	first := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Microsecond)
	good := completeInventory(first)
	good.Workloads = []kube.InventoryWorkload{
		{Kind: "Deployment", Namespace: "shop", Name: "api", Status: "healthy"},
		{Kind: "StatefulSet", Namespace: "shop", Name: "db", Status: "healthy"},
	}
	collect(good)
	api := e.keyNode(discover.WorkloadKey(1, "shop", "Deployment", "api"))
	db := e.keyNode(discover.WorkloadKey(1, "shop", "StatefulSet", "db"))
	check := func(id int64, wantState, wantLife string) {
		t.Helper()
		snap, err := e.mod.store.load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		h := e.mod.health(snap, nil)
		g := build(snap, e.mod.staleAfterFor, false, true)
		g.present(snap, h)
		if n := g.nodes[id]; n == nil || n.presence.State != wantState {
			t.Fatalf("node %d: %+v, want %s", id, n, wantState)
		}
		if edges := g.adj[id]; len(edges) != 1 || edges[0].presence.State != wantState {
			t.Fatalf("membership of %d: %+v, want %s", id, edges, wantState)
		}
		if end := newLives(snap, h).of(id); end.state != wantLife {
			t.Fatalf("traffic endpoint %d: %+v, want %s", id, end, wantLife)
		}
	}
	check(api, presenceOnline, lifeUp)
	e.age(api, "kube", 10*time.Minute)
	e.age(db, "kube", 10*time.Minute)
	partial := completeInventory(time.Now().UTC())
	partial.Resources["deployments"] = kube.InventoryResource{Failed: true}
	collect(partial)
	check(api, presenceUnknown, lifeUnknown)
	check(db, presenceDisconnected, lifeDown)

	truncated := completeInventory(time.Now().UTC())
	truncated.Truncated = true
	truncated.Resources["replicasets"] = kube.InventoryResource{At: time.Now().UTC(), Truncated: true}
	collect(truncated)
	e.age(api, "kube", 8*24*time.Hour)
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter); err != nil {
		t.Fatal(err)
	}
	check(api, presenceUnknown, lifeUnknown)
	runs, err := e.mod.store.runs(ctx)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %+v, %v", runs, err)
	}
	got := runs[0].Resources["deployments"]
	if runs[0].CollectionState != readPartial || runs[0].LastSuccessAt == nil || !runs[0].LastSuccessAt.Equal(first) ||
		got.State != readPartial || got.LastCompleteAt == nil || !got.LastCompleteAt.Equal(first) {
		t.Fatalf("partial read advanced the last complete snapshot: %+v", runs[0])
	}
	for _, code := range []string{"edge_busy", "forbidden"} {
		collect(kube.Inventory{ClusterID: 1, Cluster: "east", Err: &kube.Reason{Code: code}})
		check(api, presenceUnknown, lifeUnknown)
	}
	collect(good)
	check(api, presenceOnline, lifeUp)
	e.age(api, "kube", 10*time.Minute)
	k.err = context.DeadlineExceeded
	e.mod.runKube(ctx, k)
	check(api, presenceUnknown, lifeUnknown)
	k.err = nil
	collect(completeInventory(time.Now().UTC()))
	check(api, presenceDisconnected, lifeDown)
}

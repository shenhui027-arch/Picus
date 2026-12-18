package topology

import (
	"fmt"
	"reflect"
	"testing"

	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

// fusionFixture: two applications of services on hosts behind one switch, a database on a host,
// and a Kubernetes cluster holding two workloads.
//
//	web -calls-> api -calls-> db-svc -depends_on-> pg (middleware on host-db)
//	web, api run on host-a; worker runs on host-b; host-a, host-b, host-db link to sw1
//	web, api, worker belong to app shop; wl-1, wl-2 belong to cluster k1
func fusionFixture() *fusionView {
	f := newFixture()
	f.node(1, "service", "web", 0)
	f.node(2, "service", "api", 0)
	f.node(3, "service", "db-svc", 0)
	f.node(4, "middleware", "pg", 7)
	f.node(5, "host", "host-a", 0)
	f.node(6, "host", "host-b", 0)
	f.node(7, "host", "host-db", 0)
	f.node(8, "network_device", "sw1", 0)
	f.node(9, "service", "worker", 0)
	f.node(10, "application", "shop", 0)
	f.node(11, "cluster", "k1", 0)
	f.node(12, "workload", "wl-1", 0)
	f.node(13, "workload", "wl-2", 0)
	f.edge(100, 1, 2, "calls", nil, 0)
	f.edge(101, 2, 3, "calls", nil, 0)
	f.edge(102, 3, 4, "depends_on", nil, 0)
	f.edge(103, 4, 7, "runs_on", nil, 0)
	f.edge(104, 1, 5, "runs_on", nil, 0)
	f.edge(105, 2, 5, "runs_on", nil, 0)
	f.edge(106, 9, 6, "runs_on", nil, 0)
	f.edge(107, 5, 8, "connects", nil, 0)
	f.edge(108, 6, 8, "connects", nil, 0)
	f.edge(109, 7, 8, "connects", nil, 0)
	f.edge(110, 1, 10, "belongs_to", nil, 0)
	f.edge(111, 9, 10, "belongs_to", nil, 0)
	f.edge(112, 12, 11, "belongs_to", nil, 0)
	f.edge(113, 13, 11, "belongs_to", nil, 0)
	f.snap.nodes[3].Attrs[discover.AttrAddress] = "0.0.0.0:5432" // pg
	f.snap.nodes[11].Attrs[discover.AttrKubeNamespace] = "jobs"  // wl-1
	return newFusionView(build(f.snap, staleAfter, true, true), nil)
}

func TestFusionLinks(t *testing.T) {
	v := fusionFixture()
	for _, c := range []struct {
		name   string
		a, b   int64
		kind   string
		hops   int
		toward int
		path   []string
	}{
		{"same node", 5, 5, incidents.LinkSameNode, 0, 0, []string{"host-a"}},
		{"caller to callee", 1, 2, incidents.LinkCalls, 1, 1, []string{"web", "api"}},
		{"callee to caller", 2, 1, incidents.LinkCalls, 1, -1, []string{"api", "web"}},
		{"two calls away", 1, 3, incidents.LinkCalls, 2, 1, []string{"web", "api", "db-svc"}},
		{"service on its host", 9, 6, incidents.LinkRunsOn, 1, 1, []string{"worker", "host-b"}},
		{"host under a service", 5, 2, incidents.LinkRunsOn, 1, -1, []string{"host-a", "api"}},
		{"middleware under a service", 4, 3, incidents.LinkCalls, 1, -1, []string{"pg", "db-svc"}},
		// Runs-on and depends-on on one walk: as close as the looser of the two.
		{"host under the middleware's caller", 7, 3, incidents.LinkCalls, 2, -1, []string{"host-db", "pg", "db-svc"}},
		{"two services on one host", 1, 2, incidents.LinkCalls, 1, 1, []string{"web", "api"}},
		{"host and its switch", 6, 8, incidents.LinkNetwork, 1, 0, []string{"host-b", "sw1"}},
		{"switch and a service on a host behind it", 8, 9, incidents.LinkNetwork, 2, 0, []string{"sw1", "host-b", "worker"}},
	} {
		got := v.Link([]int64{c.a}, []int64{c.b}, 2)
		if got.Kind != c.kind || got.Hops != c.hops || got.Toward != c.toward || !reflect.DeepEqual(got.Path, c.path) {
			t.Errorf("%s: got %+v", c.name, got)
		}
		// Asked again, the view answers from memory, the same.
		if again := v.Link([]int64{c.a}, []int64{c.b}, 2); !reflect.DeepEqual(again, got) {
			t.Errorf("%s again: got %+v", c.name, again)
		}
	}

	// Meeting at a host that both run on: co-located; at a dependency: a shared dependency.
	f := newFixture()
	f.node(1, "service", "s1", 0)
	f.node(2, "service", "s2", 0)
	f.node(3, "host", "h", 0)
	f.node(4, "middleware", "cache", 0)
	f.node(5, "service", "s3", 0)
	f.edge(10, 1, 3, "runs_on", nil, 0)
	f.edge(11, 2, 3, "runs_on", nil, 0)
	f.edge(12, 5, 4, "depends_on", nil, 0)
	f.edge(13, 2, 4, "depends_on", nil, 0)
	v2 := newFusionView(build(f.snap, staleAfter, true, true), nil)
	if got := v2.Link([]int64{1}, []int64{2}, 2); got.Kind != incidents.LinkCoLocated || got.Toward != 0 {
		t.Errorf("co-located: %+v", got)
	}
	if got := v2.Link([]int64{5}, []int64{2}, 2); got.Kind != incidents.LinkSharedDependency || got.Toward != 0 {
		t.Errorf("shared dependency: %+v", got)
	}

	// Not related: beyond the hops, through an application, a cluster or a switch, or only through a
	// common caller.
	for _, c := range []struct {
		name string
		a, b int64
		hops int
	}{
		{"beyond the hops", 1, 4, 2},
		{"through an application", 1, 9, 4},
		{"through a cluster", 12, 13, 4},
		{"through a switch", 5, 6, 4},
	} {
		if got := v.Link([]int64{c.a}, []int64{c.b}, c.hops); got.Kind != "" {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
	if got := v.Link([]int64{2}, []int64{9}, 4); got.Kind != "" {
		// api and worker share nothing but the switch their hosts link to.
		t.Errorf("api and worker: %+v", got)
	}
}

func TestFusionNetworkLinkHasNoDirection(t *testing.T) {
	// H-01 (rc.4): runs_on and connects in the same path used to give Toward 1.
	f := newFixture()
	f.node(1, "host", "hadoop101", 0)
	f.node(2, "host", "hadoop102", 0)
	f.node(3, "middleware", "nginx@hadoop101:80", 1)
	f.snap.nodes[2].Attrs[discover.AttrAddress] = "0.0.0.0:80"
	f.edge(10, 3, 1, "runs_on", nil, 0)
	f.edge(11, 1, 2, "connects", nil, 0)
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)

	got := v.Link([]int64{3}, []int64{2}, 2)
	if got.Kind != incidents.LinkNetwork || got.Hops != 2 || got.Toward != 0 ||
		!reflect.DeepEqual(got.Path, []string{"nginx@hadoop101:80", "hadoop101", "hadoop102"}) {
		t.Errorf("middleware to peer host: %+v", got)
	}
	if got := v.Link([]int64{2}, []int64{3}, 2); got.Kind != incidents.LinkNetwork || got.Toward != 0 {
		t.Errorf("peer host to middleware: %+v", got)
	}
	if got := v.Link([]int64{3}, []int64{1}, 2); got.Kind != incidents.LinkRunsOn || got.Toward != 1 {
		t.Errorf("middleware to its host: %+v", got)
	}
}

// A node reached first on a walk that went down is reached again, later, on one that did not: only
// the second may go on up.
func TestFusionLinkVisitsEachWay(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "s", 0)
	f.node(2, "service", "x", 0)
	f.node(3, "service", "m", 0)
	f.node(4, "service", "t", 0)
	f.edge(10, 1, 2, "calls", nil, 0) // s calls x
	f.edge(11, 2, 3, "calls", nil, 0) // x calls m
	f.edge(12, 3, 1, "calls", nil, 0) // m calls s: from s, m is one step down
	f.edge(13, 3, 4, "calls", nil, 0) // m calls t
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	got := v.Link([]int64{1}, []int64{4}, 3)
	if got.Kind != incidents.LinkCalls || got.Hops != 3 || got.Toward != 1 || !reflect.DeepEqual(got.Path, []string{"s", "x", "m", "t"}) {
		t.Fatalf("got %+v", got)
	}
}

// What nearly everything depends on is no common dependency: two of its callers are not related
// through it, though each is related to it.
func TestFusionLinkSkipsBusyDependencies(t *testing.T) {
	f := newFixture()
	f.node(1, "middleware", "registry", 0)
	for i := int64(2); i <= 2+maxSharedDependents; i++ {
		f.node(i, "service", fmt.Sprintf("svc-%d", i), 0)
		f.edge(100+i, i, 1, "depends_on", nil, 0)
	}
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	if got := v.Link([]int64{2}, []int64{3}, 2); got.Kind != "" {
		t.Errorf("through a busy dependency: %+v", got)
	}
	if got := v.Link([]int64{2}, []int64{1}, 2); got.Kind != incidents.LinkCalls || got.Hops != 1 {
		t.Errorf("to the dependency itself: %+v", got)
	}
}

func TestFusionLocate(t *testing.T) {
	v := fusionFixture()
	v.aliases = []aliasRow{{NodeID: 6, Type: "ip", Value: "10.0.0.6"}, {NodeID: 7, Type: "ip", Value: "10.0.0.7"}}
	// One workload name in one namespace of two clusters.
	for i, cluster := range []string{"k1", "k2"} {
		id := int64(14 + i)
		v.g.nodes[id] = &gnode{row: &nodeRow{ID: id, Kind: "workload", Name: "wl-3",
			Attrs: map[string]any{discover.AttrKubeNamespace: "jobs", discover.AttrKubeCluster: cluster}}}
		v.g.order = append(v.g.order, id)
	}
	for _, c := range []struct {
		name                           string
		kind, cluster, namespace, what string
		want                           []int64
	}{
		{"service", incidents.ObjectService, "", "", "api", []int64{2}},
		{"service in a namespace", incidents.ObjectService, "", "shop", "api", []int64{2}},
		{"host by name", incidents.ObjectHost, "", "", "host-db", []int64{7}},
		{"host by address", incidents.ObjectHost, "", "", "10.0.0.6", []int64{6}},
		{"instance of a host", incidents.ObjectInstance, "", "", "10.0.0.6:9100", []int64{6}},
		{"instance of a middleware", incidents.ObjectInstance, "", "", "10.0.0.7:5432", []int64{4}},
		{"instance by host name", incidents.ObjectInstance, "", "", "host-db:5432", []int64{4}},
		{"workload", incidents.ObjectWorkload, "", "x", "wl-2", []int64{13}},
		{"workload in its namespace", incidents.ObjectWorkload, "", "jobs", "wl-1", []int64{12}},
		{"workload in another namespace", incidents.ObjectWorkload, "", "web", "wl-1", nil},
		{"workload of one cluster", incidents.ObjectWorkload, "k2", "jobs", "wl-3", []int64{15}},
		{"workload of an unknown cluster", incidents.ObjectWorkload, "", "jobs", "wl-3", nil},
		// A pod is not in the stored graph; its node or instance labels do not stand for it.
		{"pod", incidents.ObjectPod, "", "x", "api-7d9f", nil},
		{"a host is not a service", incidents.ObjectService, "", "", "host-a", nil},
		{"nothing known", incidents.ObjectService, "", "", "elsewhere", nil},
	} {
		got := v.Locate(c.kind, c.what, incidents.Scope{Cluster: c.cluster, Namespace: c.namespace})
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// Entry walks from an object to what depends on it until an entry service: from the database's host
// through the database and the services calling it to the one users call; a machine nothing of the
// kind uses has none, and the walk does not pass a hub (the application).
func TestFusionEntry(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "web", 0)
	f.node(2, "service", "api", 0)
	f.node(3, "middleware", "pg", 4)
	f.node(4, "host", "host-db", 0)
	f.node(5, "host", "host-b", 0)
	f.node(6, "service", "worker", 0)
	f.node(7, "application", "shop", 0)
	f.edge(100, 1, 2, "calls", nil, 0)
	f.edge(101, 2, 3, "depends_on", nil, 0)
	f.edge(102, 3, 4, "runs_on", nil, 0)
	f.edge(103, 6, 5, "runs_on", nil, 0)
	f.edge(104, 6, 7, "belongs_to", nil, 0)
	f.edge(105, 1, 7, "belongs_to", nil, 0)
	f.snap.nodes[0].Attrs[discover.AttrEntry] = true // web
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	if got := v.Entries([]int64{4}, 3, ""); len(got) != 1 || !reflect.DeepEqual(got[0].Path, []string{"host-db", "pg", "api", "web"}) {
		t.Errorf("from host-db: %v", got)
	}
	if got := v.Entries([]int64{4}, 2, ""); len(got) != 0 {
		t.Errorf("from host-db within 2 hops: %v", got)
	}
	if got := v.Entries([]int64{1}, 2, ""); len(got) != 1 || !reflect.DeepEqual(got[0].Path, []string{"web"}) {
		t.Errorf("web itself: %v", got)
	}
	if got := v.Entries([]int64{5}, 4, ""); len(got) != 0 {
		t.Errorf("from host-b: %v", got)
	}
}

func TestFusionEntriesRespectHostScopeCyclesAndIdentity(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host", 0)
	f.node(2, "service", "unrelated", 0)
	f.node(3, "service", "orders", 0)
	f.node(4, "service", "gateway", 0)
	f.node(5, "service", "gateway", 0)
	for _, id := range []int{2, 4, 5} {
		f.snap.nodes[id-1].Attrs[discover.AttrEntry] = true
	}
	f.snap.nodes[3].Attrs[discover.AttrNamespace] = "shop"
	f.snap.nodes[3].Attrs[discover.AttrEnvironment] = "prod"
	f.edge(101, 2, 1, "runs_on", nil, 0)
	f.edge(102, 3, 1, "runs_on", nil, 0)
	f.edge(103, 5, 3, "calls", nil, 0)
	f.edge(104, 4, 3, "calls", nil, 0)
	f.edge(105, 3, 4, "calls", nil, 0)
	f.edge(106, 4, 2, "calls", nil, 0)
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	all := v.Entries([]int64{1}, 6, "")
	if len(all) != 3 || all[0].NodeID != 2 || all[1].NodeID != 4 || all[2].NodeID != 5 {
		t.Fatalf("all: %+v", all)
	}
	selected := v.Entries([]int64{1}, 6, "Orders")
	if len(selected) != 2 || selected[0].Namespace != "shop" || selected[0].Environment != "prod" || !reflect.DeepEqual(selected[0].Path, []string{"host", "orders", "gateway"}) || selected[1].NodeID != 5 {
		t.Fatalf("on host: %+v", selected)
	}
	if got := v.Entries([]int64{99}, 6, ""); len(got) != 0 {
		t.Fatalf("unknown: %+v", got)
	}
}

func TestFusionUsesCurrentImpactPaths(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "h1", 0)
	f.node(2, "host", "h2", 0)
	f.node(3, "service", "redis", 0)
	f.node(4, "service", "entry", 0)
	f.node(5, "service", "probe", 0)
	f.snap.nodes[3].Attrs[discover.AttrEntry] = true
	f.snap.nodes[4].Attrs[discover.AttrEntry] = true
	f.edge(10, 3, 1, relationRunsOn, nil, 0)
	f.edge(11, 3, 2, relationRunsOn, nil, 0)
	f.edge(12, 4, 3, relationCalls, nil, 0)
	f.edge(13, 5, 3, relationTalksTo, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	v := newFusionView(g, nil)
	if got := v.Entries([]int64{1}, 4, ""); len(got) != 0 {
		t.Fatalf("redundant deployment propagated through its caller: %+v", got)
	}
	if got := v.Entries([]int64{3}, 4, ""); len(got) != 1 || got[0].NodeID != 4 {
		t.Fatalf("unexpected entries from actual calls and TCP observations: %+v", got)
	}
	if got := v.Link([]int64{5}, []int64{3}, 1); len(got.Path) > 0 {
		t.Fatalf("grouped via a TCP observation: %+v", got)
	}
	g.nodes[2].presence.State = presenceDisconnected
	if got := newFusionView(g, nil).Entries([]int64{1}, 4, ""); len(got) != 1 || got[0].NodeID != 4 {
		t.Fatalf("offline deployment masked real dependency: %+v", got)
	}
}

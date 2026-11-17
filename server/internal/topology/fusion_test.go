package topology

import (
	"reflect"
	"testing"

	"picus/internal/incidents"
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
	return &fusionView{g: build(f.snap, staleAfter, true, true)}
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
		{"host under the middleware's caller", 7, 3, incidents.LinkRunsOn, 2, -1, []string{"host-db", "pg", "db-svc"}},
		{"two services on one host", 1, 2, incidents.LinkCalls, 1, 1, []string{"web", "api"}},
		{"host and its switch", 6, 8, incidents.LinkNetwork, 1, 1, []string{"host-b", "sw1"}},
		{"switch and a service on a host behind it", 8, 9, incidents.LinkNetwork, 2, -1, []string{"sw1", "host-b", "worker"}},
	} {
		got := v.Link([]int64{c.a}, []int64{c.b}, 2)
		if got.Kind != c.kind || got.Hops != c.hops || got.Toward != c.toward || !reflect.DeepEqual(got.Path, c.path) {
			t.Errorf("%s: got %+v", c.name, got)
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
	v2 := &fusionView{g: build(f.snap, staleAfter, true, true)}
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

func TestFusionLocate(t *testing.T) {
	v := fusionFixture()
	v.aliases = []aliasRow{{NodeID: 6, Type: "ip", Value: "10.0.0.6"}}
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   []int64
	}{
		{"service", map[string]string{"service": "api"}, []int64{2}},
		{"instance by address", map[string]string{"instance": "10.0.0.6:9100"}, []int64{6}},
		{"node name", map[string]string{"nodename": "host-db"}, []int64{7}},
		{"workload", map[string]string{"deployment": "wl-2", "namespace": "x"}, []int64{13}},
		{"nothing known", map[string]string{"service": "elsewhere"}, nil},
	} {
		got := v.Locate("", c.labels)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

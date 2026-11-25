package topology

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	filecatalog "picus/internal/catalog"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

func mapFixtureNode(f *fixture, id int64, kind, name, subtype string, owner int64) map[string]any {
	f.node(id, kind, name, owner)
	attrs := f.snap.nodes[len(f.snap.nodes)-1].Attrs
	if subtype != "" {
		attrs[discover.AttrSubtype] = subtype
	}
	return attrs
}

func mapFixtureEdge(f *fixture, id, from, to int64, relation, source string, detail map[string]any) {
	f.edge(id, from, to, relation, detail, 0)
	f.snap.edges[len(f.snap.edges)-1].Source = source
}

func mapComponent(t *testing.T, view MapView, key string) MapComponent {
	t.Helper()
	for _, c := range view.Components {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("component %q missing from %+v", key, view.Components)
	return MapComponent{}
}

func TestBuildUnits(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "same-host", 0)
	for _, n := range []struct {
		id      int64
		subtype string
	}{
		{2, "postgresql"}, {3, "postgresql"}, {4, "redis-sentinel"}, {5, "redis"}, {6, "redis"},
		{7, "kafka"}, {8, "kafka"}, {9, "kafka-cluster"}, {10, "zookeeper"}, {11, "zookeeper"},
		{12, "starrocks_fe"}, {13, "starrocks_cn"}, {14, "redis"}, {15, "redis-sentinel"},
		{16, "zookeeper"},
	} {
		mapFixtureNode(f, n.id, MapKindMiddleware, n.subtype, n.subtype, 1)
	}
	f.snap.nodes[8].Key = "cluster/kafka/demo"
	f.edge(2, 2, 3, relationTalksTo, map[string]any{"port": 5432}, 0)
	f.edge(3, 2, 3, relationDependsOn, map[string]any{"via": "replication"}, time.Hour)
	mapFixtureEdge(f, 4, 4, 5, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	mapFixtureEdge(f, 5, 6, 5, relationDependsOn, "metrics", map[string]any{"via": "replication"})
	mapFixtureEdge(f, 6, 7, 9, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	mapFixtureEdge(f, 7, 8, 9, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	f.edge(8, 10, 11, relationTalksTo, map[string]any{"ports": []any{float64(2181), float64(2888)}}, 0)
	f.edge(9, 13, 12, relationTalksTo, map[string]any{"port": 9020}, 0)
	mapFixtureEdge(f, 10, 15, 5, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	mapFixtureEdge(f, 11, 15, 14, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	f.edge(12, 16, 10, relationTalksTo, map[string]any{"port": 2181}, 0)

	g := build(f.snap, staleAfter, true, false)
	want := []unit{
		{"unit:2", "postgresql", []int64{2}, "single"},
		{"unit:3", "postgresql", []int64{3}, "single"},
		{"unit:4", "redis", []int64{4, 5, 6}, "primary_replica"},
		{"unit:7", "kafka", []int64{7, 8}, "cluster"},
		{"unit:10", "zookeeper", []int64{10, 11}, "cluster"},
		{"unit:12", "starrocks", []int64{12, 13}, "split"},
		{"unit:14", "redis", []int64{14}, "single"},
		{"unit:15", "redis-sentinel", []int64{15}, "single"},
		{"unit:16", "zookeeper", []int64{16}, "single"},
	}
	if got := buildUnits(g, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("units = %+v, want %+v", got, want)
	}
	kept := buildUnits(g, keepSet{3: true, 6: true})
	if len(kept) != 2 || kept[1].Key != "unit:6" || kept[1].Topology != "single" {
		t.Fatalf("filtered units = %+v", kept)
	}
}

func TestBuildUnitsFromSiteClusterRules(t *testing.T) {
	const observer, engine = "prism-watcher", "prism-engine"
	previous := catalog.Active()
	site, err := catalog.Merge(previous, []filecatalog.Item[catalog.Family]{
		{File: "site.yaml", Value: catalog.Family{Family: observer, Kind: catalog.Middleware, Cluster: []string{"monitors:" + engine}}},
		{File: "site.yaml", Index: 1, Value: catalog.Family{
			Family: engine, Kind: catalog.Middleware, Tier: MapTierData, Abbr: "Pe",
			Cluster: []string{"peer_port", "split", "monitors:" + observer},
			Roles: []catalog.Role{
				{Role: "Control", Ports: []catalog.Port{{Port: 19001, Use: "peer"}}},
				{Role: "Compute", Ports: []catalog.Port{{Port: 19002, Use: "peer"}}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog.Use(site)
	t.Cleanup(func() { catalog.Use(previous) })

	f := newFixture()
	for i, subtype := range []string{observer, engine + "_control", engine + "_compute", observer, engine + "_control", engine} {
		mapFixtureNode(f, int64(i+1), MapKindMiddleware, subtype, subtype, 0)
	}
	f.edge(1, 1, 2, relationMonitors, nil, 0)
	f.edge(2, 1, 3, relationMonitors, nil, 0)
	f.edge(3, 3, 2, relationTalksTo, map[string]any{"port": 19001}, 0)
	f.edge(4, 4, 2, relationMonitors, nil, 0)
	f.edge(5, 4, 5, relationMonitors, nil, 0)
	f.edge(6, 6, 5, relationTalksTo, map[string]any{"port": 19001}, 0)

	g := build(f.snap, staleAfter, true, false)
	want := []unit{
		{"unit:1", engine, []int64{1, 2, 3}, "split"},
		{"unit:4", observer, []int64{4}, "single"},
		{"unit:5", engine, []int64{5, 6}, "cluster"},
	}
	if got := buildUnits(g, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("site units = %+v, want %+v", got, want)
	}
	c := mapComponent(t, buildMap(g, nil), "unit:1")
	if c.Family != engine || c.Tier != MapTierData || c.Abbr != "Pe" || c.Topology != "split" {
		t.Fatalf("component with monitored unit metadata = %+v", c)
	}
	f.edge(7, 2, 1, relationMonitors, nil, 0)
	want = append([]unit{
		{"unit:1", observer, []int64{1}, "single"},
		{"unit:2", engine, []int64{2, 3}, "split"},
	}, want[1:]...)
	if got := buildUnits(build(f.snap, staleAfter, true, false), nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("site units with monitoring cycle = %+v, want %+v", got, want)
	}
}

func TestMapComponentsAndRoles(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "z-host", 0)
	f.node(2, "host", "a-host", 0)
	mapFixtureNode(f, 3, MapKindService, "nginx", "", 0)[discover.AttrEntry] = true
	mapFixtureNode(f, 4, MapKindMiddleware, "edge-proxy", "haproxy", 1)
	mapFixtureNode(f, 5, "process", "keepalived-exporter@a-host", "", 2)
	mapFixtureNode(f, 6, MapKindMiddleware, "starrocks", "starrocks_fe", 2)
	mapFixtureNode(f, 7, MapKindMiddleware, "otelcol", "otelcol", 2)
	for _, id := range []int64{8, 9, 10} {
		attrs := mapFixtureNode(f, id, MapKindService, "worker", "", 0)
		attrs[discover.AttrNamespace], attrs[discover.AttrEnvironment] = "shop", "prod"
		if id == 10 {
			attrs[discover.AttrEnvironment] = "dev"
		}
	}
	f.edge(1, 8, 2, relationRunsOn, nil, 0)
	f.edge(2, 9, 1, relationRunsOn, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	components, keys := mapComponents(g, nil)
	if keys[8] != "service:shop/prod/worker" || keys[8] != keys[9] || keys[8] == keys[10] {
		t.Fatalf("service keys = %v", keys)
	}
	if c := components[keys[8]]; c.Instances != 2 || !slices.Equal(c.NodeIDs, []int64{8, 9}) ||
		!slices.Equal(c.HostIDs, []int64{1, 2}) {
		t.Fatalf("combined service = %+v", c)
	}
	for _, check := range []struct {
		id         int64
		tier, role string
	}{
		{3, MapTierApp, MapRoleEntry}, {4, MapTierAccess, MapRoleGateway}, {5, MapTierObservability, ""},
		{6, MapTierData, ""}, {7, MapTierObservability, ""},
	} {
		if c := components[keys[check.id]]; c.Tier != check.tier || c.Role != check.role {
			t.Errorf("component %d: tier=%s role=%s", check.id, c.Tier, c.Role)
		}
		if got := presentNode(g.nodes[check.id]).Role; got != check.role {
			t.Errorf("graph node %d role = %q, want %q", check.id, got, check.role)
		}
	}
}

func TestMapLinks(t *testing.T) {
	f := newFixture()
	f.node(1, MapKindService, "producer", 0)
	f.node(2, MapKindService, "consumer", 0)
	mapFixtureNode(f, 3, MapKindMiddleware, "orders-broker", "kafka", 0)
	mapFixtureNode(f, 4, MapKindMiddleware, "orders-topic", "kafka-cluster", 0)
	f.snap.nodes[3].Key = "cluster/kafka/orders"
	f.edge(10, 1, 3, relationTalksTo, map[string]any{"port": 9092}, 0)
	mapFixtureEdge(f, 11, 3, 4, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	mapFixtureEdge(f, 12, 1, 4, relationDependsOn, "traces", map[string]any{"via": "messaging", "rate": 50.0, "failed_rate": 1.0})
	mapFixtureEdge(f, 13, 4, 2, relationCalls, "traces", map[string]any{"via": "messaging", "rate": 20.0})
	mapFixtureEdge(f, 14, 1, 3, relationCalls, "manual", nil)
	f.edge(15, 3, 4, relationTalksTo, map[string]any{"port": 9092}, 0)

	g := build(f.snap, staleAfter, true, false)
	components, keys := mapComponents(g, nil)
	links := mapLinks(g, components, keys)
	if len(links) != 2 {
		t.Fatalf("links = %+v", links)
	}
	in, out := links[0], links[1]
	if in.From != keys[1] || in.To != keys[3] || out.From != keys[3] || out.To != keys[2] ||
		in.Mode != MapModeAsync || out.Mode != MapModeAsync || in.Protocol != "kafka" || out.Protocol != "kafka" {
		t.Fatalf("wrong producer → Kafka → consumer flow: %+v", links)
	}
	if in.Evidence != MapEvidenceManual || out.Evidence != MapEvidenceTrace || in.Port != 9092 ||
		!slices.Equal(in.EdgeIDs, []string{"e10", "e12", "e14"}) ||
		in.RPS == nil || *in.RPS != 50 || in.ErrRate == nil || *in.ErrRate != 0.02 || in.Status != statusWarn {
		t.Fatalf("wrong evidence or metrics: %+v", in)
	}
}

func TestMapSystems(t *testing.T) {
	f := newFixture()
	mapFixtureNode(f, 1, MapKindService, "frontend-proxy", "", 0)[discover.AttrEntry] = true
	f.node(2, MapKindService, "checkout", 0)
	mapFixtureNode(f, 3, MapKindService, "nginx", "", 0)[discover.AttrEntry] = true
	f.node(4, MapKindService, "ruoyi", 0)
	mapFixtureNode(f, 5, MapKindMiddleware, "haproxy", "haproxy", 0)
	mapFixtureNode(f, 6, MapKindMiddleware, "mysql", "mysql", 0)
	mapFixtureNode(f, 7, MapKindMiddleware, "kafka", "kafka", 0)
	mapFixtureEdge(f, 1, 1, 2, relationCalls, "traces", nil)
	mapFixtureEdge(f, 2, 3, 4, relationCalls, "traces", nil)
	f.edge(3, 4, 5, relationTalksTo, nil, 0)
	f.edge(4, 5, 6, relationTalksTo, nil, 0)
	f.edge(5, 2, 6, relationDependsOn, nil, 0)
	f.edge(6, 2, 7, relationDependsOn, nil, 0)

	g := build(f.snap, staleAfter, true, false)
	view := buildMap(g, nil)
	const shop, ruoyi = "derived:service://frontend-proxy", "derived:service://nginx"
	if len(view.Systems) != 2 || view.Systems[0].ID != shop || view.Systems[1].ID != ruoyi ||
		!view.Systems[0].Derived || !view.Systems[1].Derived {
		t.Fatalf("derived systems = %+v", view.Systems)
	}
	if c := mapComponent(t, view, "unit:6"); c.Role != MapRoleShared || c.SystemIDs == nil || len(c.SystemIDs) != 0 {
		t.Fatalf("shared middleware = %+v", c)
	}
	if c := mapComponent(t, view, "unit:7"); !slices.Equal(c.SystemIDs, []string{shop}) {
		t.Fatalf("Kafka system_ids = %v", c.SystemIDs)
	}
	filtered := buildMapFor(g, nil, ruoyi)
	if len(filtered.Systems) != 1 || len(filtered.Components) != 4 || len(filtered.Links) != 3 ||
		mapComponent(t, filtered, "unit:6").Role != MapRoleShared {
		t.Fatalf("filtered Ruoyi chain = %+v", filtered)
	}
	first, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		next, err := json.Marshal(buildMap(g, nil))
		if err != nil || string(first) != string(next) {
			t.Fatalf("unstable map output: %v\n%s\n%s", err, first, next)
		}
	}
	f.node(8, "application", "Shop", 0)
	f.edge(7, 1, 8, relationBelongsTo, nil, 0)
	f.edge(8, 2, 8, relationBelongsTo, nil, 0)
	explicit := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(explicit.Systems) != 1 || explicit.Systems[0].ID != "app:8" || explicit.Systems[0].Derived ||
		!slices.Equal(explicit.Systems[0].EntryIDs, []string{"service://frontend-proxy"}) {
		t.Fatalf("declared systems = %+v", explicit.Systems)
	}
}

func TestMapDepthWithCycle(t *testing.T) {
	links := []MapLink{{From: "a", To: "c"}, {From: "a", To: "b"}, {From: "b", To: "c"},
		{From: "c", To: "b"}, {From: "c", To: "d"}}
	for range 2 {
		components := map[string]*MapComponent{"a": {Role: MapRoleEntry}, "b": {}, "c": {}, "d": {}, "orphan": {}}
		mapDepth(components, links)
		for key, depth := range map[string]int{"a": 0, "b": 1, "c": 2, "d": 3, "orphan": 0} {
			if got := components[key].Depth; got != depth {
				t.Errorf("depth of %s = %d, want %d", key, got, depth)
			}
		}
		slices.Reverse(links)
	}
}

func TestMapSummaryAndOrder(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "z-host", 0)
	f.node(2, "host", "a-host", 0)
	f.node(3, MapKindService, "traced", 0)
	f.snap.nodes[2].Sources[0].Source = "traces"
	f.node(4, MapKindService, "edge-only", 0)
	f.node(5, MapKindExternal, "peer", 0)
	f.node(6, "process", "node_exporter@a-host", 2)
	g := build(f.snap, staleAfter, true, false)
	g.nodes[3].status = statusOK
	view := buildMap(g, nil)
	want := []MapOrphan{
		{Key: "external:5", Reason: OrphanUnresolvedPeer},
		{Key: "process:6", Reason: OrphanInfraOnly},
		{Key: "service://edge-only", Reason: OrphanNotTraced},
		{Key: "service://traced", Reason: OrphanNoTraffic},
	}
	if !reflect.DeepEqual(view.Orphans, want) || view.Coverage != (MapCoverage{WithHealth: 1, Total: 4}) ||
		!slices.Equal(view.Hosts, []MapHost{{2, "a-host"}, {1, "z-host"}}) {
		t.Fatalf("unexpected summary: %+v", view)
	}
}

func TestTopologyMapHTTP(t *testing.T) {
	e := setup(t)
	e.apply(discover.Observation{Source: discover.SourceTraces, Nodes: []discover.Node{
		{Ref: "app", Kind: discover.KindApplication, Key: "shop", Name: "shop"},
		{Ref: "web", Kind: discover.KindService, Key: "shop//web", Name: "web",
			Attrs: map[string]any{discover.AttrNamespace: "shop", discover.AttrEntry: true}},
	}, Edges: []discover.Edge{{From: "web", To: "app", Relation: discover.BelongsTo}}})
	const path = "/api/v1/topology/map"
	var view MapView
	if code := e.do(http.MethodGet, path, "viewer", nil, &view); code != http.StatusOK ||
		len(view.Systems) != 1 || len(view.Components) != 1 || view.Components[0].Role != MapRoleEntry {
		t.Fatalf("map response %d: %+v", code, view)
	}
	if code := e.do(http.MethodGet, path+"?app="+url.QueryEscape(view.Systems[0].ID), "viewer", nil, &view); code != http.StatusOK ||
		len(view.Systems) != 1 || len(view.Components) != 1 {
		t.Fatalf("filtered map response %d: %+v", code, view)
	}
	var body struct {
		Code string `json:"code"`
	}
	if code := e.do(http.MethodGet, path+"?app=app:0", "viewer", nil, &body); code != http.StatusNotFound || body.Code != "topology.app_not_found" {
		t.Fatalf("missing app response %d: %+v", code, body)
	}
}
